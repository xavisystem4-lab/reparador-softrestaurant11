package quick

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// ServiceInfo es el estado de un servicio de Windows.
type ServiceInfo struct {
	Exists  bool
	Running bool
	Auto    bool
}

// ServiceAPI consulta y cambia servicios con el mínimo acceso necesario.
type ServiceAPI interface {
	Query(name string) (ServiceInfo, error)
	Start(ctx context.Context, name string, timeout time.Duration) error
	SetAuto(name string) error
}

type winService struct{}

func openSvc(name string, access uint32) (windows.Handle, windows.Handle, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, 0, err
	}
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		windows.CloseServiceHandle(m)
		return 0, 0, err
	}
	s, err := windows.OpenService(m, n, access)
	if err != nil {
		windows.CloseServiceHandle(m)
		return 0, 0, err
	}
	return m, s, nil
}

func (winService) Query(name string) (ServiceInfo, error) {
	m, s, err := openSvc(name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return ServiceInfo{}, nil
		}
		return ServiceInfo{}, err
	}
	defer windows.CloseServiceHandle(m)
	defer windows.CloseServiceHandle(s)
	o := &mgr.Service{Name: name, Handle: s}
	st, err := o.Query()
	if err != nil {
		return ServiceInfo{Exists: true}, err
	}
	info := ServiceInfo{Exists: true, Running: st.State == svc.Running}
	cfg, err := o.Config()
	if err != nil {
		return info, err
	}
	info.Auto = cfg.StartType == mgr.StartAutomatic
	return info, nil
}

func (winService) Start(ctx context.Context, name string, timeout time.Duration) error {
	m, s, err := openSvc(name, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(m)
	defer windows.CloseServiceHandle(s)
	o := &mgr.Service{Name: name, Handle: s}
	if err := o.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		st, err := o.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("el servicio no llegó a «En ejecución» en %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// SetAuto cambia SOLO el tipo de inicio; la cuenta y lo demás quedan igual (SERVICE_NO_CHANGE).
func (winService) SetAuto(name string) error {
	m, s, err := openSvc(name, windows.SERVICE_CHANGE_CONFIG)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(m)
	defer windows.CloseServiceHandle(s)
	return windows.ChangeServiceConfig(s, windows.SERVICE_NO_CHANGE, windows.SERVICE_AUTO_START, windows.SERVICE_NO_CHANGE,
		nil, nil, nil, nil, nil, nil, nil)
}