package quick

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	okProbe    = ProcResult{Output: "4.0.30319.42000\r\n"}
	crashProbe = ProcResult{ExitCode: 0xC0000005}
)

const (
	ps32   = `C:\Windows\SysWOW64\WindowsPowerShell\v1.0\powershell.exe`
	ps64   = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	ngen32 = `C:\Windows\Microsoft.NET\Framework\v4.0.30319\ngen.exe`
	ngen64 = `C:\Windows\Microsoft.NET\Framework64\v4.0.30319\ngen.exe`
	mdf    = `C:\nationalsoft\Softrestaurant11.0\DATOSSQL\softrestaurant11.mdf`
	ldf    = `C:\nationalsoft\Softrestaurant11.0\DATOSSQL\softrestaurant11_log.ldf`
	resDir = `C:\Users\Public\Documents\EnlaceMovil\Respaldos`
	bakOld = resDir + `\softrestaurant11_20261210_142308.bak`
	bakNew = resDir + `\softrestaurant11_20261210_143452.bak`
)

type probeKey struct {
	bits int
	zap  bool
}

type fakeSvc struct{ info ServiceInfo }

func (f *fakeSvc) Query(string) (ServiceInfo, error) { return f.info, nil }
func (f *fakeSvc) Start(context.Context, string, time.Duration) error {
	f.info.Running = true
	return nil
}
func (f *fakeSvc) SetAuto(string) error { f.info.Auto = true; return nil }

type fakeSQL struct {
	state, access string
	found         bool
	files         []DBFile
	headers       map[string][]BackupSet
	filelists     map[string][]BackupFile
	badVerify     map[string]bool
	execs         []string
}

func (f *fakeSQL) DBState(context.Context, string) (string, string, bool, error) {
	return f.state, f.access, f.found, nil
}
func (f *fakeSQL) DBFiles(context.Context, string) ([]DBFile, error)          { return f.files, nil }
func (f *fakeSQL) BackupFiles(context.Context, string, int) ([]string, error) { return nil, nil }
func (f *fakeSQL) Header(_ context.Context, p string) ([]BackupSet, error) {
	h, ok := f.headers[p]
	if !ok {
		return nil, errors.New("no es un respaldo")
	}
	return h, nil
}
func (f *fakeSQL) FileList(_ context.Context, p string, _ int) ([]BackupFile, error) {
	return f.filelists[p], nil
}
func (f *fakeSQL) Verify(_ context.Context, p string, _ int) error {
	if f.badVerify[p] {
		return errors.New("respaldo dañado")
	}
	return nil
}
func (f *fakeSQL) Exec(_ context.Context, stmt string, _ ...any) error {
	f.execs = append(f.execs, stmt)
	return nil
}
func (f *fakeSQL) Close() error { return nil }

type fx struct {
	d       *Deps
	files   map[string]string // en minúsculas → ruta original
	probes  map[probeKey]ProcResult
	sql     *fakeSQL
	svc     *fakeSvc
	envVars map[bool]bool
	exports []string
	deleted bool
}

func (f *fx) add(p string)         { f.files[strings.ToLower(p)] = p }
func (f *fx) has(p string) bool    { _, ok := f.files[strings.ToLower(p)]; return ok }
func (f *fx) probeRun(exe string, env []string) ProcResult {
	bits := 64
	if strings.Contains(exe, "SysWOW64") {
		bits = 32
	}
	zap := false
	for _, kv := range env {
		if strings.EqualFold(kv, "COMPlus_ZapDisable=1") {
			zap = true
		}
	}
	return f.probes[probeKey{bits, zap}]
}

func newFx(t *testing.T) *fx {
	t.Helper()
	f := &fx{
		files: map[string]string{},
		probes: map[probeKey]ProcResult{
			{32, false}: okProbe, {32, true}: okProbe, {64, false}: okProbe, {64, true}: okProbe,
		},
		sql:     &fakeSQL{state: "ONLINE", access: "MULTI_USER", found: true},
		svc:     &fakeSvc{info: ServiceInfo{Exists: true, Running: true, Auto: true}},
		envVars: map[bool]bool{},
	}
	for _, p := range []string{ps32, ps64, ngen32, ngen64} {
		f.add(p)
	}
	f.d = &Deps{
		WinDir: `C:\Windows`, Is64OS: true, GOARCH: "amd64",
		// El propio Reparador heredó la variable: las pruebas deben quitarla.
		Environ:    func() []string { return []string{"PATH=C:\\Windows", "COMPlus_ZapDisable=1"} },
		IsAdmin:    func() bool { return true },
		FileExists: f.has,
		ListDir: func(dir string) ([]string, error) {
			var out []string
			for _, p := range f.files {
				if strings.EqualFold(filepath.Dir(p), dir) {
					out = append(out, p)
				}
			}
			return out, nil
		},
		Run: func(_ context.Context, exe string, _ []string, env []string, _ time.Duration) (ProcResult, error) {
			return f.probeRun(exe, env), nil
		},
		Launch: func(context.Context, string, []string, time.Duration) (bool, uint32, error) { return true, 0, nil },
		EnvVar: func(machine bool, _ string) (string, bool) { return "1", f.envVars[machine] },
		DeleteEnvVar: func(machine bool, _ string) error {
			f.deleted = true
			f.envVars[machine] = false
			return nil
		},
		ExportEnvKey: func(_ context.Context, _ bool, dest string) error {
			f.exports = append(f.exports, dest)
			return nil
		},
		PrepareDir: func(context.Context, string, string) (bool, error) { return true, nil },
		OpenSQL:    func(context.Context, string) (SQLConn, error) { return f.sql, nil },
		Service:    f.svc,
	}
	return f
}

func testOpts(t *testing.T) Options {
	o := DefaultOptions()
	o.BackupDir = `C:\SoftGalaRespaldos\SoftRestaurant11`
	o.ExtraBackupDirs = []string{resDir}
	o.RegBackupDir = t.TempDir()
	o.SRExe = `C:\nationalsoft\Softrestaurant11.0\softrestaurant.exe`
	o.Downloads = `C:\Users\Admin\Downloads`
	o.Now = func() time.Time { return time.Date(2026, 12, 12, 4, 0, 0, 0, time.Local) }
	return o
}

func TestChildEnvQuitaTodasLasCOMPlus(t *testing.T) {
	got := childEnv([]string{"PATH=a", "complus_zapdisable=1", "COMPlus_Foo=2"}, false)
	if len(got) != 1 || got[0] != "PATH=a" {
		t.Fatalf("entorno inesperado: %v", got)
	}
	got = childEnv([]string{"PATH=a"}, true)
	if len(got) != 2 || got[1] != "COMPlus_ZapDisable=1" {
		t.Fatalf("faltó la variable solo para el hijo: %v", got)
	}
}

func TestNGENDetectaCacheDanadaDe32Bits(t *testing.T) {
	f := newFx(t)
	f.probes[probeKey{32, false}] = crashProbe
	s := NewScanner(f.d, testOpts(t))
	fs := s.detectNGEN(context.Background(), nopLog)
	if fs[0].Status != StatusProblem || fs[0].Fix == nil || !fs[0].Fix.Default {
		t.Fatalf("se esperaba un problema con arreglo marcado: %+v", fs[0])
	}
	joined := strings.Join(fs[0].Fix.Changes, "\n")
	if !strings.Contains(joined, `Framework\v4.0.30319\ngen.exe`) || strings.Contains(joined, "Framework64") {
		t.Fatalf("el arreglo debe tocar solo NGEN de 32 bits: %s", joined)
	}
	if strings.Contains(joined, "/force") && !strings.Contains(joined, "sin /force") {
		t.Fatalf("no se debe usar /force: %s", joined)
	}
}

func TestNGENSinEvidenciaNoOfreceArreglo(t *testing.T) {
	f := newFx(t)
	f.probes[probeKey{32, false}] = crashProbe
	f.probes[probeKey{32, true}] = crashProbe
	s := NewScanner(f.d, testOpts(t))
	fs := s.detectNGEN(context.Background(), nopLog)
	if fs[0].Status != StatusProblem || fs[0].Fix != nil {
		t.Fatalf("si falla también sin imágenes nativas no es NGEN: %+v", fs[0])
	}
}

func TestNGENUsaEntornoLimpioYRepiteLaPrueba(t *testing.T) {
	f := newFx(t)
	f.probes[probeKey{32, false}] = crashProbe
	var ngenCalls []string
	f.d.Run = func(_ context.Context, exe string, _ []string, env []string, _ time.Duration) (ProcResult, error) {
		if strings.HasSuffix(strings.ToLower(exe), "ngen.exe") {
			for _, kv := range env {
				if strings.HasPrefix(strings.ToUpper(kv), "COMPLUS_") {
					t.Errorf("NGEN heredó %s", kv)
				}
			}
			ngenCalls = append(ngenCalls, exe)
			f.probes[probeKey{32, false}] = okProbe
			return ProcResult{}, nil
		}
		return f.probeRun(exe, env), nil
	}
	s := NewScanner(f.d, testOpts(t))
	fix := s.detectNGEN(context.Background(), nopLog)[0].Fix
	if err := fix.Run(context.Background(), nopLog); err != nil {
		t.Fatalf("NGEN debió darse por bueno: %v", err)
	}
	if len(ngenCalls) != 1 || !strings.EqualFold(ngenCalls[0], ngen32) {
		t.Fatalf("llamadas a NGEN inesperadas: %v", ngenCalls)
	}
}

func TestNGENNoSeDaPorBuenoSiSigueFallando(t *testing.T) {
	f := newFx(t)
	f.probes[probeKey{32, false}] = crashProbe
	s := NewScanner(f.d, testOpts(t))
	fix := s.detectNGEN(context.Background(), nopLog)[0].Fix
	if err := fix.Run(context.Background(), nopLog); err == nil {
		t.Fatal("si .NET sigue fallando, el paso debe fallar")
	}
}

func TestVariableNoSeQuitaSiNETFallaSinElla(t *testing.T) {
	f := newFx(t)
	f.envVars[false] = true
	f.probes[probeKey{32, false}] = crashProbe
	s := NewScanner(f.d, testOpts(t))
	fs := s.detectZap(context.Background(), nopLog)
	if fs[0].Fix == nil {
		t.Fatal("se esperaba el arreglo de la variable")
	}
	if err := fs[0].Fix.Run(context.Background(), nopLog); err == nil {
		t.Fatal("no debe quitarse la variable si .NET falla sin ella")
	}
	if f.deleted || len(f.exports) != 0 {
		t.Fatal("no se debió exportar ni borrar nada")
	}
}

func TestVariableSeRespaldaAntesDeBorrar(t *testing.T) {
	f := newFx(t)
	f.envVars[false] = true
	o := testOpts(t)
	s := NewScanner(f.d, o)
	fix := s.detectZap(context.Background(), nopLog)[0].Fix
	if err := fix.Run(context.Background(), nopLog); err != nil {
		t.Fatal(err)
	}
	if len(f.exports) != 1 || !strings.HasPrefix(f.exports[0], o.RegBackupDir) || !strings.HasSuffix(f.exports[0], ".reg") {
		t.Fatalf("respaldo .reg inesperado: %v", f.exports)
	}
	if !f.deleted {
		t.Fatal("la variable debió borrarse")
	}
}

// Caso real de DESKTOP-745OMCJ: RECOVERY_PENDING/SINGLE_USER y sin .mdf ni .ldf.
func setupBaseSinArchivos(f *fx) {
	f.sql.state, f.sql.access = "RECOVERY_PENDING", "SINGLE_USER"
	f.sql.files = []DBFile{
		{Logical: "softrestaurant11", Physical: mdf, Type: "ROWS"},
		{Logical: "softrestaurant11_log", Physical: ldf, Type: "LOG"},
	}
	f.add(bakOld)
	f.add(bakNew)
	f.sql.headers = map[string][]BackupSet{
		bakOld: {{Position: 1, Database: "softrestaurant11", Type: 1, Finished: time.Date(2026, 12, 10, 14, 23, 8, 0, time.UTC)}},
		bakNew: {{Position: 1, Database: "softrestaurant11", Type: 1, Finished: time.Date(2026, 12, 10, 14, 34, 52, 0, time.UTC)}},
	}
	list := []BackupFile{{Logical: "softrestaurant11", Type: "D"}, {Logical: "softrestaurant11_log", Type: "L"}}
	f.sql.filelists = map[string][]BackupFile{bakOld: list, bakNew: list}
	f.sql.badVerify = map[string]bool{}
}

func TestBaseSinArchivosOfreceRestaurarElMasReciente(t *testing.T) {
	f := newFx(t)
	setupBaseSinArchivos(f)
	s := NewScanner(f.d, testOpts(t))
	fs := s.detectDatabase(context.Background(), nopLog)
	fix := fs[0].Fix
	if fs[0].Status != StatusProblem || fix == nil || fix.ID != "restaurar" {
		t.Fatalf("se esperaba ofrecer la restauración: %+v", fs[0])
	}
	if fix.Default || !fix.Delicate || fix.TypeToConfirm != "softrestaurant11" {
		t.Fatalf("la restauración nunca viene marcada y exige escribir el nombre: %+v", fix)
	}
	if !strings.Contains(fix.Title, "10/12/2026 14:34") {
		t.Fatalf("debe usar el respaldo más reciente: %s", fix.Title)
	}
}

func TestSiElMasRecienteNoVerificaUsaElAnterior(t *testing.T) {
	f := newFx(t)
	setupBaseSinArchivos(f)
	f.sql.badVerify[bakNew] = true
	s := NewScanner(f.d, testOpts(t))
	fix := s.detectDatabase(context.Background(), nopLog)[0].Fix
	if fix == nil || !strings.Contains(fix.Title, "10/12/2026 14:23") {
		t.Fatalf("debió elegir el respaldo anterior que sí verifica: %+v", fix)
	}
}

func TestBaseConArchivosNoSeRepara(t *testing.T) {
	f := newFx(t)
	setupBaseSinArchivos(f)
	f.add(mdf)
	f.add(ldf)
	s := NewScanner(f.d, testOpts(t))
	fs := s.detectDatabase(context.Background(), nopLog)
	if fs[0].Status != StatusProblem || fs[0].Fix != nil {
		t.Fatalf("con los archivos presentes no se ofrece ningún arreglo: %+v", fs[0])
	}
}

func TestRestauracionSeCancelaSiApareceUnArchivo(t *testing.T) {
	f := newFx(t)
	setupBaseSinArchivos(f)
	s := NewScanner(f.d, testOpts(t))
	fix := s.detectDatabase(context.Background(), nopLog)[0].Fix
	f.add(mdf) // aparece justo antes de ejecutar
	if err := fix.Run(context.Background(), nopLog); err == nil {
		t.Fatal("debió cancelarse")
	}
	for _, e := range f.sql.execs {
		if strings.HasPrefix(e, "RESTORE DATABASE") {
			t.Fatalf("no se debió ejecutar RESTORE: %s", e)
		}
	}
}

func TestRestauracionCompleta(t *testing.T) {
	f := newFx(t)
	setupBaseSinArchivos(f)
	s := NewScanner(f.d, testOpts(t))
	fix := s.detectDatabase(context.Background(), nopLog)[0].Fix
	if err := fix.Run(context.Background(), nopLog); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(f.sql.execs, "\n")
	for _, want := range []string{"RESTORE DATABASE [softrestaurant11]", "REPLACE, CHECKSUM", "MOVE @l0 TO @d0",
		"SET MULTI_USER", "DBCC CHECKDB", "WITH NO_INFOMSGS", "BACKUP DATABASE [softrestaurant11]", "COPY_ONLY, CHECKSUM"} {
		if !strings.Contains(all, want) {
			t.Errorf("faltó %q en:\n%s", want, all)
		}
	}
	for _, bad := range []string{"REPAIR_ALLOW_DATA_LOSS", "INIT", "FORMAT"} {
		if strings.Contains(all, bad) {
			t.Errorf("no se debe usar %s", bad)
		}
	}
}

func TestExecuteRespetaConfirmacionYRespaldo(t *testing.T) {
	f := newFx(t)
	s := NewScanner(f.d, testOpts(t))
	ran := map[string]bool{}
	mk := func(id string, order int) *Fix {
		return &Fix{ID: id, Order: order, Title: id, Run: func(context.Context, Logger) error { ran[id] = true; return nil }}
	}
	sqlFix := mk("sql", orderMultiUser)
	sqlFix.NeedsBackup = true
	rest := mk("restaurar", orderRestore)
	rest.TypeToConfirm = "softrestaurant11"
	rest.Confirmed = "SoftRestaurant11" // debe coincidir exactamente

	res := s.Execute(context.Background(), []*Fix{rest, sqlFix}, nil)
	if len(ran) != 0 || res[0].Fix != sqlFix || res[0].Skipped == "" || res[1].Skipped == "" {
		t.Fatalf("no debió ejecutarse nada: %v %+v", ran, res)
	}

	backup := mk("respaldo", orderBackup)
	backup.MakesBackup = true
	rest.Confirmed = "softrestaurant11"
	s.Execute(context.Background(), []*Fix{sqlFix, rest, backup}, nil)
	if !ran["respaldo"] || !ran["sql"] || !ran["restaurar"] {
		t.Fatalf("debieron ejecutarse los tres: %v", ran)
	}
}

func TestExecuteNoEmpiezaSiSeCancelo(t *testing.T) {
	f := newFx(t)
	s := NewScanner(f.d, testOpts(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	res := s.Execute(ctx, []*Fix{{ID: "x", Title: "x", Run: func(context.Context, Logger) error { called = true; return nil }}}, nil)
	if called || res[0].Skipped == "" {
		t.Fatal("tras cancelar no se debe empezar ningún paso")
	}
}

func TestProgramasNoOficiales(t *testing.T) {
	for name, want := range map[string]bool{
		"1-Activador SoftRestaurant 11":         true,
		"FIX Soft Restaurant v11.0 + Adicional": true,
		"prefix_restaurant.pdf":                 false,
		"fix-wifi.txt":                          false,
		"SoftRestaurant11_Setup.exe":            false,
	} {
		if got := looksUnofficial(name); got != want {
			t.Errorf("%q: obtuve %v, esperaba %v", name, got, want)
		}
	}
}

func TestPruebaFinalSinAdministrador(t *testing.T) {
	f := newFx(t)
	o := testOpts(t)
	f.add(o.SRExe)
	f.d.IsAdmin = func() bool { return false }
	s := NewScanner(f.d, o)
	if got := s.FinalTest(context.Background(), nil); got.Status != StatusWarn {
		t.Fatalf("sin administrador debe ser un aviso: %+v", got)
	}
}

func TestCompare(t *testing.T) {
	before := &Report{Findings: []Finding{{ID: "ngen", Title: "NGEN", Status: StatusProblem}, {ID: "zap-usuario", Title: "Var", Status: StatusWarn}}}
	after := &Report{Findings: []Finding{{ID: "ngen", Title: "NGEN", Status: StatusOK}}}
	lines := Compare(before, after)
	if len(lines) != 2 || !strings.Contains(lines[0], "✖ Problema → ✔ Correcto") || !strings.Contains(lines[1], "ya no aparece") {
		t.Fatalf("comparación inesperada: %v", lines)
	}
}