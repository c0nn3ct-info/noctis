package service

import (
	"errors"
	"fmt"
	"time"
)

// WindowsPlatform is the Service Control Manager. Like the other platforms it
// has no build tag: it drives the SCM through the scmConn interface, which
// scm_windows.go implements over golang.org/x/sys/windows/svc/mgr and a test
// fakes, so its logic runs on every machine.
//
// There is no gateway identity on Windows: the filter lets the capture core
// out by the path of its binary, not by a user or a group, so the account
// calls do nothing and nothing is ever created to be deleted.
type WindowsPlatform struct {
	// connect opens the SCM; nil is the real one (connectSCM).
	connect func() (scmConn, error)
}

// ServiceName is the name the SCM knows the service by.
const ServiceName = "noctis-broker"

const (
	serviceDisplayName = "Noctis privileged component"
	serviceDescription = "Makes the network changes the Noctis proxy client needs and puts them back: " +
		"the system proxy, and in whole-machine mode the fail-closed filter and the capture adapter. " +
		"Only the users who installed it may drive it."
)

// Win32 values (winsvc.h) the platform sets and reads. scm_windows.go hands
// them to the SCM unchanged; a Windows-only test holds them to x/sys's names.
const (
	startAutomatic  = 2 // SERVICE_AUTO_START
	errorNormal     = 1 // SERVICE_ERROR_NORMAL
	sidUnrestricted = 1 // SERVICE_SID_TYPE_UNRESTRICTED

	stateStopped      = 1 // SERVICE_STOPPED
	stateStartPending = 2 // SERVICE_START_PENDING
	stateStopPending  = 3 // SERVICE_STOP_PENDING
	stateRunning      = 4 // SERVICE_RUNNING
)

// localSystem is the account the service runs as. The broker must be the
// machine's own: it owns the pipe clients trust only when SYSTEM owns it, and
// it loads the WFP filter and the capture adapter.
const localSystem = "LocalSystem"

// The SCM's answers the platform tells apart; scm_windows.go maps the Win32
// errors to them.
var (
	errServiceMissing = errors.New("the service is not installed")
	errNotActive      = errors.New("the service is not running")
	errAlreadyRunning = errors.New("the service is already running")
	// errNotReady is a stop the service cannot take yet: one still starting
	// accepts no controls until it reports running.
	errNotReady = errors.New("the service cannot take a stop yet")
)

// winServiceConfig is the part of a service's configuration the platform
// owns. CommandLine is the whole binary path with its arguments, the form the
// SCM keeps them in.
type winServiceConfig struct {
	CommandLine      string
	DisplayName      string
	Description      string
	StartType        uint32
	ErrorControl     uint32
	Account          string
	Dependencies     []string
	SidType          uint32
	DelayedAutoStart bool
}

// winRecovery is what the SCM does when the service fails: restart after each
// delay in turn (the last one repeats), forget the count after ResetPeriod,
// and count a stop with a failure exit code as a failure too.
type winRecovery struct {
	Restarts           []time.Duration
	ResetPeriod        time.Duration
	OnNonCrashFailures bool
}

// scmConn is a connection to the SCM.
type scmConn interface {
	// Open finds a service; errServiceMissing when there is none.
	Open(name string) (scmService, error)
	Create(name string, c winServiceConfig) (scmService, error)
	Close() error
}

// scmService is one service, open.
type scmService interface {
	Config() (winServiceConfig, error)
	Update(c winServiceConfig) error
	SetRecovery(r winRecovery) error
	// Start asks for a start; errAlreadyRunning when it runs.
	Start() error
	// Stop sends the stop control; errNotActive when it is not running,
	// errNotReady when it is not yet accepting the control.
	Stop() error
	// Status is the service's state and, while it runs, its process id.
	Status() (state uint32, pid uint32, err error)
	Delete() error
	Close() error
}

// wantedConfig is the service as the installer defines it: started at boot
// without delay (a delayed start would leave the boot unguarded longer; the
// persistent filter covers the gap anyway), after the Base Filtering Engine it
// loads the filter into, as LocalSystem, with an unrestricted service SID
// (NT SERVICE\noctis-broker) in its token, which an access list can name.
func wantedConfig(commandLine string) winServiceConfig {
	return winServiceConfig{
		CommandLine:  commandLine,
		DisplayName:  serviceDisplayName,
		Description:  serviceDescription,
		StartType:    startAutomatic,
		ErrorControl: errorNormal,
		Account:      localSystem,
		Dependencies: []string{"BFE"},
		SidType:      sidUnrestricted,
	}
}

// wantedRecovery restarts a failed broker after 2 s, three times, and starts
// counting afresh after a day: the systemd unit's Restart=on-failure with
// RestartSec=2. Non-crash failures count, so a broker that stops itself with
// an error is restarted as one that crashed is.
var wantedRecovery = winRecovery{
	Restarts:           []time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second},
	ResetPeriod:        24 * time.Hour,
	OnNonCrashFailures: true,
}

func (p WindowsPlatform) open() (scmConn, error) {
	if p.connect != nil {
		return p.connect()
	}
	return connectSCM()
}

// with opens the service and runs fn on it.
func (p WindowsPlatform) with(fn func(scmService) error) error {
	m, err := p.open()
	if err != nil {
		return err
	}
	defer m.Close()
	s, err := m.Open(ServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	return fn(s)
}

func (WindowsPlatform) EnsureAccount(System) (Account, error) { return Account{}, nil }

// AccountInUse is true so the uninstall never deletes an account; there is none.
func (WindowsPlatform) AccountInUse(System) bool { return true }

func (WindowsPlatform) DeleteAccount(System) error { return nil }

// PlaceDefinition creates the service with the command line text, or brings an
// existing one to it and to the rest of the wanted configuration, then sets the
// recovery actions. The command line is parsed first, so one ReadArgs could not
// read back is never stored.
func (p WindowsPlatform) PlaceDefinition(_ System, _ Layout, text string) error {
	if _, err := splitWindowsCommandLine(text); err != nil {
		return err
	}
	m, err := p.open()
	if err != nil {
		return err
	}
	defer m.Close()
	cfg := wantedConfig(text)
	s, err := m.Open(ServiceName)
	switch {
	case errors.Is(err, errServiceMissing):
		if s, err = m.Create(ServiceName, cfg); err != nil {
			return fmt.Errorf("creating the service: %w", err)
		}
	case err != nil:
		return err
	default:
		if err := s.Update(cfg); err != nil {
			s.Close()
			return fmt.Errorf("updating the service: %w", err)
		}
	}
	defer s.Close()
	if err := s.SetRecovery(wantedRecovery); err != nil {
		return fmt.Errorf("setting the service's recovery actions: %w", err)
	}
	return nil
}

// Loaded reports a service that is running or on its way up or down. The SCM
// keeps a stopped service defined, unlike launchd after a bootout, so "loaded"
// here means what Install and Uninstall ask it for: whether there is a running
// service to stop first, or none to start.
func (p WindowsPlatform) Loaded(sys System) bool {
	running, _ := p.Running(sys)
	return running
}

// Running distinguishes a stopped or absent service from an unknown SCM state.
func (p WindowsPlatform) Running(System) (bool, error) {
	running := false
	err := p.with(func(s scmService) error {
		state, _, err := s.Status()
		running = err == nil && state != stateStopped
		return err
	})
	if errors.Is(err, errServiceMissing) {
		return false, nil
	}
	return running, err
}

// Stop sends the stop control and waits until the SCM reports the service
// stopped. One that is not running is already where Stop leaves it.
func (p WindowsPlatform) Stop(System) error {
	return p.with(func(s scmService) error {
		deadline := time.Now().Add(waitExit)
		// A service just started (a Start or Restart returns at
		// START_PENDING) refuses the stop control until it reports running;
		// measured on Windows 11 arm64, a stop right after a restart failed.
		// The control is sent again until it is taken, within the same wait.
		for {
			err := s.Stop()
			if err == nil || errors.Is(err, errNotActive) {
				break
			}
			if !errors.Is(err, errNotReady) || time.Now().After(deadline) {
				return fmt.Errorf("stopping the service: %w", err)
			}
			time.Sleep(pollEvery)
		}
		for ; ; time.Sleep(pollEvery) {
			state, _, err := s.Status()
			if err == nil && state == stateStopped {
				return nil
			}
			if time.Now().After(deadline) {
				return errStopTimeout{}
			}
		}
	})
}

// Start asks the SCM to start the service. The definition is the SCM's own, so
// lay names nothing here.
func (p WindowsPlatform) Start(System, Layout) error {
	return p.with(func(s scmService) error {
		if err := s.Start(); err != nil && !errors.Is(err, errAlreadyRunning) {
			return fmt.Errorf("starting the service: %w", err)
		}
		return nil
	})
}

// Restart stops the service and starts it again; the SCM has no single call.
func (p WindowsPlatform) Restart(sys System) error {
	if err := p.Stop(sys); err != nil {
		return err
	}
	return p.Start(sys, Layout{})
}

// ReadArgs parses the service's command line back into the broker's flags.
func (p WindowsPlatform) ReadArgs(System, Layout) (BrokerArgs, error) {
	var a BrokerArgs
	err := p.with(func(s scmService) error {
		cfg, err := s.Config()
		if err != nil {
			return err
		}
		argv, err := splitWindowsCommandLine(cfg.CommandLine)
		if err != nil {
			return err
		}
		a, err = parseBrokerArgv(argv)
		return err
	})
	return a, err
}

// Defined reports whether the SCM has the service, running or not.
func (p WindowsPlatform) Defined(System) bool {
	return p.with(func(scmService) error { return nil }) == nil
}

// Definition is the service's command line, what PlaceDefinition stored.
func (p WindowsPlatform) Definition(System) (string, error) {
	var text string
	err := p.with(func(s scmService) error {
		cfg, err := s.Config()
		text = cfg.CommandLine
		return err
	})
	return text, err
}

// RemoveDefinition deletes the service. The SCM removes it once the last
// handle to it closes, which is this one: the service was stopped before.
func (p WindowsPlatform) RemoveDefinition(System) (string, error) {
	err := p.with(func(s scmService) error { return s.Delete() })
	if errors.Is(err, errServiceMissing) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("deleting the service: %w", err)
	}
	return "service " + ServiceName, nil
}

// PID is the running service's process id, 0 when it does not run.
func (p WindowsPlatform) PID(System) (int, error) {
	pid := 0
	err := p.with(func(s scmService) error {
		state, id, err := s.Status()
		if err == nil && state != stateStopped {
			pid = int(id)
		}
		return err
	})
	if errors.Is(err, errServiceMissing) {
		return 0, nil
	}
	return pid, err
}
