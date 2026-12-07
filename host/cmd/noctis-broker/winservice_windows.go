package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"noctis/internal/service"
)

// The broker as a Windows service: the SCM starts it with the command line the
// installer placed, and it runs the same serve path as under launchd and
// systemd, with the SCM's controls in place of signals and the Running status
// in place of sd_notify's READY=1.

func init() {
	asService = func() bool {
		ok, err := svc.IsWindowsService()
		return err == nil && ok
	}
	runAsService = func(args []string) error {
		log := openServiceLog()
		defer log.Close()
		return svc.Run(service.ServiceName, &brokerService{
			serve: func(ctx context.Context) error { return runIn(ctx, args, log, log) },
			out:   log,
		})
	}
	windowsElevated = func() bool { return windows.GetCurrentProcessToken().IsElevated() }
	brokerPIDs = listBrokerPIDs
	verifyRoutesOn = routesOn
	serviceRecord = func() (svcRecord, error) { return queryServiceRecord(service.ServiceName) }
	openProcess = openServiceProcess
	holdRestarts = func() (func() error, error) { return holdServiceRestarts(service.ServiceName) }
}

// queryServiceRecord is the named service's state and process id from
// QueryServiceStatusEx, and the binary its configured command line starts.
func queryServiceRecord(name string) (svcRecord, error) {
	m, err := mgr.Connect()
	if err != nil {
		return svcRecord{}, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return svcRecord{}, err
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return svcRecord{}, err
	}
	rec := svcRecord{State: uint32(st.State), PID: st.ProcessId}
	cfg, err := s.Config()
	if err != nil {
		return svcRecord{}, fmt.Errorf("reading the service's configuration: %w", err)
	}
	argv, err := windows.DecomposeCommandLine(cfg.BinaryPathName)
	if err != nil {
		return svcRecord{}, fmt.Errorf("reading the service's command line: %w", err)
	}
	if len(argv) > 0 {
		rec.Program = argv[0]
	}
	return rec, nil
}

// openServiceProcess opens a process to read its image and end it.
// SeDebugPrivilege, which an elevated administrator holds disabled, is
// switched on first, as taskkill does, so a LocalSystem process opens.
func openServiceProcess(pid int) (svcProcess, error) {
	_ = enableDebugPrivilege()
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	return winProcess{h}, nil
}

type winProcess struct{ h windows.Handle }

func (p winProcess) Close() error { return windows.CloseHandle(p.h) }

func (p winProcess) Image() (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(p.h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// End terminates the process through the handle and waits for it to exit.
func (p winProcess) End(wait time.Duration) error {
	if err := windows.TerminateProcess(p.h, 1); err != nil {
		return fmt.Errorf("terminating it: %w", err)
	}
	switch ev, err := windows.WaitForSingleObject(p.h, uint32(wait/time.Millisecond)); {
	case err != nil:
		return fmt.Errorf("waiting for it to exit: %w", err)
	case ev != windows.WAIT_OBJECT_0:
		return fmt.Errorf("it did not exit within %s", wait)
	}
	return nil
}

// holdServiceRestarts saves the named service's failure actions
// (QueryServiceConfig2, SERVICE_CONFIG_FAILURE_ACTIONS) and deletes them
// (ChangeServiceConfig2 with no actions), so the SCM starts no replacement
// for a broker that ends; the function it returns puts the saved ones back.
// The reboot message and the failure command are left as they are.
func holdServiceRestarts(name string) (func() error, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	s, err := m.OpenService(name)
	if err != nil {
		m.Disconnect()
		return nil, err
	}
	release := func() { s.Close(); m.Disconnect() }
	actions, err := s.RecoveryActions()
	if err != nil {
		release()
		return nil, fmt.Errorf("reading its failure actions: %w", err)
	}
	period, err := s.ResetPeriod()
	if err != nil {
		release()
		return nil, fmt.Errorf("reading its failure count's reset period: %w", err)
	}
	if err := s.ResetRecoveryActions(); err != nil {
		release()
		return nil, fmt.Errorf("deleting its failure actions: %w", err)
	}
	return func() error {
		defer release()
		if len(actions) == 0 {
			return s.ResetRecoveryActions()
		}
		return s.SetRecoveryActions(actions, period)
	}, nil
}

// enableDebugPrivilege switches SeDebugPrivilege on in this process's token.
func enableDebugPrivilege() error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return err
	}
	defer tok.Close()
	var luid windows.LUID
	name, err := windows.UTF16PtrFromString("SeDebugPrivilege")
	if err != nil {
		return err
	}
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	return windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
}

// startTimeout is how long the service reports StartPending before it reports
// Running anyway: the systemd unit's TimeoutStartSec. Nothing on Windows waits
// for the broker to be ready before the network comes up, and a service the
// SCM holds in START_PENDING cannot be sent a stop at all, so a mode 3
// recovery still retrying past it (the readiness is withheld meanwhile) must
// not leave the service unstoppable. The retry goes on, and is logged.
var startTimeout = 60 * time.Second

// serviceExitFailure is the service-specific exit code of a broker that ended
// in an error. A non-zero code is what makes the SCM count the stop as a
// failure and apply the recovery actions the installer set.
const serviceExitFailure = 1

// brokerService is the svc.Handler. serve is the broker's own run under a
// context the SCM's stop cancels; a seam, so the handler's exchange with the
// SCM is testable without one.
type brokerService struct {
	serve func(context.Context) error
	out   io.Writer
}

// statusReporter sends the service's status, and never Running once a stop
// has begun: the readiness can arrive from the serve goroutine late.
type statusReporter struct {
	mu       sync.Mutex
	ch       chan<- svc.Status
	running  bool
	stopping bool
}

const accepted = svc.AcceptStop | svc.AcceptShutdown

func (r *statusReporter) run() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || r.stopping {
		return
	}
	r.running = true
	r.ch <- svc.Status{State: svc.Running, Accepts: accepted}
}

func (r *statusReporter) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return
	}
	r.stopping = true
	r.ch <- svc.Status{State: svc.StopPending, WaitHint: 30000}
}

func (b *brokerService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	rep := &statusReporter{ch: status}
	status <- svc.Status{State: svc.StartPending, WaitHint: uint32(startTimeout / time.Millisecond)}
	// The serve path's readiness, the moment READY=1 is sent under systemd:
	// startup recovery is done and the pipe listens.
	notifyReady = func() error { rep.run(); return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.serve(ctx) }()
	late := time.NewTimer(startTimeout)
	defer late.Stop()
	for {
		select {
		case err := <-done:
			rep.stop()
			if err != nil {
				fmt.Fprintf(b.out, "noctis-broker: %v\n", err)
				return true, serviceExitFailure
			}
			return false, 0
		case <-late.C:
			rep.mu.Lock()
			pending := !rep.running
			rep.mu.Unlock()
			if pending {
				fmt.Fprintf(b.out, "not ready after %s; reporting the service running while mode 3 recovery goes on\n", startTimeout)
				rep.run()
			}
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				rep.stop()
				cancel()
			}
		}
	}
}

// openServiceLog is the service's log: a service has no console, and Windows
// gives it no journal. It sits beside the version directories, where the
// uninstall removes it with them, not in the state directory, whose contents
// decide whether an uninstall keeps it. It starts afresh past 1 MB, so it
// never grows without bound; nothing is lost that a running broker needs.
func openServiceLog() *os.File {
	exe, err := os.Executable()
	if err != nil {
		return nilLog()
	}
	path := filepath.Join(filepath.Dir(filepath.Dir(exe)), "broker.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nilLog()
	}
	fmt.Fprintf(f, "--- %s noctis-broker %s %s starting\n", time.Now().UTC().Format(time.RFC3339), version, selfBuild())
	return f
}

func nilLog() *os.File {
	f, _ := os.Open(os.DevNull)
	return f
}

// listBrokerPIDs lists the processes whose image is noctis-broker.exe.
func listBrokerPIDs() ([]int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var pids []int
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "noctis-broker.exe") {
			pids = append(pids, int(e.ProcessID))
		}
	}
	return pids, nil
}

// routesOn counts the routes, of both families, on the interface with this index.
func routesOn(index int) (int, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_UNSPEC, &table); err != nil {
		return 0, err
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	n := 0
	for _, r := range table.Rows() {
		if int(r.InterfaceIndex) == index {
			n++
		}
	}
	return n, nil
}
