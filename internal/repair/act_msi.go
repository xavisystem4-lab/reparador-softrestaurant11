package repair

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"softgala/reparador-sr11/internal/diag"
	"softgala/reparador-sr11/internal/winutil"
)

// Reparaciones de Windows Installer (msiexec / servicio msiserver), equivalentes a las que
// propone la Herramienta de reparación de .NET Framework de Microsoft. No borran programas,
// pero NO se presentan como «sin riesgo»: se bloquean si hay una instalación MSI en curso.

// msiBusy se puede sustituir en pruebas.
var msiBusy = diag.MSIInstallInProgress

const (
	netFxToolURL  = "https://download.microsoft.com/download/2/B/D/2BDE5459-2225-48B8-830C-AE19CAF038F1/NetFxRepairTool.exe"
	netFxToolPage = "https://www.microsoft.com/download/details.aspx?id=30135"
)

// msiEvidence resume la evidencia del diagnóstico sobre Windows Installer.
func msiEvidence(res *diag.Result) (string, bool) {
	m := res.MSI
	var why []string
	if !m.Service.Found {
		why = append(why, "No se encontró el servicio Windows Installer (msiserver).")
	} else if m.Service.Win32ExitCode != 0 && m.Service.Win32ExitCode != 1077 {
		why = append(why, fmt.Sprintf("El servicio msiserver terminó con código Win32 %d.", m.Service.Win32ExitCode))
	}
	if n := len(m.FailEvents); n > 0 {
		e := m.FailEvents[0]
		why = append(why, fmt.Sprintf("%d evento(s) de instalaciones MSI fallidas; el más reciente: %s MsiInstaller %d.", n, e.Time.Format("2006-01-02 15:04"), e.ID))
	}
	if len(why) == 0 {
		return "El diagnóstico no encontró fallos de Windows Installer. Úselo solo si la Herramienta de reparación de .NET de Microsoft " +
			"(u otro instalador) señaló a Windows Installer como el problema.", false
	}
	return strings.Join(why, "\n") + "\n(Indica que revisar Windows Installer tiene sentido; no confirma que sea la causa de que SoftRestaurant no abra.)", true
}

// checkNotBusy impide tocar Windows Installer si hay una instalación activa.
func checkNotBusy() error {
	if busy, why := msiBusy(); busy {
		return fmt.Errorf("no se ejecutó: %s. Espere a que termine esa instalación (o reinicie la PC) y vuelva a intentarlo", why)
	}
	return nil
}

func msiBusyReason(res *diag.Result) string {
	if res.MSI.Busy {
		return "hay una instalación MSI en curso (" + res.MSI.BusyEvidence + "). Espere a que termine y repita el diagnóstico."
	}
	return ""
}

// ---------- 1. Volver a registrar Windows Installer ----------

func msiexecTargets() []string {
	t := []string{filepath.Join(winutil.SystemDir(), "msiexec.exe")}
	if winutil.Is64BitOS() {
		if p := filepath.Join(winutil.SysWOW64Dir(), "msiexec.exe"); fileExists(p) {
			t = append(t, p)
		}
	}
	return t
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func actMsiReregister(res *diag.Result) *Action {
	why, ev := msiEvidence(res)
	a := &Action{
		ID: "msi-reregister", Title: "Volver a registrar Windows Installer (msiexec)",
		Why:        why,
		NeedsAdmin: true, ModifiesPC: true, Duration: "menos de 1 minuto", Recommended: ev,
		NotChanged: []string{"Programas instalados (no se instala ni desinstala nada).", "SoftRestaurant, SQL Server, bases de datos y .NET.",
			"El tipo de inicio del servicio: si Windows lo cambiara al registrarlo, la herramienta lo devuelve a su valor anterior."},
		Cancelable: "se detiene después del comando en curso; si ya se desregistró, igualmente se vuelve a registrar antes de terminar.",
	}
	for _, p := range msiexecTargets() {
		a.Commands = append(a.Commands, p+" /unregister", p+" /regserver")
	}
	a.Changes = []string{
		"Quitar y volver a crear el registro de Windows Installer en Windows (su servidor COM y el servicio msiserver), con la versión de 64 bits y, si existe, la de 32 bits.",
		"Durante unos segundos Windows Installer no estará disponible.",
		"Al terminar se comprueba que el servicio msiserver exista de nuevo. La salida se guarda en " + OutputsDir(),
	}
	if r := msiBusyReason(res); r != "" {
		a.Reason = r
	} else {
		a.Available = true
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		if err := checkNotBusy(); err != nil {
			return "", err
		}
		before := diag.QueryService(diag.MSIServiceName)
		var problems []string
		for _, exe := range msiexecTargets() {
			// /unregister y luego /regserver SIEMPRE, aunque el primero falle o se cancele:
			// nunca se deja Windows Installer desregistrado.
			for _, arg := range []string{"/unregister", "/regserver"} {
				runCtx := ctx
				if arg == "/regserver" {
					runCtx = context.Background()
				}
				c, cancel := context.WithTimeout(runCtx, 2*time.Minute)
				out(exe + " " + arg + " …\r\n")
				code, err := RunLogged(c, outFile("msiexec"+strings.TrimPrefix(arg, "/")), out, exe, arg)
				cancel()
				if err != nil || code != 0 {
					problems = append(problems, fmt.Sprintf("%s %s: código %d %v", exe, arg, code, errOrEmpty(err)))
				}
			}
			if ctx.Err() != nil {
				break
			}
		}
		after := diag.QueryService(diag.MSIServiceName)
		if !after.Found {
			return "", fmt.Errorf("después de registrar, el servicio msiserver no existe (%s). Ejecute DISM y SFC desde esta herramienta y repita. Detalle: %s",
				after.Err, strings.Join(problems, "; "))
		}
		restored := ""
		if before.Found && after.StartTypeRaw != before.StartTypeRaw {
			if err := setStartType(diag.MSIServiceName, before.StartTypeRaw); err == nil {
				restored = " El tipo de inicio se devolvió a «" + before.StartType + "»."
			} else {
				restored = fmt.Sprintf(" Aviso: el tipo de inicio cambió de «%s» a «%s» y no se pudo devolver (%v).", before.StartType, after.StartType, err)
			}
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("cancelado por el usuario; Windows Installer quedó registrado de nuevo.%s", restored)
		}
		if len(problems) > 0 {
			return "", fmt.Errorf("algún comando no terminó bien: %s. El servicio msiserver existe.%s", strings.Join(problems, "; "), restored)
		}
		return "Observado: Windows Installer se volvió a registrar y el servicio msiserver existe (estado «" + after.State + "»)." + restored +
			"\nSiguiente: «Reiniciar el servicio Windows Installer», luego reinicie la PC y reintente la instalación que fallaba.", nil
	}
	return a
}

func errOrEmpty(err error) string {
	if err == nil {
		return ""
	}
	return "(" + err.Error() + ")"
}

func setStartType(name string, startType uint32) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	sv, err := m.OpenService(name)
	if err != nil {
		return err
	}
	defer sv.Close()
	c, err := sv.Config()
	if err != nil {
		return err
	}
	c.StartType = startType
	c.ServiceStartName, c.Password = "", "" // nunca se toca la cuenta
	return sv.UpdateConfig(c)
}

// ---------- 2. Reiniciar el servicio Windows Installer ----------

func actMsiRestart(res *diag.Result) *Action {
	why, ev := msiEvidence(res)
	s := res.MSI.Service
	a := &Action{
		ID: "msi-restart", Title: "Reiniciar el servicio Windows Installer (msiserver)",
		Why:        why,
		NeedsAdmin: true, ModifiesPC: true, Duration: "menos de 1 minuto", Recommended: ev,
		Changes: []string{
			"Detener el servicio Windows Installer (si está en ejecución) y volver a iniciarlo, como «Reiniciar» en services.msc.",
			"Si algo falla o se cancela después de detenerlo, la herramienta lo vuelve a iniciar: no lo deja detenido.",
		},
		Commands:   []string{"Administrador de servicios: ControlService(msiserver, STOP) → StartService(msiserver)"},
		NotChanged: []string{"Tipo de inicio y cuenta del servicio.", "Programas instalados, SoftRestaurant, SQL Server y bases de datos."},
		Cancelable: "se deja de esperar, pero si el servicio ya se detuvo se vuelve a iniciar antes de terminar.",
	}
	switch {
	case !s.Found:
		a.Reason = "el servicio msiserver no existe. Use primero «Volver a registrar Windows Installer»."
	case s.StartTypeRaw == windows.SERVICE_DISABLED:
		a.Reason = "el servicio está deshabilitado. Use primero «Permitir que Windows Installer se inicie (Manual)»."
	case res.MSI.Busy:
		a.Reason = msiBusyReason(res)
	default:
		a.Available = true
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		if err := checkNotBusy(); err != nil {
			return "", err
		}
		return restartService(ctx, diag.MSIServiceName, 30*time.Second, out)
	}
	return a
}

// svcControl abstrae el servicio para poder probar restartService sin Windows.
type svcControl interface {
	Query() (svc.Status, error)
	Control(svc.Cmd) (svc.Status, error)
	Start(...string) error
}

func restartService(ctx context.Context, name string, wait time.Duration, out func(string)) (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", err
	}
	defer m.Disconnect()
	sv, err := m.OpenService(name)
	if err != nil {
		return "", err
	}
	defer sv.Close()
	return restartWith(ctx, sv, name, wait, 500*time.Millisecond, out)
}

func waitState(ctx context.Context, s svcControl, want svc.State, wait, poll time.Duration) (svc.Status, error) {
	deadline := time.Now().Add(wait)
	for {
		st, err := s.Query()
		if err != nil || st.State == want {
			return st, err
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("no llegó al estado esperado en %s (estado %d)", wait, st.State)
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func restartWith(ctx context.Context, s svcControl, name string, wait, poll time.Duration, out func(string)) (string, error) {
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	stoppedByUs := false
	// Garantía: si lo detuvimos, al salir debe quedar en ejecución (aunque se cancele o falle).
	ensure := func() error {
		if !stoppedByUs {
			return nil
		}
		bg := context.Background()
		if cur, err := s.Query(); err == nil && (cur.State == svc.Running || cur.State == svc.StartPending) {
			_, err := waitState(bg, s, svc.Running, wait, poll)
			return err
		}
		if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		_, err := waitState(bg, s, svc.Running, wait, poll)
		return err
	}
	if st.State != svc.Stopped {
		out("Deteniendo " + name + " …\r\n")
		stoppedByUs = true
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			if e2 := ensure(); e2 != nil {
				return "", fmt.Errorf("Windows no pudo detener %s (%v) y tampoco confirmar que siga en ejecución (%v)", name, err, e2)
			}
			return "", fmt.Errorf("Windows no pudo detener %s: %v. El servicio sigue en ejecución; no se cambió nada", name, err)
		}
		if _, err := waitState(ctx, s, svc.Stopped, wait, poll); err != nil {
			if e2 := ensure(); e2 != nil {
				return "", fmt.Errorf("el servicio no se detuvo (%v) y no se pudo volver a iniciar (%v)", err, e2)
			}
			return "", fmt.Errorf("el servicio no se detuvo (%v); se dejó en ejecución", err)
		}
		out("  detenido.\r\n")
	} else {
		out(name + " estaba detenido (normal: Windows lo inicia cuando hace falta). Se inicia para comprobar que arranca.\r\n")
		stoppedByUs = true // a partir de aquí, si se inicia debe quedar en ejecución
	}
	if err := ctx.Err(); err != nil {
		if e2 := ensure(); e2 != nil {
			return "", fmt.Errorf("cancelado; además no se pudo volver a iniciar %s: %v", name, e2)
		}
		return "", fmt.Errorf("cancelado por el usuario; %s quedó en ejecución", name)
	}
	out("Iniciando " + name + " …\r\n")
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		// Start puede fallar de forma transitoria. Como ya detenimos el servicio,
		// hacemos un último intento independiente del contexto antes de informar.
		if e2 := ensure(); e2 != nil {
			return "", fmt.Errorf("Windows no pudo iniciar %s (%v) y tampoco se pudo recuperar a «En ejecución» (%v)", name, err, e2)
		}
		return "", fmt.Errorf("Windows no pudo iniciar %s al primer intento (%v); se recuperó y quedó en ejecución. Pruebe «Volver a registrar Windows Installer» y repita", name, err)
	}
	if _, err := waitState(ctx, s, svc.Running, wait, poll); err != nil {
		if e2 := ensure(); e2 != nil {
			return "", fmt.Errorf("%s no llegó a «En ejecución»: %v", name, e2)
		}
	}
	return "Observado: el servicio " + name + " se reinició y está en ejecución.\nSiguiente: reinicie la PC y vuelva a instalar lo que fallaba (vea «Reiniciar y reintentar»).", nil
}

// ---------- 3. Habilitar el servicio si está deshabilitado (confirmación aparte) ----------

func actMsiManual(res *diag.Result) *Action {
	s := res.MSI.Service
	a := &Action{
		ID: "msi-manual", Title: "Permitir que Windows Installer se inicie (inicio «Manual»)",
		NeedsAdmin: true, ModifiesPC: true, Duration: "unos segundos",
		Changes:  []string{"Tipo de inicio de msiserver: «" + s.StartType + "» → «Manual» (el valor de fábrica de Windows: arranca solo cuando se instala algo)."},
		Commands: []string{"Administrador de servicios: ChangeServiceConfig(msiserver, SERVICE_DEMAND_START)"},
		NotChanged: []string{"Cuenta del servicio y su estado actual.", "Programas instalados, SoftRestaurant, SQL Server y bases de datos.",
			"Si una directiva de la empresa lo deshabilitó, puede volver a deshabilitarlo; consulte a su administrador."},
		Cancelable: "no se aplica el cambio.",
	}
	switch {
	case !s.Found:
		a.Reason = "el servicio msiserver no existe."
	case s.StartTypeRaw != windows.SERVICE_DISABLED:
		a.Reason = "el servicio no está deshabilitado (inicio «" + s.StartType + "»)."
	default:
		a.Available, a.Recommended = true, true
		a.Why = "El servicio Windows Installer está DESHABILITADO: ninguna instalación ni reparación MSI puede funcionar (SoftRestaurant, Visual C++, actualizaciones de .NET)."
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		if err := setStartType(diag.MSIServiceName, windows.SERVICE_DEMAND_START); err != nil {
			return "", err
		}
		if s2 := diag.QueryService(diag.MSIServiceName); s2.StartTypeRaw != windows.SERVICE_DEMAND_START {
			return "", fmt.Errorf("no se pudo comprobar el cambio (inicio actual «%s»)", s2.StartType)
		}
		return "Observado: msiserver ahora tiene inicio «Manual». Siguiente: «Reiniciar el servicio Windows Installer».", nil
	}
	return a
}

// ---------- 4. Herramienta oficial de reparación de .NET Framework ----------

func actNetFxRepairTool(res *diag.Result) *Action {
	_, ev := msiEvidence(res)
	a := &Action{
		ID: "netfx-tool", Title: "Ejecutar la Herramienta de reparación de .NET Framework (Microsoft)", Available: true,
		Why: "Es la herramienta oficial de Microsoft que detecta problemas de .NET y de Windows Installer y propone sus propios arreglos " +
			"(por ejemplo, volver a registrar o reiniciar Windows Installer). En Windows 10 1809, .NET 4.7.2 es parte del sistema; esta herramienta no lo reinstala.",
		Changes: []string{
			"Descargar NetFxRepairTool.exe desde " + netFxToolURL,
			"Comprobar que la firma digital sea válida y de Microsoft (si no lo es, se borra la descarga y NO se ejecuta).",
			"Abrir la herramienta de Microsoft: usted ve sus pasos y decide en su propia ventana (Next / Finish). Los cambios los aplica ella, no esta app.",
			"Al cerrarla, se copia el archivo .cab con sus registros (si lo generó) a " + OutputsDir(),
		},
		Commands:   []string{"NetFxRepairTool.exe (interactiva, sin parámetros)"},
		NotChanged: []string{"Esta app no aplica cambios por su cuenta en este paso.", "SoftRestaurant, SQL Server y bases de datos."},
		NeedsAdmin: true, ModifiesPC: true, Duration: "5 a 15 minutos", Recommended: ev,
		Cancelable: "se cierra la herramienta de Microsoft; lo que ya haya aplicado queda aplicado.",
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		dir := filepath.Join(winutil.LocalAppDataDir(), "descargas", stamp())
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		dst := filepath.Join(dir, "NetFxRepairTool.exe")
		out("Descargando " + netFxToolURL + " …\r\n")
		if err := download(ctx, netFxToolURL, dst); err != nil {
			winutil.OpenURL(netFxToolPage)
			return "", fmt.Errorf("descarga fallida (%v). Se abrió la página oficial de Microsoft para descargarla a mano", err)
		}
		sig := winutil.VerifySignature(dst)
		out(fmt.Sprintf("Firma: válida=%v, firmante=%q\r\n", sig.Valid, sig.Subject))
		if !sig.Valid || !strings.EqualFold(strings.TrimSpace(sig.Subject), "Microsoft Corporation") {
			os.Remove(dst)
			return "", fmt.Errorf("la firma no es válida o el firmante no coincide exactamente con Microsoft Corporation (%s %s); no se ejecutó", sig.Subject, sig.Err)
		}
		start := time.Now()
		out("Abriendo la Herramienta de reparación de .NET Framework. Siga sus pasos en su ventana.\r\n" +
			"Cuando le pregunte si se resolvió: NO la cierre todavía; reintente primero la instalación que fallaba.\r\n")
		cmd := exec.CommandContext(ctx, dst) // ventana visible: es interactiva
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			return "", err
		}
		werr := cmd.Wait()
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		cabs := collectNetFxCabs(start, out)
		if ctx.Err() != nil {
			return "", fmt.Errorf("cancelado por el usuario: se cerró la herramienta de Microsoft. %s", cabs)
		}
		if werr != nil && code < 0 {
			return "", werr
		}
		return fmt.Sprintf("Observado: la herramienta de Microsoft se cerró (código %d). %s\nSiguiente: reinicie la PC y vuelva a instalar lo que fallaba.", code, cabs), nil
	}
	return a
}

// collectNetFxCabs copia (no mueve) los .cab generados por la herramienta después de start.
func collectNetFxCabs(start time.Time, out func(string)) string {
	home := os.Getenv("USERPROFILE")
	dirs := []string{os.TempDir(), filepath.Join(home, "Desktop"), filepath.Join(home, "Downloads"), filepath.Join(home, "OneDrive", "Desktop")}
	var copied []string
	seen := map[string]bool{}
	for _, d := range dirs {
		matches, _ := filepath.Glob(filepath.Join(d, "*.cab"))
		for _, p := range matches {
			st, err := os.Stat(p)
			if err != nil || st.ModTime().Before(start) || seen[strings.ToLower(p)] {
				continue
			}
			seen[strings.ToLower(p)] = true
			dst := filepath.Join(OutputsDir(), "netfxrepair_"+stamp()+"_"+filepath.Base(p))
			if err := copyNew(p, dst); err == nil {
				copied = append(copied, dst)
				out("Registro de la herramienta copiado: " + dst + "\r\n")
			}
		}
	}
	if len(copied) == 0 {
		return "No se encontró un archivo .cab nuevo (la herramienta solo lo crea si se lo pide). Si lo guardó en otra carpeta, agréguelo al paquete de soporte."
	}
	return "Registros (.cab) copiados a: " + strings.Join(copied, ", ") + ". Inclúyalos en el paquete de soporte."
}

func copyNew(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, in); err != nil {
		f.Close()
		os.Remove(dst)
		return err
	}
	return f.Close()
}

// ---------- 5. Guía «Reiniciar y reintentar» (no modifica nada) ----------

func actRebootRetry(res *diag.Result) *Action {
	m := res.MSI
	a := &Action{
		ID: "reboot-retry", Title: "Guía: reiniciar la PC y reintentar la instalación", Available: true,
		Why: "Después de reparar Windows Installer o .NET, los cambios se completan al reiniciar. Esta herramienta NUNCA reinicia el equipo por su cuenta.",
		Changes: []string{
			"1. Si está abierta la Herramienta de reparación de .NET de Microsoft: reintente primero la instalación con su ventana abierta. " +
				"Antes de reiniciar, respóndale (Finish si funcionó; «no se resolvió» si sigue fallando, para que genere el .cab con registros), porque al reiniciar se cierra.",
			"2. Guarde su trabajo y reinicie la PC (Inicio → Inicio/Apagado → Reiniciar).",
			"3. Vuelva a instalar lo que fallaba (.NET, Visual C++ o SoftRestaurant).",
			"4. Abra esta herramienta, use «Probar apertura» y repita el diagnóstico: solo así se comprueba el efecto.",
			"5. Si sigue fallando, genere el «Paquete para soporte (ZIP)» e incluya el .cab de Microsoft.",
		},
		NotChanged: []string{"Este paso solo muestra la guía y anota en el registro que se consultó; no modifica Windows."},
	}
	if m.RebootPending {
		a.Recommended = true
		a.Why += "\nWindows indica un reinicio pendiente:\n" + strings.Join(m.RebootReasons, "\n")
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		pend := "Windows no indicaba reinicio pendiente en el último diagnóstico."
		if m.RebootPending {
			pend = "Windows indicaba un reinicio pendiente en el último diagnóstico."
		}
		return "Guía mostrada. " + pend + " Reinicie la PC usted mismo cuando esté listo y reintente la instalación.", nil
	}
	return a
}
