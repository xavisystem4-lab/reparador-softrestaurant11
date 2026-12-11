package diag

import (
	"archive/zip"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---------- Ocultación de secretos ----------

var redactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(password|passwd|pwd|contrase[ñn]a|clave|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret)\b(\s*["']?\s*[=:]\s*["']?)[^;"'\s<>,]+`), `$1$2[OCULTO]`},
	{regexp.MustCompile(`(?i)\b(password|pwd|contrase[ñn]a)\s*=\s*"[^"]*"`), `$1="[OCULTO]"`},
	{regexp.MustCompile(`(?i)<(password|pwd|clave|token)>[^<]*</`), `<$1>[OCULTO]</`},
	{regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9\-._~+/]+=*`), `Bearer [OCULTO]`},
	{regexp.MustCompile(`(^|\s)(-P\s+)\S+`), `$1$2[OCULTO]`}, // sqlcmd -P contraseña
	{regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]+`), `[JWT OCULTO]`},
}

// Redact oculta contraseñas, tokens y otros secretos en un texto.
func Redact(s string) string {
	for _, r := range redactors {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// ---------- Informe de texto ----------

func yesNo(b bool) string {
	if b {
		return "Sí"
	}
	return "No"
}

// Conclusion resume el resultado sin afirmar causas no demostradas.
func (r *Result) Conclusion() string {
	var probs, warns int
	for _, f := range r.Findings {
		switch f.Sev {
		case SevProblem:
			probs++
		case SevWarn:
			warns++
		}
	}
	var b strings.Builder
	if r.Cancelled {
		b.WriteString("El diagnóstico se canceló; los resultados están incompletos.\n")
	}
	switch {
	case probs == 0 && warns == 0:
		b.WriteString("CAUSA NO DETERMINADA. No se encontró evidencia de un problema concreto.\n" +
			"Use «Probar apertura» para registrar qué ocurre al abrir SoftRestaurant y genere el paquete de diagnóstico para soporte.")
	default:
		fmt.Fprintf(&b, "Se encontraron %d problema(s) y %d aviso(s) con evidencia. ", probs, warns)
		b.WriteString("CAUSA NO CONFIRMADA: los hallazgos indican qué revisar, no prueban por sí solos por qué SoftRestaurant no abre.\n" +
			"Después de cada reparación, pruebe abrir SoftRestaurant y repita el diagnóstico para comprobar el efecto.")
	}
	return b.String()
}

// Text genera el informe legible (ya redactado).
func (r *Result) Text(toolVersion string) string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\r\n", a...) }
	sec := func(t string) { w(""); w("=== %s ===", strings.ToUpper(t)) }

	w("INFORME DE DIAGNÓSTICO — Reparador de SoftRestaurant 11 v%s (Desarrollado por SoftGala)", toolVersion)
	w("Fecha: %s  (duración %s)", r.Started.Format("2006-01-02 15:04:05"), r.Finished.Sub(r.Started).Round(time.Second))
	w("Modo: SOLO LECTURA — este diagnóstico no modificó el equipo.")
	w("Ejecutado como administrador: %s", yesNo(r.System.IsAdmin))
	sec("Conclusión")
	w("%s", r.Conclusion())

	sec("Hallazgos")
	if len(r.Findings) == 0 {
		w("(ninguno)")
	}
	for _, f := range r.Findings {
		w("[%s] %s — %s", f.Sev, f.Area, f.Title)
		for _, l := range strings.Split(f.Evidence, "\n") {
			if l != "" {
				w("      Evidencia: %s", l)
			}
		}
		if f.Advice != "" {
			w("      Qué hacer: %s", f.Advice)
		}
	}

	s := r.System
	sec("Windows")
	w("Sistema: %s  versión %s  compilación %s", s.ProductName, s.DisplayVer, s.Build)
	w("Arquitectura del equipo: %s  (herramienta: %s)", s.Arch, s.ToolArch)
	w("Equipo: %s", s.ComputerName)
	if len(s.ProfilerVars) > 0 {
		w("Variables que afectan a .NET: %s", strings.Join(s.ProfilerVars, "; "))
	}

	sr := r.SR
	sec("SoftRestaurant")
	for _, p := range sr.Products {
		w("Instalado: %s  versión %s  (%s)  carpeta: %s  MSI: %s %s  fecha: %s  registro %s bits",
			p.Name, p.Version, p.Publisher, p.InstallLocation, yesNo(p.IsMSI), p.ProductCode, p.InstallDate, p.View)
	}
	if len(sr.ExeCandidates) > 0 {
		w("Ejecutables encontrados: %s", strings.Join(sr.ExeCandidates, " | "))
	}
	w("Ejecutable analizado: %s", sr.ExePath)
	if sr.ExePath != "" {
		w("Versión del ejecutable: %s", sr.ExeVersion)
		w("Firma: %s", sr.ExeSignature)
	}
	if m := sr.Main; m != nil {
		w("Arquitectura del ejecutable: %s   Ensamblado .NET: %s %s   Requiere 32 bits: %s", m.Machine, yesNo(m.Managed), m.CLRVersion, yesNo(m.Requires32))
		w("¿SoftRestaurant usa .NET?: %s  %s  CLR %s", yesNo(sr.UsesDotNet), sr.DotNetEvidence, sr.CLRVersion)
		w("DLL que importa: %s", strings.Join(m.Imports, ", "))
		if len(m.Missing) > 0 {
			w("DLL NO encontradas: %s", strings.Join(m.Missing, ", "))
		}
		if sr.ConfigRuntime != "" {
			w("Runtime en .config: %s  %s", sr.ConfigRuntime, sr.ConfigSKU)
		}
		w("Archivos de la carpeta revisados: %d", sr.FolderDLLs)
		for dll, who := range sr.FolderMissing {
			w("  Falta %s (la piden: %s)", dll, strings.Join(who, ", "))
		}
	}

	q := r.SQL
	sec("SQL Server")
	w("Instancia: %s  ID: %s  (registro %s bits)", q.Instance, q.InstanceID, q.RegView)
	w("Versión: %s  Edición: %s  Parche: %s", q.Version, q.Edition, q.PatchLevel)
	for _, sv := range []ServiceInfo{q.Service, q.Agent, q.Browser} {
		if !sv.Found {
			w("Servicio %s: no existe %s", sv.Name, sv.Err)
			continue
		}
		w("Servicio %s: %s | inicio %s | cuenta %s | código salida %d/%d", sv.Name, sv.State, sv.StartType, sv.Account, sv.Win32ExitCode, sv.ServiceExitCode)
		w("   Ejecutable: %s (existe: %s, versión %s)", sv.ExePath, yesNo(sv.ExeExists), sv.ExeVersion)
	}
	if len(q.OtherServices) > 0 {
		w("Otras instancias: %s", strings.Join(q.OtherServices, "; "))
	}
	w("Datos: %s | Predeterminada datos: %s | log: %s | respaldo: %s", q.DataRoot, q.DefaultData, q.DefaultLog, q.BackupDir)
	w("ERRORLOG: %s", q.ErrorLogPath)
	if q.Connected {
		w("Conexión (autenticación de Windows): OK — %s", q.ServerVersion)
		if q.ServiceAcctSQL != "" {
			w("Cuenta del servicio según SQL: %s", q.ServiceAcctSQL)
		}
		for _, d := range q.Databases {
			w("Base %s: %s, recuperación %s, acceso %s, solo lectura %s", d.Name, d.State, d.Recovery, d.UserAccess, yesNo(d.ReadOnly))
			for _, f := range d.Files {
				w("   %s %s (%s)", f.Type, f.Path, f.State)
			}
		}
		for _, bk := range q.Backups {
			w("Respaldo %s %s tipo %s copy_only %s checksum %s → %s (archivo existe: %s)",
				bk.Finished.Format("2006-01-02 15:04"), bk.DB, bk.Type, yesNo(bk.CopyOnly), yesNo(bk.Checksum), bk.Device, yesNo(bk.Exists))
		}
	} else {
		w("Conexión: no disponible — %s", q.ConnectErr)
	}

	d := r.Deps
	sec("Visual C++ (informativo; no todos son necesarios)")
	for _, v := range d.VCRedist {
		w("%s  %s  [%s]", v.Name, v.Version, v.Arch)
	}
	for _, c := range d.DLLs {
		if c.Present {
			w("  %-18s %-10s %s", c.DLL, c.Dir, c.Version)
		} else {
			w("  %-18s %-10s (no está)", c.DLL, c.Dir)
		}
	}
	n := d.DotNet
	sec(".NET Framework (informativo)")
	w("4.x: %s (Release %d, versión %s)", n.V4Name, n.V4Release, n.V4Version)
	w("3.5: %s SP %s   2.0: %s", yesNo(n.V35), n.V35SP, yesNo(n.V2))
	w("clr.dll 32 bits: %s %s   64 bits: %s %s", yesNo(n.CLR32Exists), n.CLR32, yesNo(n.CLR64Exists), n.CLR64)

	mi := r.MSI
	sec("Windows Installer (msiexec)")
	if mi.Service.Found {
		w("Servicio msiserver: %s | inicio %s | código salida %d/%d", mi.Service.State, mi.Service.StartType, mi.Service.Win32ExitCode, mi.Service.ServiceExitCode)
	} else {
		w("Servicio msiserver: NO encontrado %s", mi.Service.Err)
	}
	w("msiexec.exe: %s (versión %s)", strings.Join(mi.MsiexecPaths, " | "), mi.MsiexecVersion)
	w("Instalación MSI en curso: %s %s   Procesos msiexec.exe: %d", yesNo(mi.Busy), mi.BusyEvidence, mi.MsiexecProcs)
	w("Reinicio pendiente: %s", yesNo(mi.RebootPending))
	for _, x := range mi.RebootReasons {
		w("   - %s", x)
	}
	w("Eventos de instalaciones MSI fallidas: %d", len(mi.FailEvents))
	for _, e := range mi.FailEvents {
		desc := MSIFailIDs[e.ID]
		if desc != "" {
			desc = " (" + desc + ")"
		}
		w("   %s | Id %d%s | %s", e.Time.Format("2006-01-02 15:04:05"), e.ID, desc, trunc(e.Message, 300))
	}

	sec("Permisos (estimados por ACL)")
	for _, p := range r.Perms {
		w("%s: %s", p.Purpose, p.Path)
		if !p.Exists {
			w("   No existe o no es accesible: %s", p.Err)
			continue
		}
		w("   Propietario: %s | ¿Puede escribir el servicio SQL?: %s", p.Owner, p.SQLCanWrite)
		for _, a := range p.ACEs {
			t := "Permitir"
			if !a.Allow {
				t = "DENEGAR"
			}
			inh := ""
			if a.Inherited {
				inh = " (heredado)"
			}
			w("     %s %s: %s%s", t, a.Principal, a.Rights, inh)
		}
	}

	sec(fmt.Sprintf("Eventos relevantes (últimos %d días)", r.Options.EventDays))
	if len(r.Events) == 0 {
		w("(ninguno)")
	}
	for _, e := range r.Events {
		w("%s | %s | %s | Id %d | %s", e.Time.Format("2006-01-02 15:04:05"), e.Provider, e.Level, e.ID, trunc(e.Message, 600))
	}

	sec("Registro de SQL Server (líneas relevantes)")
	if r.SQLLog.Err != "" {
		w("Aviso: %s", r.SQLLog.Err)
	}
	for _, l := range r.SQLLog.Lines {
		w("%s", l)
	}

	if lt := r.Launch; lt != nil {
		sec("Prueba de apertura")
		w("%s", lt.Summary())
	}
	if len(r.CheckErrors) > 0 {
		sec("Comprobaciones que no se pudieron completar")
		for _, e := range r.CheckErrors {
			w("- %s", e)
		}
	}
	return Redact(b.String())
}

// Summary describe la prueba de apertura con hechos observados.
func (lt *LaunchTest) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ejecutable: %s\r\nInicio: %s\r\n", lt.Exe, lt.Started.Format("2006-01-02 15:04:05"))
	switch {
	case lt.Err != "" && !lt.Running:
		fmt.Fprintf(&b, "No se pudo iniciar: %s\r\n", lt.Err)
	case lt.Running:
		b.WriteString("Resultado observado: el proceso SIGUE ABIERTO al terminar la espera. Compruebe en pantalla si la ventana de SoftRestaurant aparece y funciona.\r\n")
	default:
		fmt.Fprintf(&b, "Resultado observado: el proceso SE CERRÓ con código %s.\r\n", ExitCodeText(lt.ExitCode))
	}
	if len(lt.Events) == 0 {
		b.WriteString("No se registraron eventos de error durante la prueba.\r\n")
	}
	for _, e := range lt.Events {
		fmt.Fprintf(&b, "Evento: %s | %s | Id %d | %s\r\n", e.Time.Format("15:04:05"), e.Provider, e.ID, trunc(e.Message, 800))
	}
	return Redact(b.String())
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ---------- Paquete ZIP para soporte ----------

// WriteBundle crea un ZIP con el informe, los eventos en CSV, el extracto del
// ERRORLOG, el registro de acciones y las salidas de DISM/SFC. Todo redactado.
// Nunca incluye archivos de configuración de SoftRestaurant ni bases de datos.
func (r *Result) WriteBundle(zipPath, toolVersion string, actionLogPath, outputsDir string) error {
	f, err := os.OpenFile(zipPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) // nunca sobrescribe
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	add := func(name, content string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte("\ufeff" + Redact(content)))
		return err
	}
	if err := add("informe.txt", r.Text(toolVersion)); err != nil {
		return err
	}
	var sb strings.Builder
	cw := csv.NewWriter(&sb)
	cw.Comma = ';'
	cw.Write([]string{"Fecha", "Canal", "Origen", "Id", "Nivel", "Mensaje"})
	for _, e := range r.Events {
		cw.Write([]string{e.Time.Format("2006-01-02 15:04:05"), e.Channel, e.Provider, fmt.Sprint(e.ID), e.Level, e.Message})
	}
	cw.Flush()
	add("eventos.csv", sb.String())
	add("sql_errorlog_extracto.txt", strings.Join(r.SQLLog.Lines, "\r\n"))
	if b, err := os.ReadFile(actionLogPath); err == nil {
		add("acciones.log", DecodeText(b))
	}
	if outputsDir != "" {
		entries, _ := os.ReadDir(outputsDir)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
				continue
			}
			if b, err := os.ReadFile(filepath.Join(outputsDir, e.Name())); err == nil {
				if len(b) > 4<<20 {
					b = b[len(b)-(4<<20):]
				}
				add("salidas/"+e.Name(), DecodeText(b))
			}
		}
	}
	add("LEEME.txt", "Paquete de diagnóstico generado por Reparador de SoftRestaurant 11 v"+toolVersion+" (Desarrollado por SoftGala).\r\n"+
		"Contiene solo texto. Las contraseñas y tokens detectados se reemplazaron por [OCULTO].\r\n"+
		"No contiene bases de datos ni archivos de configuración de SoftRestaurant.\r\n")
	return zw.Close()
}
