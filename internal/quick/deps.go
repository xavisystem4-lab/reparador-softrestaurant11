package quick

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ProcResult es el resultado de un proceso hijo.
type ProcResult struct {
	ExitCode uint32
	Output   string
	TimedOut bool
}

// Deps agrupa todo lo que toca el sistema, para poder simularlo en las pruebas.
type Deps struct {
	WinDir            string
	Is64OS            bool
	GOARCH            string
	Environ           func() []string
	IsAdmin           func() bool
	FileExists        func(path string) bool
	ListDir           func(dir string) ([]string, error)
	Run               func(ctx context.Context, exe string, args, env []string, timeout time.Duration) (ProcResult, error)
	Launch            func(ctx context.Context, exe string, env []string, observe time.Duration) (running bool, exit uint32, err error)
	EnvVar            func(machine bool, name string) (value string, found bool)
	DeleteEnvVar      func(machine bool, name string) error
	ExportEnvKey      func(ctx context.Context, machine bool, dest string) error
	PrepareDir        func(ctx context.Context, dir, account string) (created bool, err error)
	InstanceBackupDir func(instance string) string
	OpenSQL           func(ctx context.Context, instance string) (SQLConn, error)
	Service           ServiceAPI
}

// RealDeps usa Windows de verdad. La herramienta no carga .NET: todo lo que use .NET va en procesos hijos.
func RealDeps() *Deps {
	win := winDir()
	return &Deps{
		WinDir:            win,
		Is64OS:            runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" || fileExists(filepath.Join(win, "SysWOW64")),
		GOARCH:            runtime.GOARCH,
		Environ:           os.Environ,
		IsAdmin:           func() bool { return windows.GetCurrentProcessToken().IsElevated() },
		FileExists:        fileExists,
		ListDir:           listDir,
		Run:               runProc,
		Launch:            launchObserve,
		EnvVar:            readEnvVar,
		DeleteEnvVar:      deleteEnvVar,
		ExportEnvKey:      exportEnvKey,
		PrepareDir:        prepareDir,
		InstanceBackupDir: instanceBackupDir,
		OpenSQL:           openSQL,
		Service:           winService{},
	}
}

func winDir() string {
	if w := os.Getenv("WINDIR"); w != "" {
		return w
	}
	return `C:\Windows`
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func listDir(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, filepath.Join(dir, e.Name()))
	}
	return out, nil
}

// childEnv copia el entorno quitando TODAS las variables COMPlus_* (NGEN falla con 0x80131F06
// si hereda COMPlus_ZapDisable) y, si se pide, añade COMPlus_ZapDisable=1 solo para ese hijo.
func childEnv(base []string, zap bool) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if strings.HasPrefix(strings.ToUpper(kv), "COMPLUS_") {
			continue
		}
		out = append(out, kv)
	}
	if zap {
		out = append(out, "COMPlus_ZapDisable=1")
	}
	return out
}

func runProc(ctx context.Context, exe string, args, env []string, timeout time.Duration) (ProcResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, args...)
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	err := cmd.Run()
	res := ProcResult{Output: buf.String()}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.ExitCode = uint32(ee.ExitCode())
		return res, nil
	}
	if err != nil {
		return res, err
	}
	return res, nil
}

// launchObserve abre el programa y espera hasta observe. Si sigue abierto, se deja abierto.
func launchObserve(ctx context.Context, exe string, env []string, observe time.Duration) (bool, uint32, error) {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return false, 0, err
	}
	done := make(chan uint32, 1)
	go func() {
		err := cmd.Wait()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			done <- uint32(ee.ExitCode())
			return
		}
		done <- 0
	}()
	select {
	case code := <-done:
		return false, code, nil
	case <-time.After(observe):
		return true, 0, nil
	case <-ctx.Done():
		return true, 0, ctx.Err()
	}
}

const machineEnvPath = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`

func envKeyName(machine bool) string {
	if machine {
		return `HKLM\` + machineEnvPath
	}
	return `HKCU\Environment`
}

func openEnvKey(machine bool, access uint32) (registry.Key, error) {
	if machine {
		return registry.OpenKey(registry.LOCAL_MACHINE, machineEnvPath, access)
	}
	return registry.OpenKey(registry.CURRENT_USER, "Environment", access)
}

func readEnvVar(machine bool, name string) (string, bool) {
	k, err := openEnvKey(machine, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrUnexpectedType) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	return v, true
}

func deleteEnvVar(machine bool, name string) error {
	k, err := openEnvKey(machine, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil {
		return err
	}
	broadcastEnvChange()
	return nil
}

var procSendMessageTimeoutW = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// broadcastEnvChange avisa a Windows de que cambió el entorno (WM_SETTINGCHANGE "Environment").
func broadcastEnvChange() {
	p, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	procSendMessageTimeoutW.Call(0xFFFF, 0x001A, 0, uintptr(unsafe.Pointer(p)), 0x0002, 5000, uintptr(unsafe.Pointer(&result)))
}

// exportEnvKey guarda la clave de entorno en un .reg NUEVO con reg.exe (nativo).
func exportEnvKey(ctx context.Context, machine bool, dest string) error {
	if fileExists(dest) {
		return fmt.Errorf("ya existe %s; no se sobrescribe", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	r, err := runProc(ctx, filepath.Join(winDir(), "System32", "reg.exe"), []string{"export", envKeyName(machine), dest}, os.Environ(), time.Minute)
	if err != nil {
		return err
	}
	if r.TimedOut || r.ExitCode != 0 {
		return fmt.Errorf("reg export terminó con %s: %s", hexCode(r.ExitCode), strings.TrimSpace(r.Output))
	}
	return nil
}

// prepareDir crea la carpeta de respaldo si no existe y da Modificar SOLO a la cuenta del servicio.
func prepareDir(ctx context.Context, dir, account string) (bool, error) {
	if st, err := os.Stat(dir); err == nil {
		if !st.IsDir() {
			return false, fmt.Errorf("%s existe pero no es una carpeta", dir)
		}
		return false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	icacls := filepath.Join(winDir(), "System32", "icacls.exe")
	r, err := runProc(ctx, icacls, []string{dir, "/grant", account + ":(OI)(CI)M"}, os.Environ(), time.Minute)
	if err != nil {
		return true, err
	}
	if r.TimedOut || r.ExitCode != 0 {
		return true, fmt.Errorf("icacls terminó con %s: %s", hexCode(r.ExitCode), strings.TrimSpace(r.Output))
	}
	return true, nil
}

// instanceBackupDir lee el directorio de respaldos de la instancia desde el registro.
func instanceBackupDir(instance string) string {
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Microsoft SQL Server\Instance Names\SQL`, registry.QUERY_VALUE|view)
		if err != nil {
			continue
		}
		id, _, err := k.GetStringValue(instance)
		k.Close()
		if err != nil || id == "" {
			continue
		}
		k2, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Microsoft SQL Server\`+id+`\MSSQLServer`, registry.QUERY_VALUE|view)
		if err != nil {
			continue
		}
		dir, _, err := k2.GetStringValue("BackupDirectory")
		k2.Close()
		if err == nil && dir != "" {
			return dir
		}
	}
	return ""
}