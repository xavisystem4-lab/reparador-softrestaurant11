package repair

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"softgala/reparador-sr11/internal/diag"
)

// fakeSvc simula un servicio de Windows.
type fakeSvc struct {
	state         svc.State
	stopErr       error
	startErr      error
	startErrCount int
	starts        int
	stopNever     bool // Control(Stop) no llega a detenerlo
}

func (f *fakeSvc) Query() (svc.Status, error) { return svc.Status{State: f.state}, nil }
func (f *fakeSvc) Control(c svc.Cmd) (svc.Status, error) {
	if f.stopErr != nil {
		return svc.Status{State: f.state}, f.stopErr
	}
	if !f.stopNever {
		f.state = svc.Stopped
	} else {
		f.state = svc.StopPending
	}
	return svc.Status{State: f.state}, nil
}
func (f *fakeSvc) Start(...string) error {
	f.starts++
	if f.startErrCount > 0 {
		f.startErrCount--
		return windows.ERROR_SERVICE_REQUEST_TIMEOUT
	}
	if f.startErr != nil {
		return f.startErr
	}
	f.state = svc.Running
	return nil
}

func TestRestartRetriesStartAfterTransientFailure(t *testing.T) {
	f := &fakeSvc{state: svc.Running, startErrCount: 1}
	_, err := restartWith(context.Background(), f, "msiserver", 50*time.Millisecond, time.Millisecond, nop)
	if err == nil || !strings.Contains(err.Error(), "se recuperó") {
		t.Fatalf("se esperaba error informativo tras recuperarse: %v", err)
	}
	if f.state != svc.Running || f.starts != 2 {
		t.Fatalf("el servicio no se recuperó: estado %d, starts %d", f.state, f.starts)
	}
}

func nop(string) {}

func TestRestartRunningService(t *testing.T) {
	f := &fakeSvc{state: svc.Running}
	if _, err := restartWith(context.Background(), f, "msiserver", 50*time.Millisecond, time.Millisecond, nop); err != nil {
		t.Fatal(err)
	}
	if f.state != svc.Running || f.starts != 1 {
		t.Fatalf("estado %d, starts %d", f.state, f.starts)
	}
}

func TestRestartNeverLeavesStoppedOnCancel(t *testing.T) {
	f := &fakeSvc{state: svc.Running}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelado desde el principio: aun así no debe quedar detenido
	_, err := restartWith(ctx, f, "msiserver", 50*time.Millisecond, time.Millisecond, nop)
	if err == nil {
		t.Fatal("se esperaba error de cancelación")
	}
	if f.state != svc.Running {
		t.Fatalf("el servicio quedó en estado %d", f.state)
	}
}

func TestRestartStopTimeoutRestarts(t *testing.T) {
	f := &fakeSvc{state: svc.Running, stopNever: true}
	if _, err := restartWith(context.Background(), f, "msiserver", 20*time.Millisecond, time.Millisecond, nop); err == nil {
		t.Fatal("se esperaba error si no se detiene")
	}
	if f.state != svc.Running {
		t.Fatalf("debe quedar en ejecución, estado %d", f.state)
	}
}

func TestRestartStopRefused(t *testing.T) {
	f := &fakeSvc{state: svc.Running, stopErr: windows.ERROR_ACCESS_DENIED}
	_, err := restartWith(context.Background(), f, "msiserver", 20*time.Millisecond, time.Millisecond, nop)
	if err == nil || !strings.Contains(err.Error(), "no se cambió nada") {
		t.Fatalf("error inesperado: %v", err)
	}
}

func TestMsiActionsBlockedWhenBusy(t *testing.T) {
	old := msiBusy
	defer func() { msiBusy = old }()
	msiBusy = func() (bool, string) { return true, "instalación de prueba" }
	res := &diag.Result{}
	res.MSI.Service = diag.ServiceInfo{Found: true, State: "Detenido", StartTypeRaw: windows.SERVICE_DEMAND_START}
	for _, a := range []*Action{actMsiReregister(res), actMsiRestart(res)} {
		_, err := a.Run(context.Background(), a, nop)
		if err == nil || !strings.Contains(err.Error(), "no se ejecutó") {
			t.Fatalf("%s debía bloquearse: %v", a.ID, err)
		}
	}
	res.MSI.Busy, res.MSI.BusyEvidence = true, "x"
	if actMsiReregister(res).Available || actMsiRestart(res).Available {
		t.Fatal("con instalación en curso los pasos no deben estar disponibles")
	}
}

func TestMsiAvailability(t *testing.T) {
	res := &diag.Result{}
	res.MSI.Service = diag.ServiceInfo{Found: true, StartType: "Deshabilitado", StartTypeRaw: windows.SERVICE_DISABLED}
	if !actMsiManual(res).Available || actMsiRestart(res).Available {
		t.Fatal("deshabilitado: debe ofrecerse «Manual» y bloquear el reinicio")
	}
	res.MSI.Service.StartTypeRaw = windows.SERVICE_DEMAND_START
	if actMsiManual(res).Available || !actMsiRestart(res).Available {
		t.Fatal("manual: no debe ofrecerse «Manual» y sí el reinicio")
	}
	if actMsiRestart(res).Recommended {
		t.Fatal("sin evidencia no debe marcarse como recomendado")
	}
	res.MSI.FailEvents = []diag.EventRecord{{Provider: "MsiInstaller", ID: 11708, Time: time.Now()}}
	if !actMsiReregister(res).Recommended {
		t.Fatal("con eventos 11708 debe recomendarse")
	}
}

func TestIsMSIFailure(t *testing.T) {
	if !diag.IsMSIFailure(diag.EventRecord{Provider: "MsiInstaller", ID: 11708, Level: "Información"}) {
		t.Fatal("11708 es fallo")
	}
	if diag.IsMSIFailure(diag.EventRecord{Provider: "MsiInstaller", ID: 11707, Level: "Información"}) {
		t.Fatal("11707 (instalación correcta) no es fallo")
	}
	if diag.IsMSIFailure(diag.EventRecord{Provider: "Application Error", ID: 1000, Level: "Error"}) {
		t.Fatal("otro origen no es de MSI")
	}
}
