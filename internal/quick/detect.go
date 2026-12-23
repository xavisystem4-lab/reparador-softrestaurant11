package quick

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Scanner revisa el equipo y crea los arreglos. No es seguro usarlo desde dos goroutines a la vez.
type Scanner struct {
	D *Deps
	O Options

	conn           SQLConn
	verifiedBackup string
	ngenOK         map[int]bool
}

func NewScanner(d *Deps, o Options) *Scanner {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Scanner{D: d, O: o}
}

// Close cierra la conexión SQL abierta, si la hay.
func (s *Scanner) Close() {
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

func (s *Scanner) sqlConn(ctx context.Context) (SQLConn, error) {
	if s.conn != nil {
		return s.conn, nil
	}
	c, err := s.D.OpenSQL(ctx, s.O.Instance)
	if err != nil {
		return nil, err
	}
	s.conn = c
	return c, nil
}

// Scan ejecuta los detectores en el orden del diseño. Solo lee.
func (s *Scanner) Scan(ctx context.Context, log Logger) *Report {
	if log == nil {
		log = nopLog
	}
	r := &Report{Admin: s.D.IsAdmin(), Started: s.O.Now()}
	steps := []struct {
		name string
		fn   func(context.Context, Logger) []Finding
	}{
		{".NET Framework (imágenes nativas)", s.detectNGEN},
		{"variable temporal COMPlus_ZapDisable", s.detectZap},
		{"servicio de SQL Server", s.detectService},
		{"base de datos y respaldos", s.detectDatabase},
		{"programas no oficiales", s.detectUnofficial},
	}
	for _, st := range steps {
		if ctx.Err() != nil {
			r.Findings = append(r.Findings, Finding{ID: "cancelado", Title: "Revisión cancelada", Status: StatusWarn,
				Detail: "Se detuvo antes de revisar: " + st.name})
			break
		}
		log("Revisando %s…", st.name)
		r.Findings = append(r.Findings, st.fn(ctx, log)...)
	}
	r.Finished = s.O.Now()
	return r
}

// ---------- Detector 1: caché NGEN ----------

// Además de la versión, carga System.Data y WinForms: en el caso real el .NET de 64 bits
// solo se caía al cargar System.Data.
const probeScript = `$ErrorActionPreference='Stop'; Add-Type -AssemblyName System.Data; Add-Type -AssemblyName System.Windows.Forms; [void](New-Object System.Data.DataTable); [Environment]::Version.ToString()`

const psRel = `WindowsPowerShell\v1.0\powershell.exe`

var errNoPS = errors.New("no se encontró PowerShell para la prueba")

func (s *Scanner) probeBits() []int {
	if s.D.Is64OS {
		return []int{32, 64}
	}
	return []int{32}
}

func (s *Scanner) psPath(bits int) string {
	w := s.D.WinDir
	switch {
	case bits == 32 && s.D.Is64OS:
		return filepath.Join(w, "SysWOW64", psRel)
	case bits == 32:
		return filepath.Join(w, "System32", psRel)
	case !s.D.Is64OS:
		return ""
	case s.D.GOARCH == "386":
		return filepath.Join(w, "Sysnative", psRel)
	default:
		return filepath.Join(w, "System32", psRel)
	}
}

func (s *Scanner) runProbe(ctx context.Context, bits int, zap bool) (ProcResult, bool, error) {
	ps := s.psPath(bits)
	if ps == "" || !s.D.FileExists(ps) {
		return ProcResult{}, false, errNoPS
	}
	r, err := s.D.Run(ctx, ps, []string{"-NoProfile", "-NonInteractive", "-Command", probeScript},
		childEnv(s.D.Environ(), zap), 90*time.Second)
	if err != nil {
		return r, false, err
	}
	return r, probeOK(r), nil
}

func probeOK(r ProcResult) bool {
	return !r.TimedOut && r.ExitCode == 0 && strings.Contains(r.Output, "4.0.30319")
}

func describe(r ProcResult) string {
	switch {
	case r.TimedOut:
		return "sin respuesta en 90 s"
	case r.ExitCode == 0xC0000005:
		return "código 0xC0000005, acceso a memoria no válido"
	case r.ExitCode == 0:
		return "terminó sin mostrar la versión de .NET"
	default:
		return "código " + hexCode(r.ExitCode)
	}
}

func firstLine(s string) string {
	return strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0])
}

func (s *Scanner) detectNGEN(ctx context.Context, log Logger) []Finding {
	s.ngenOK = map[int]bool{}
	var bad []int
	var details []string
	worst := StatusOK
	for _, b := range s.probeBits() {
		r, good, err := s.runProbe(ctx, b, false)
		if err != nil {
			details = append(details, fmt.Sprintf(".NET de %d bits: no se pudo probar (%v).", b, err))
			worst = maxStatus(worst, StatusWarn)
			continue
		}
		if good {
			s.ngenOK[b] = true
			details = append(details, fmt.Sprintf(".NET de %d bits arranca bien (%s).", b, firstLine(r.Output)))
			continue
		}
		log(".NET de %d bits falló (%s). Repito la prueba sin imágenes nativas, solo en ese proceso…", b, describe(r))
		rz, goodZ, errZ := s.runProbe(ctx, b, true)
		switch {
		case errZ != nil:
			details = append(details, fmt.Sprintf(".NET de %d bits falla (%s) y no se pudo hacer la segunda prueba (%v).", b, describe(r), errZ))
		case goodZ:
			bad = append(bad, b)
			details = append(details, fmt.Sprintf(".NET de %d bits falla normalmente (%s) y arranca al desactivar las imágenes nativas: la caché NGEN de %d bits está dañada.", b, describe(r), b))
		default:
			details = append(details, fmt.Sprintf(".NET de %d bits falla incluso sin imágenes nativas (%s / %s). No es un problema de NGEN: genere el ZIP de soporte en Modo avanzado.", b, describe(r), describe(rz)))
		}
		worst = StatusProblem
	}
	f := Finding{ID: "ngen", Title: ".NET Framework (imágenes nativas NGEN)", Status: worst, Detail: strings.Join(details, "\n")}
	if len(bad) > 0 {
		f.Fix = s.ngenFix(bad)
	}
	return []Finding{f}
}

// ---------- Detector 2: variable temporal ----------

const zapVar = "COMPlus_ZapDisable"

func scopeID(machine bool) string {
	if machine {
		return "equipo"
	}
	return "usuario"
}

func (s *Scanner) detectZap(ctx context.Context, log Logger) []Finding {
	var out []Finding
	for _, machine := range []bool{false, true} {
		v, found := s.D.EnvVar(machine, zapVar)
		if !found {
			continue
		}
		out = append(out, Finding{
			ID:     "zap-" + scopeID(machine),
			Title:  fmt.Sprintf("Variable temporal %s (%s)", zapVar, envKeyName(machine)),
			Status: StatusWarn,
			Detail: fmt.Sprintf("Vale %q. Hace que todas las apps .NET arranquen más lento. Se quita solo si .NET ya funciona sin ella.", v),
			Fix:    s.zapFix(machine),
		})
	}
	if len(out) == 0 {
		return []Finding{{ID: "zap-usuario", Title: "Variable temporal " + zapVar, Status: StatusOK, Detail: "No está configurada."}}
	}
	return out
}

// ---------- Detector 3: servicio SQL ----------

func (s *Scanner) serviceName() string { return "MSSQL$" + s.O.Instance }

func (s *Scanner) detectService(ctx context.Context, log Logger) []Finding {
	name := s.serviceName()
	f := Finding{ID: "sql-servicio", Title: "Servicio " + name}
	info, err := s.D.Service.Query(name)
	switch {
	case err != nil:
		f.Status = StatusWarn
		f.Detail = "No se pudo consultar el servicio: " + err.Error()
		return []Finding{f}
	case !info.Exists:
		f.Status = StatusProblem
		f.Detail = "La instancia " + s.O.Instance + " no está instalada. La Reparación rápida no instala ni crea servicios."
		return []Finding{f}
	case !info.Running:
		f.Status = StatusProblem
		f.Detail = "Está detenido: SoftRestaurant no puede conectarse."
		f.Fix = s.startFix()
	default:
		f.Status = StatusOK
		f.Detail = "En ejecución."
	}
	out := []Finding{f}
	if !info.Auto {
		out = append(out, Finding{ID: "sql-inicio", Title: "Inicio automático de " + name, Status: StatusWarn,
			Detail: "El servicio no arranca solo al encender el equipo.", Fix: s.autoFix()})
	}
	return out
}

// ---------- Detectores 4 y 5: base de datos y respaldo ----------

func (s *Scanner) detectDatabase(ctx context.Context, log Logger) []Finding {
	db := s.O.Database
	base := Finding{ID: "base", Title: "Base de datos " + db}
	if info, err := s.D.Service.Query(s.serviceName()); err == nil && info.Exists && !info.Running {
		base.Status = StatusWarn
		base.Detail = "No se puede revisar mientras SQL Server está detenido. Después de iniciarlo, el programa vuelve a revisar."
		return []Finding{base}
	}
	conn, err := s.sqlConn(ctx)
	if err != nil {
		base.Status = StatusProblem
		base.Detail = "No se pudo conectar a SQL Server: " + err.Error()
		return []Finding{base}
	}
	state, access, found, err := conn.DBState(ctx, db)
	if err != nil {
		base.Status = StatusProblem
		base.Detail = "No se pudo leer el estado de la base: " + err.Error()
		return []Finding{base}
	}
	if !found {
		base.Status = StatusProblem
		base.Detail = fmt.Sprintf("La instancia %s no tiene una base llamada %s. No se crea ni se adjunta ninguna base: revise la configuración de conexión de SoftRestaurant.", s.O.Instance, db)
		return []Finding{base}
	}
	files, err := conn.DBFiles(ctx, db)
	if err != nil {
		base.Status = StatusProblem
		base.Detail = "No se pudieron leer los archivos de la base: " + err.Error()
		return []Finding{base}
	}
	var present, missing []string
	for _, f := range files {
		if s.D.FileExists(f.Physical) {
			present = append(present, f.Physical)
		} else {
			missing = append(missing, f.Physical)
		}
	}
	stateText := state + " / " + access
	switch {
	case state == "ONLINE" && access == "MULTI_USER":
		base.Status = StatusOK
		base.Detail = "En línea (" + stateText + ")."
	case state == "ONLINE" && access == "SINGLE_USER":
		base.Status = StatusWarn
		base.Detail = "En línea, pero en modo de un solo usuario: SoftRestaurant no puede entrar mientras otro programa la use."
		base.Fix = s.multiUserFix()
	case state == "ONLINE":
		base.Status = StatusWarn
		base.Detail = "En línea con acceso " + access + ". No se cambia automáticamente."
	case len(files) == 0:
		base.Status = StatusProblem
		base.Detail = "Estado " + stateText + " y SQL no lista sus archivos. No se repara automáticamente: genere el ZIP de soporte."
	case len(present) == 0:
		base.Status = StatusProblem
		base.Detail = fmt.Sprintf("Estado %s y faltan TODOS sus archivos:\n%s\nEsto pasa, por ejemplo, después de reinstalar SoftRestaurant.", stateText, strings.Join(missing, "\n"))
		log("Buscando respaldos de %s…", db)
		plan, err := s.findRestore(ctx, conn, files, log)
		switch {
		case err != nil:
			base.Detail += "\nNo se pudieron revisar los respaldos: " + err.Error()
		case plan == nil:
			base.Detail += "\nNo se encontró ningún respaldo completo con checksum que pase RESTORE VERIFYONLY. Genere el ZIP de soporte en Modo avanzado."
		default:
			base.Detail += fmt.Sprintf("\nSe puede restaurar desde %s (del %s).", plan.Path, plan.Finished.Format(dateFmt))
			base.Fix = s.restoreFix(plan)
		}
	case len(missing) == 0:
		base.Status = StatusProblem
		base.Detail = "Estado " + stateText + " con sus archivos presentes. No se repara automáticamente para no arriesgar datos: genere el ZIP de soporte en Modo avanzado."
	default:
		base.Status = StatusProblem
		base.Detail = fmt.Sprintf("Estado %s y faltan algunos archivos:\n%s\nNo se repara automáticamente: genere el ZIP de soporte.", stateText, strings.Join(missing, "\n"))
	}
	out := []Finding{base}
	if state == "ONLINE" {
		out = append(out, s.detectBackup(ctx, log))
	}
	return out
}

func (s *Scanner) latestSet(ctx context.Context, conn SQLConn, path string) (BackupSet, bool) {
	sets, err := conn.Header(ctx, path)
	if err != nil {
		return BackupSet{}, false
	}
	var best BackupSet
	ok := false
	for _, st := range sets {
		if st.Type != 1 || !strings.EqualFold(st.Database, s.O.Database) {
			continue
		}
		if !ok || st.Finished.After(best.Finished) {
			best, ok = st, true
		}
	}
	return best, ok
}

func (s *Scanner) detectBackup(ctx context.Context, log Logger) Finding {
	f := Finding{ID: "respaldo", Title: "Respaldo comprobado de las últimas 24 horas"}
	if conn, err := s.sqlConn(ctx); err == nil {
		if paths, err := conn.BackupFiles(ctx, s.O.Database, 24); err == nil {
			for _, p := range paths {
				if !s.D.FileExists(p) {
					continue
				}
				set, ok := s.latestSet(ctx, conn, p)
				if !ok {
					continue
				}
				if err := conn.Verify(ctx, p, set.Position); err != nil {
					log("El respaldo %s no pasó RESTORE VERIFYONLY: %v", p, err)
					continue
				}
				s.verifiedBackup = p
				f.Status = StatusOK
				f.Detail = fmt.Sprintf("%s (del %s), comprobado con RESTORE VERIFYONLY.", p, set.Finished.Format(dateFmt))
				return f
			}
		}
	}
	f.Status = StatusWarn
	f.Detail = "No hay un respaldo comprobado de las últimas 24 horas. Se hará uno nuevo antes de cualquier cambio en SQL."
	f.Fix = s.backupFix()
	return f
}

// ---------- Detector 6: programas no oficiales ----------

func (s *Scanner) detectUnofficial(ctx context.Context, log Logger) []Finding {
	f := Finding{ID: "no-oficiales", Title: "Programas no oficiales en Descargas", Status: StatusOK, Detail: "No se encontraron."}
	if s.O.Downloads == "" {
		return []Finding{f}
	}
	list, err := s.D.ListDir(s.O.Downloads)
	if err != nil {
		f.Detail = "No se pudo revisar la carpeta Descargas."
		return []Finding{f}
	}
	var hits []string
	for _, p := range list {
		if looksUnofficial(filepath.Base(p)) {
			hits = append(hits, filepath.Base(p))
		}
	}
	if len(hits) > 0 {
		f.Status = StatusWarn
		f.Detail = "Se encontraron: " + strings.Join(hits, ", ") +
			".\nSolo es un aviso: no se borra nada. Recomendamos no ejecutarlos (pueden dañar .NET, SQL o los datos) y tramitar la licencia con NationalSoft o un distribuidor autorizado."
	}
	return []Finding{f}
}

func looksUnofficial(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"activador", "crack", "keygen"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return hasWord(n, "fix") && (strings.Contains(n, "restaurant") || strings.Contains(n, "soft"))
}

func hasWord(s, w string) bool {
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isLetter(s[j-1])
		after := j+len(w) == len(s) || !isLetter(s[j+len(w)])
		if before && after {
			return true
		}
		i = j + 1
	}
	return false
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' }

// ---------- Detector 7: prueba final ----------

// FinalTest abre SoftRestaurant sin variables COMPlus_* heredadas y lo observa 30 s.
func (s *Scanner) FinalTest(ctx context.Context, log Logger) Finding {
	if log == nil {
		log = nopLog
	}
	f := Finding{ID: "prueba-final", Title: "Prueba final: abrir SoftRestaurant"}
	exe := s.O.SRExe
	if exe == "" || !s.D.FileExists(exe) {
		f.Status = StatusWarn
		f.Detail = "No se encontró " + exe + ". Ábralo usted y compruebe que llega a «Inicio de sesión»."
		return f
	}
	if !s.D.IsAdmin() {
		f.Status = StatusWarn
		f.Detail = "softrestaurant.exe pide permisos de administrador. Para la prueba automática, abra el Reparador como administrador."
		return f
	}
	log("Abriendo %s y observando 30 segundos…", exe)
	running, code, err := s.D.Launch(ctx, exe, childEnv(s.D.Environ(), false), 30*time.Second)
	switch {
	case errors.Is(err, windows.ERROR_ELEVATION_REQUIRED):
		f.Status = StatusWarn
		f.Detail = "Windows pidió elevación. Abra el Reparador como administrador para la prueba."
	case err != nil:
		f.Status = StatusProblem
		f.Detail = "No se pudo abrir: " + err.Error()
	case running:
		f.Status = StatusOK
		f.Detail = "Sigue abierto después de 30 segundos. Se dejó abierto para que entre con su usuario."
	case code == 0:
		f.Status = StatusWarn
		f.Detail = "Se cerró antes de 30 segundos con código 0. Compruebe que llega a «Inicio de sesión»."
	default:
		f.Status = StatusProblem
		f.Detail = fmt.Sprintf("Se cerró con código %s. Revise los eventos nuevos en Modo avanzado.", hexCode(code))
	}
	return f
}