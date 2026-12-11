package diag

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sort"
	"time"
)

// Run ejecuta todo el diagnóstico de solo lectura. progress recibe (paso, total, texto).
func Run(ctx context.Context, opt Options, progress func(int, int, string)) (res *Result) {
	opt.defaults()
	res = &Result{Started: time.Now(), Options: opt}
	steps := []struct {
		name string
		fn   func()
	}{
		{"Windows y arquitectura", func() { collectSystem(res) }},
		{"SoftRestaurant instalado y sus DLL", func() { collectSoftRestaurant(ctx, res) }},
		{"Servicio y configuración de SQL Server", func() { collectSQL(ctx, res) }},
		{"Visual C++ y .NET Framework", func() { collectDeps(res) }},
		{"Visor de eventos", func() { collectEvents(ctx, res) }},
		{"Windows Installer (msiexec)", func() { collectMSI(res) }},
		{"Registro de SQL Server (ERRORLOG)", func() { collectSQLLog(res) }},
		{"Permisos de carpetas de datos y respaldo", func() { collectPerms(res) }},
	}
	for i, s := range steps {
		if ctx.Err() != nil {
			res.Cancelled = true
			break
		}
		if progress != nil {
			progress(i, len(steps), s.name)
		}
		func() {
			defer func() {
				if p := recover(); p != nil {
					res.CheckErrors = append(res.CheckErrors, fmt.Sprintf("%s: error interno %v\n%s", s.name, p, debug.Stack()))
				}
			}()
			s.fn()
		}()
	}
	if progress != nil {
		progress(len(steps), len(steps), "Listo")
	}
	if ctx.Err() != nil {
		res.Cancelled = true
	}
	sort.SliceStable(res.Findings, func(i, j int) bool { return res.Findings[i].Sev > res.Findings[j].Sev })
	res.Finished = time.Now()
	return res
}

// TestLaunch abre SoftRestaurant y observa durante wait si sigue abierto o se cierra,
// y qué eventos nuevos aparecen. No modifica nada de Windows.
func TestLaunch(ctx context.Context, exe string, wait time.Duration) *LaunchTest {
	lt := &LaunchTest{Exe: exe, Started: time.Now()}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		lt.Err = err.Error()
		return lt
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		lt.ExitCode = uint32(cmd.ProcessState.ExitCode())
	case <-time.After(wait):
		lt.Running = true
	case <-ctx.Done():
		lt.Running = cmd.ProcessState == nil
		lt.Err = "Observación cancelada por el usuario (el programa no se cerró)."
	}
	time.Sleep(3 * time.Second) // dar tiempo a que Windows registre el evento
	ms := time.Since(lt.Started).Milliseconds() + 2000
	q := fmt.Sprintf(`*[System[Provider[@Name='Application Error' or @Name='.NET Runtime' or @Name='Windows Error Reporting' or @Name='SideBySide' or @Name='Application Hang'] and TimeCreated[timediff(@SystemTime) <= %d]]]`, ms)
	evs, err := QueryEvents(context.Background(), "Application", q, 30)
	if err != nil && lt.Err == "" {
		lt.Err = err.Error()
	}
	lt.Events = evs
	return lt
}

// ExitCodeText traduce códigos de salida comunes.
func ExitCodeText(c uint32) string {
	switch c {
	case 0:
		return "0 (cerró sin error reportado)"
	case 0xC0000005:
		return "0xC0000005 (violación de acceso)"
	case 0xC0000135:
		return "0xC0000135 (falta una DLL)"
	case 0xC0000142:
		return "0xC0000142 (falló la inicialización de una DLL)"
	case 0xE0434352:
		return "0xE0434352 (excepción .NET no controlada)"
	case 0xC000007B:
		return "0xC000007B (mezcla de DLL de 32 y 64 bits)"
	}
	return fmt.Sprintf("0x%08X", c)
}
