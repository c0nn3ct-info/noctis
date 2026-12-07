package service

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// The real SCM behind scmConn: golang.org/x/sys/windows/svc/mgr, with the
// Win32 errors the platform tells apart mapped to its own.

// connectSCM opens the SCM with full access, which needs an elevated
// administrator.
func connectSCM() (scmConn, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	return realSCM{m}, nil
}

type realSCM struct{ m *mgr.Mgr }

func (r realSCM) Close() error { return r.m.Disconnect() }

func (r realSCM) Open(name string) (scmService, error) {
	s, err := r.m.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, errServiceMissing
	}
	if err != nil {
		return nil, err
	}
	return realService{s}, nil
}

// Create splits the command line back into the program and its arguments,
// which CreateService quotes again with the same rules: the stored line is the
// one given.
func (r realSCM) Create(name string, c winServiceConfig) (scmService, error) {
	argv, err := splitWindowsCommandLine(c.CommandLine)
	if err != nil {
		return nil, err
	}
	s, err := r.m.CreateService(name, argv[0], toMgr(mgr.Config{}, c), argv[1:]...)
	if err != nil {
		return nil, err
	}
	return realService{s}, nil
}

// toMgr lays the platform's part of a configuration over base, which keeps
// whatever the platform does not own (the service type, a load-order group).
// LocalSystem is named "" to CreateService and "LocalSystem" to
// ChangeServiceConfig, where "" means no change; both are given the name, which
// both accept.
func toMgr(base mgr.Config, c winServiceConfig) mgr.Config {
	base.BinaryPathName = c.CommandLine
	base.DisplayName = c.DisplayName
	base.Description = c.Description
	base.StartType = c.StartType
	base.ErrorControl = c.ErrorControl
	base.ServiceStartName = c.Account
	base.Dependencies = c.Dependencies
	base.SidType = c.SidType
	base.DelayedAutoStart = c.DelayedAutoStart
	if base.ServiceType == 0 {
		base.ServiceType = windows.SERVICE_WIN32_OWN_PROCESS
	}
	return base
}

type realService struct{ s *mgr.Service }

func (r realService) Close() error  { return r.s.Close() }
func (r realService) Delete() error { return r.s.Delete() }

func (r realService) Config() (winServiceConfig, error) {
	c, err := r.s.Config()
	if err != nil {
		return winServiceConfig{}, err
	}
	return winServiceConfig{
		CommandLine: c.BinaryPathName, DisplayName: c.DisplayName, Description: c.Description,
		StartType: c.StartType, ErrorControl: c.ErrorControl, Account: c.ServiceStartName,
		Dependencies: c.Dependencies, SidType: c.SidType, DelayedAutoStart: c.DelayedAutoStart,
	}, nil
}

func (r realService) Update(c winServiceConfig) error {
	cur, err := r.s.Config()
	if err != nil {
		return err
	}
	return r.s.UpdateConfig(toMgr(cur, c))
}

func (r realService) SetRecovery(rec winRecovery) error {
	actions := make([]mgr.RecoveryAction, len(rec.Restarts))
	for i, d := range rec.Restarts {
		actions[i] = mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: d}
	}
	if err := r.s.SetRecoveryActions(actions, uint32(rec.ResetPeriod/time.Second)); err != nil {
		return err
	}
	return r.s.SetRecoveryActionsOnNonCrashFailures(rec.OnNonCrashFailures)
}

func (r realService) Start() error {
	err := r.s.Start()
	if errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return errAlreadyRunning
	}
	return err
}

func (r realService) Stop() error {
	_, err := r.s.Control(svc.Stop)
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE):
		return errNotActive
	case errors.Is(err, windows.ERROR_INVALID_SERVICE_CONTROL), errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL):
		// What the SCM answers a service in START_PENDING (or STOP_PENDING).
		return fmt.Errorf("%w: %v", errNotReady, err)
	}
	return err
}

func (r realService) Status() (uint32, uint32, error) {
	st, err := r.s.Query()
	if err != nil {
		return 0, 0, err
	}
	return uint32(st.State), st.ProcessId, nil
}

// queryService opens the SCM and the service with the query rights alone, so
// an unelevated user can read them, and reads the start type and the state
// through mgr.Service, whose Config and Query need no more than those.
func queryService(name string) (ServiceQuery, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ServiceQuery{}, err
	}
	defer windows.CloseServiceHandle(m)
	namep, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return ServiceQuery{}, err
	}
	h, err := windows.OpenService(m, namep, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return ServiceQuery{}, nil
	}
	if err != nil {
		return ServiceQuery{}, err
	}
	defer windows.CloseServiceHandle(h)
	s := &mgr.Service{Name: name, Handle: h}
	cfg, err := s.Config()
	if err != nil {
		return ServiceQuery{}, err
	}
	st, err := s.Query()
	if err != nil {
		return ServiceQuery{}, err
	}
	return ServiceQuery{Defined: true, StartType: cfg.StartType, State: uint32(st.State)}, nil
}
