package diag

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"softgala/reparador-sr11/internal/winutil"
)

// MSIServiceName es el servicio Windows Installer.
const MSIServiceName = "msiserver"

// MSIInfo es el estado de Windows Installer (solo lectura).
type MSIInfo struct {
	Service        ServiceInfo
	Busy           bool     // hay una instalación en curso (mutex Global\_MSIExecute)
	BusyEvidence   string   // por qué se considera ocupado
	MsiexecProcs   int      // procesos msiexec.exe en ejecución (informativo)
	RebootPending  bool     // Windows espera un reinicio
	RebootReasons  []string // claves que lo indican
	FailEvents     []EventRecord
	MsiexecPaths   []string // msiexec.exe encontrados (System32 / SysWOW64)
	MsiexecVersion string
}

// MSIFailIDs son eventos de MsiInstaller que indican una instalación fallida.
// 11708: la instalación falló; 1013/1015: Windows Installer no pudo iniciarse o
// fallo de su servicio; 10005/11603/11722: errores típicos de acciones del paquete.
var MSIFailIDs = map[uint32]string{
	11708: "la instalación del producto falló",
	1013:  "Windows Installer no pudo iniciar o se cerró de forma inesperada",
	1015:  "Windows Installer no pudo acceder a su servicio",
	10005: "error durante una acción del paquete",
	11603: "error fatal durante la instalación (1603)",
	11722: "error en un programa ejecutado por el paquete (1722)",
}

// IsMSIFailure indica si un evento de MsiInstaller representa un fallo.
func IsMSIFailure(e EventRecord) bool {
	if !strings.EqualFold(e.Provider, "MsiInstaller") {
		return false
	}
	if _, ok := MSIFailIDs[e.ID]; ok {
		return true
	}
	return e.Level == "Error" || e.Level == "Crítico"
}

// MSIInstallInProgress comprueba si Windows Installer está ejecutando una
// instalación. Windows crea el mutex Global\_MSIExecute mientras dura cualquier
// instalación, reparación o desinstalación MSI. Solo lo abre para consultar.
func MSIInstallInProgress() (bool, string) {
	name, _ := windows.UTF16PtrFromString(`Global\_MSIExecute`)
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err == nil {
		windows.CloseHandle(h)
		return true, `existe el indicador Global\_MSIExecute: hay una instalación MSI en curso`
	}
	if err == windows.ERROR_ACCESS_DENIED {
		// Existe pero no se puede abrir: igualmente indica una instalación activa.
		return true, `existe el indicador Global\_MSIExecute (acceso denegado al consultarlo): hay una instalación MSI en curso`
	}
	if err != windows.ERROR_FILE_NOT_FOUND {
		// Si no podemos determinar si hay una transacción activa, se bloquea por
		// seguridad en lugar de asumir que el motor está libre.
		return true, fmt.Sprintf("no se pudo comprobar el indicador Global\\_MSIExecute (%v); se bloquean las reparaciones por seguridad", err)
	}
	// Esta clave existe durante transacciones MSI y puede quedar tras una
	// instalación interrumpida. Ante su presencia, esperamos a que el usuario
	// reinicie o confirme que ya terminó antes de tocar Windows Installer.
	if _, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\InProgress`, true); err == nil {
		return true, `existe el indicador del Registro Installer\InProgress; se bloquean las reparaciones hasta completar o reiniciar la instalación`
	} else if err != windows.ERROR_FILE_NOT_FOUND {
		return true, fmt.Sprintf("no se pudo comprobar Installer\\InProgress (%v); se bloquean las reparaciones por seguridad", err)
	}
	return false, ""
}

// countProcesses cuenta procesos con ese nombre de imagen (informativo).
func countProcesses(image string) int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	n := 0
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if strings.EqualFold(windows.UTF16ToString(pe.ExeFile[:]), image) {
			n++
		}
	}
	return n
}

// rebootPending revisa las marcas habituales de reinicio pendiente (solo lectura).
func rebootPending() []string {
	var why []string
	if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, true); err == nil {
		if v, _, err := k.GetStringsValue("PendingFileRenameOperations"); err == nil && len(v) > 0 {
			why = append(why, fmt.Sprintf("hay %d archivo(s) que Windows reemplazará al reiniciar (PendingFileRenameOperations)", len(v)/2+len(v)%2))
		}
		k.Close()
	}
	for _, p := range []struct{ path, text string }{
		{`SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`, "el mantenimiento de componentes de Windows espera un reinicio (CBS RebootPending)"},
		{`SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`, "Windows Update espera un reinicio (RebootRequired)"},
		{`SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\InProgress`, "Windows Installer tiene una instalación interrumpida (Installer\\InProgress)"},
	} {
		if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, p.path, true); err == nil {
			k.Close()
			why = append(why, p.text)
		}
	}
	return why
}

func collectMSI(r *Result) {
	m := &r.MSI
	m.Service = QueryService(MSIServiceName)
	m.Busy, m.BusyEvidence = MSIInstallInProgress()
	m.MsiexecProcs = countProcesses("msiexec.exe")
	m.RebootReasons = rebootPending()
	m.RebootPending = len(m.RebootReasons) > 0
	for _, p := range []string{winutil.SystemDir() + `\msiexec.exe`, winutil.SysWOW64Dir() + `\msiexec.exe`} {
		if v, err := winutil.FileVersion(p); err == nil {
			m.MsiexecPaths = append(m.MsiexecPaths, p)
			if m.MsiexecVersion == "" {
				m.MsiexecVersion = v
			}
		}
	}
	for _, e := range r.Events {
		if IsMSIFailure(e) {
			m.FailEvents = append(m.FailEvents, e)
		}
	}

	s := m.Service
	switch {
	case !s.Found:
		r.add(SevProblem, "Windows Installer", "No se encontró el servicio Windows Installer (msiserver)",
			s.Err, "Sin este servicio no se pueden instalar ni reparar paquetes MSI (SoftRestaurant, Visual C++). Use «Volver a registrar Windows Installer».")
	case s.StartTypeRaw == windows.SERVICE_DISABLED:
		r.add(SevProblem, "Windows Installer", "El servicio Windows Installer está deshabilitado",
			"Tipo de inicio: "+s.StartType, "Use «Permitir que Windows Installer se inicie (Manual)» en la pestaña Reparar.")
	}
	if len(m.FailEvents) > 0 {
		var ev []string
		for i, e := range m.FailEvents {
			if i == 5 {
				ev = append(ev, fmt.Sprintf("… y %d más", len(m.FailEvents)-5))
				break
			}
			ev = append(ev, fmt.Sprintf("%s MsiInstaller %d: %s", e.Time.Format("2006-01-02 15:04"), e.ID, trunc(e.Message, 160)))
		}
		r.add(SevWarn, "Windows Installer", fmt.Sprintf("%d evento(s) de instalaciones MSI fallidas en los últimos %d días", len(m.FailEvents), r.Options.EventDays),
			strings.Join(ev, "\n"),
			"Si la Herramienta de reparación de .NET de Microsoft o estos eventos señalan a Windows Installer: «Volver a registrar Windows Installer» y después «Reiniciar el servicio Windows Installer». Luego reinicie la PC y reintente la instalación.")
	}
	if m.RebootPending {
		r.add(SevWarn, "Windows Installer", "Windows tiene un reinicio pendiente",
			strings.Join(m.RebootReasons, "\n"),
			"Reinicie la PC antes de instalar o reparar programas: con un reinicio pendiente las instalaciones MSI suelen fallar.")
	}
	if m.Busy {
		r.add(SevInfo, "Windows Installer", "Hay una instalación MSI en curso", m.BusyEvidence,
			"Espere a que termine antes de usar las reparaciones de Windows Installer.")
	}
}
