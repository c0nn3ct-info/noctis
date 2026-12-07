package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"noctis/internal/broker"
	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
	"noctis/internal/service"
)

// The machine as installing sees it; seams so the tests drive none of it.
var (
	serviceSystem service.System = service.ExecSystem{}
	// serviceGOOS picks the OS's layout, service manager and definition; a seam
	// so a test renders the other one.
	serviceGOOS   = runtime.GOOS
	serviceLayout = func() (service.Layout, error) { return service.LayoutFor(serviceGOOS, "") }
	// servicePlatform is the OS's service manager and user database.
	servicePlatform = func() (service.Platform, error) { return service.PlatformFor(serviceGOOS) }
	geteuid         = os.Geteuid
	// windowsElevated reports an elevated administrator token; false off Windows.
	windowsElevated = func() bool { return false }
	selfPath        = os.Executable
	// brokerStatus asks the service on endpoint for its status, as root.
	brokerStatus = func(endpoint string) (privileged.StatusInfo, error) {
		c, err := privileged.Dial(endpoint)
		if err != nil {
			return privileged.StatusInfo{}, err
		}
		defer c.Close()
		return c.Status()
	}
	brokerDrain = func(endpoint string) (func(), error) {
		c, err := privileged.Dial(endpoint)
		if err != nil {
			return nil, err
		}
		closeConn := func() { _ = c.Close() }
		if err := c.Drain(); err != nil {
			closeConn()
			return nil, err
		}
		return closeConn, nil
	}
	// scutilShow prints one dynamic-store key, as `show` in scutil does.
	scutilShow = func(key string) (string, error) {
		cmd := exec.Command("/usr/sbin/scutil")
		cmd.Stdin = strings.NewReader("show " + key + "\n")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// verifyIPRules prints the policy rules of one family ("-4" or "-6") as JSON.
	verifyIPRules = func(fam string) ([]byte, error) {
		cmd := exec.Command("ip", "-j", fam, "rule", "show")
		if runtime.GOOS == "linux" {
			// The error text is matched in English below.
			cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=C")
		}
		out, err := cmd.Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
			}
		}
		return out, err
	}
	// verifyIface looks the capture link up by name.
	verifyIface = net.InterfaceByName
	// verifyCaptureDevice names the capture's adapter device when one is
	// left, present or not (Windows' Wintun device; "" elsewhere).
	verifyCaptureDevice = tun.CaptureDeviceLeft
	// verifyRoutesOn counts the routes on an interface, by index (Windows).
	verifyRoutesOn = func(int) (int, error) { return 0, errors.New("no route table reader on this system") }
	// brokerPIDs lists running noctis-broker.exe processes (Windows).
	brokerPIDs = func() ([]int, error) { return nil, nil }
	// flushDNSCache empties the resolver cache when the capture core's own
	// flusher is not there (Windows' unblock).
	flushDNSCache = func() error {
		_, err := serviceSystem.Run("ipconfig", "/flushdns")
		return err
	}
)

// elevated reports a process allowed to install: root on unix, an elevated
// administrator on Windows.
func elevated() bool {
	if serviceGOOS == "windows" {
		return windowsElevated()
	}
	return geteuid() == 0
}

// needsAdmin is the refusal for a process that is not elevated.
func needsAdmin(sub string) error {
	if serviceGOOS == "windows" {
		return fmt.Errorf("%s needs an administrator; run it from an elevated prompt", sub)
	}
	return fmt.Errorf("%s needs root; run it through sudo", sub)
}

// runService is `noctis-broker install` and `noctis-broker uninstall`: the part
// of installing that needs root, run by the CLI through sudo (on Windows, by an
// elevated process).
func runService(sub string, args []string, out, errw io.Writer) (err error) {
	fs := flag.NewFlagSet("noctis-broker "+sub, flag.ContinueOnError)
	fs.SetOutput(errw)
	ver := fs.String("version", "", "the release being installed")
	owner := fs.String("owner", "", "who may drive the service: a uid (default: the sudo caller), a SID on Windows")
	core := fs.String("core", "", "the sing-box to install as the capture core")
	coreVersion := fs.String("core-version", "", "that sing-box's version")
	logPath := fs.String("log", "", "also write everything said, the failure included, to this file the CLI made "+
		"(its UAC run reads it back); refused unless it is --owner's plain file starting with --log-token")
	logToken := fs.String("log-token", "", "the token the CLI wrote as the --log file's first line, 64 hex digits")
	var force bool
	if serviceGOOS == "windows" {
		fs.BoolVar(&force, "force", false, sub+" even when the running service cannot be shown to be idle (it does not answer): "+
			"a session or capture it still holds is torn down")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Every argument is checked before the log is opened (review B6): no text
	// a caller chose reaches the file through a refusal.
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *owner != "" {
		c, err := parseOwner(serviceGOOS, *owner)
		if err != nil {
			return err
		}
		*owner = c
	}
	if sub == "install" {
		switch {
		case *owner != "":
		case serviceGOOS == "windows":
			// Nothing like SUDO_UID survives an elevation; the CLI names the user.
			return errors.New("no --owner was given; name the SID of the user who may drive the service")
		default:
			sudo := os.Getenv("SUDO_UID")
			n, err := strconv.Atoi(sudo)
			if sudo == "" || err != nil || n < 0 {
				return errors.New("no --owner was given and SUDO_UID does not name one")
			}
			*owner = strconv.Itoa(n)
		}
		if *ver == "" || *core == "" {
			return errors.New("install needs --version and --core")
		}
	}
	if *logPath != "" {
		if err := checkLogArgs(*logPath, *logToken, *owner); err != nil {
			return err
		}
		// A log that fails its checks is no reason to leave the operation
		// undone: it runs without one, and the CLI says the output is
		// unavailable. Said on stderr, which a terminal run shows.
		if f, lerr := openLog(*logPath, *logToken, *owner); lerr != nil {
			fmt.Fprintf(errw, "noctis-broker: not writing the log: %v\n", lerr)
		} else {
			defer f.Close()
			out, errw = io.MultiWriter(out, f), io.MultiWriter(errw, f)
			// main says the failure on stderr, which nobody sees through UAC;
			// the log gets it in the same words.
			defer func() {
				if err != nil {
					fmt.Fprintf(f, "noctis-broker: %v\n", err)
				}
			}()
		}
	}
	if !elevated() {
		return needsAdmin(sub)
	}
	lay, err := serviceLayout()
	if err != nil {
		return err
	}
	plat, err := servicePlatform()
	if err != nil {
		return err
	}
	live := service.Live{
		Busy:      func() (string, error) { return busy(lay.Endpoint) },
		Unmanaged: unmanaged(lay),
		Ready:     ready(lay.Endpoint),
	}
	if serviceGOOS == "windows" {
		// Reviews H9 and H1: the idle check and the hold on new leases are one
		// broker operation (service.drain), whose hold lasts while this
		// connection is open, so no session can start between the check and
		// the SCM stop, for an uninstall and for an upgrade alike; one that
		// gives up releases it by closing the connection.
		h := &windowsHold{sub: sub, force: force, plat: plat, lay: lay}
		defer h.release()
		if sub == "uninstall" {
			live.Busy = h.hold
		} else {
			live.Hold, live.Recheck = h.hold, h.recheck
		}
	}
	if sub == "uninstall" {
		// The running image is named so a Windows uninstall, which the CLI
		// runs from the install directory itself, can move it out of the way.
		self, _ := selfPath()
		res, err := service.Uninstall(serviceSystem, lay, service.UninstallInput{
			Live:     live,
			Platform: plat,
			Recover:  func(a service.BrokerArgs) error { return recoverForUninstall(a, out) },
			Verify:   verifyRestored,
			Self:     self,
		})
		if err != nil {
			return err
		}
		for _, p := range res.Removed {
			fmt.Fprintf(out, "removed %s\n", p)
		}
		switch {
		case res.PendingDelete != "" && res.PendingErr != nil:
			fmt.Fprintf(out, "warning: %s is this running uninstaller, and its removal at the next restart could not be scheduled (%v); delete it once this program has exited\n", res.PendingDelete, res.PendingErr)
		case res.PendingDelete != "":
			fmt.Fprintf(out, "one file remains until the next restart: %s, this running uninstaller, which Windows deletes then\n", res.PendingDelete)
		}
		if res.KeptState {
			fmt.Fprintf(out, "kept %s: it holds journals that are not finished\n", lay.State)
		}
		// Windows has no gateway group: the filter knows the capture core by its
		// path, so there is nothing kept to mention.
		if res.GroupKept && serviceGOOS != "windows" {
			fmt.Fprintf(out, "kept the %s group: this install did not create it, or it has members\n", service.GroupName)
		}
		return nil
	}

	self, err := selfPath()
	if err != nil {
		return err
	}
	// Read before the install starts the broker, whose keeper switches tracking on.
	wasTracking := serviceGOOS != "linux" || trackingOn()
	res, err := service.Install(serviceSystem, lay, service.InstallInput{
		Version: *ver, BrokerSrc: self, CoreSrc: *core, CoreVersion: *coreVersion, Owner: *owner,
		Render:   renderService,
		Live:     live,
		Platform: plat,
	})
	if err != nil {
		return err
	}
	r := res.Receipt
	for _, m := range res.MovedAside {
		fmt.Fprintf(out, "moved %s aside to %s: it was there before the install and not the administrators' alone\n", m.From, m.To)
	}
	switch {
	case res.Unchanged:
		fmt.Fprintf(out, "already installed: %s\n", r.Dir)
	case serviceGOOS == "windows":
		fmt.Fprintf(out, "installed %s (owners %v)\n", r.Dir, []string(r.Owners))
	default:
		fmt.Fprintf(out, "installed %s (gateway gid %d, owners %v)\n", r.Dir, r.GID, []string(r.Owners))
	}
	if res.UnblockErr != nil {
		fmt.Fprintf(out, "warning: the emergency unblock's copy was not refreshed (%v); the previous one stays\n", res.UnblockErr)
	}
	printNetworkd(out, res.Networkd)
	if !res.Unchanged && !wasTracking {
		fmt.Fprint(out, "note: connections opened before this install (an SSH session, for one) may be cut when mode 3 first starts; reconnect them before noctis up --system 3\n")
	}
	return nil
}

// trackingOn reports whether the kernel already tracks connections: the
// nf_conntrack count exists and is above zero. Read before the install starts
// the broker, whose keeper switches tracking on.
var trackingOn = func() bool {
	b, err := os.ReadFile("/proc/sys/net/netfilter/nf_conntrack_count")
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && n > 0
}

// printNetworkd says what the install did about systemd-networkd, if anything.
func printNetworkd(out io.Writer, n service.Networkd) {
	switch {
	case n.Err != nil:
		fmt.Fprintf(out, "warning: systemd-networkd may remove mode 3's routing rules when it restarts: %v\n", n.Err)
	case n.State == "restarted":
		fmt.Fprintf(out, "systemd-networkd keeps mode 3's routing rules now (%s); it was restarted to read that\n", n.Path)
	case n.State == "written":
		fmt.Fprintf(out, "systemd-networkd keeps mode 3's routing rules from its next start (%s)\n", n.Path)
	}
}

// renderService is the definition the installer places: the systemd unit on
// linux, the LaunchDaemon plist on macOS, the service's command line on Windows.
func renderService(a service.BrokerArgs) string {
	in := manifestInput{Program: a.Program, Endpoint: a.Endpoint, State: a.State, Owners: a.Owners,
		TUN: tunFlags{GID: a.GID, UID: a.CaptureUID, Core: a.Core, Digest: a.Digest}}
	switch serviceGOOS {
	case "linux":
		return systemdUnit(in)
	case "windows":
		return windowsService(in)
	}
	return launchdPlist(in)
}

// windowsHold is the check an uninstall or an upgrade makes of a running
// Windows service before stopping it.
type windowsHold struct {
	sub   string
	force bool
	plat  service.Platform
	lay   service.Layout
	// undrain releases the drain's hold; nil when none is held.
	undrain func()
	// mark is the journal directory as an older broker, which cannot be held,
	// left it at the check; "" when the service was held or not running.
	mark, state string
}

// hold names what keeps the service busy, "" once it is idle and held. A
// stopped service holds nothing. A running one is drained; a running one that
// cannot answer, or an SCM that cannot say whether it runs, is not taken for
// an idle one: its capture may be live, and what follows the stop would tear
// it down. A broker too old to know the drain is asked its status instead,
// and its journals are compared again after the stop (recheck).
func (h *windowsHold) hold() (string, error) {
	if h.force {
		return "", nil
	}
	running, err := service.Running(serviceSystem, h.plat)
	if err == nil && !running {
		return "", nil
	}
	if err == nil {
		h.undrain, err = brokerDrain(h.lay.Endpoint)
	}
	var perr *privileged.Error
	if errors.As(err, &perr) && perr.Code == privileged.CodeUnknownOp {
		return h.holdOld()
	}
	// The broker answered, and said it is doing something: that is a busy
	// service, not an unknown one, and --force is no advice.
	if errors.As(err, &perr) && perr.Code == privileged.CodeScopeBusy {
		return perr.Message, nil
	}
	if err != nil {
		return "", h.inconclusive(err)
	}
	return "", nil
}

// holdOld is the check of a service whose broker predates the drain: its
// status now, and the journal directory marked so the stop can be checked
// against it. A session it grants after this and before the SCM stops it
// leaves a capture journal behind (the stop keeps it, fail-closed); a proxy
// session is given back by the stopping broker and leaves nothing to see.
func (h *windowsHold) holdOld() (string, error) {
	info, err := brokerStatus(h.lay.Endpoint)
	if err != nil {
		return "", h.inconclusive(err)
	}
	if who := busyIn(info); who != "" {
		return who, nil
	}
	h.state = h.lay.State
	if a, err := h.plat.ReadArgs(serviceSystem, h.lay); err == nil && a.State != "" {
		h.state = a.State
	}
	h.mark = service.StateMark(h.state)
	return "", nil
}

// recheck fails when an older broker's journals changed between the check
// and the stop: it took on a session in between.
func (h *windowsHold) recheck() error {
	if h.state == "" {
		return nil
	}
	if now := service.StateMark(h.state); now != h.mark {
		return errors.New("the service took on a session between the check and its stop " +
			"(it is too old to be held idle); stop the session, then install again")
	}
	return nil
}

func (h *windowsHold) inconclusive(err error) error {
	return fmt.Errorf("the service could not be shown to be idle (%w); "+
		"if no session or capture is running, rerun with --force: noctis service %s --force", err, h.sub)
}

func (h *windowsHold) release() {
	if h.undrain != nil {
		h.undrain()
	}
}

// busy names what a live service is doing for somebody, or "". A service that
// does not answer is doing nothing for anybody: installing over it is the
// repair, and whatever it journalled is the next service's to recover.
func busy(endpoint string) (string, error) {
	info, err := brokerStatus(endpoint)
	if err != nil {
		return "", nil
	}
	return busyIn(info), nil
}

// busyIn names what a status says the service is doing, or "".
func busyIn(info privileged.StatusInfo) string {
	for _, s := range info.Scopes {
		return "a session holds " + s.Scope
	}
	if info.TUN != nil && info.TUN.Phase != "" && info.TUN.Phase != privileged.PhaseOff {
		return "the capture is " + string(info.TUN.Phase)
	}
	return ""
}

// unmanaged finds a broker on the socket that launchd is not running, such as
// one started by hand: launchd's own would collide with it.
func unmanaged(lay service.Layout) func() (int, error) {
	if serviceGOOS == "windows" {
		return unmanagedWindows(lay)
	}
	return func() (int, error) {
		if _, err := os.Lstat(lay.Endpoint); err != nil {
			return 0, nil
		}
		if plat, err := servicePlatform(); err == nil && plat.Loaded(serviceSystem) {
			return 0, nil
		}
		out, err := serviceSystem.Run("lsof", "-t", lay.Endpoint)
		if err != nil {
			return 0, nil // nobody holds it: a socket left by a dead broker
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]))
		return pid, nil
	}
}

// unmanagedWindows finds a broker the SCM does not run while the pipe is
// there. A pipe has no owner process to ask without connecting to it, so the
// broker processes are listed by image name instead, leaving out this one and
// the service's own.
func unmanagedWindows(lay service.Layout) func() (int, error) {
	return func() (int, error) {
		if _, err := statEndpoint(lay.Endpoint); err != nil {
			return 0, nil
		}
		pids, err := brokerPIDs()
		if err != nil {
			return 0, err
		}
		svcPID := 0
		if plat, err := servicePlatform(); err == nil {
			if p, ok := plat.(interface {
				PID(service.System) (int, error)
			}); ok {
				svcPID, _ = p.PID(serviceSystem)
			}
		}
		for _, pid := range pids {
			if pid != os.Getpid() && pid != svcPID {
				return pid, nil
			}
		}
		return 0, nil
	}
}

// ready waits until the endpoint is root's and the service answering on it is
// the build just installed, with its startup recovery finished.
func ready(endpoint string) func(string, time.Duration) error {
	return func(build string, timeout time.Duration) error {
		last := errors.New("no answer yet")
		for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			info, err := statEndpoint(endpoint)
			if err == nil {
				err = privileged.CheckEndpoint(info)
			}
			if err != nil {
				last = err
				continue
			}
			st, err := brokerStatus(endpoint)
			switch {
			case err != nil:
				last = err
			case st.BrokerBuild != build:
				last = fmt.Errorf("build %q answers, not %q", st.BrokerBuild, build)
			case st.TUN != nil && st.TUN.Pending:
				// The pipe answers before the startup recovery is done, which
				// is the readiness the other service managers wait for
				// (review F6 4).
				last = errors.New(privileged.RecoveryPendingMessage)
			default:
				return nil
			}
		}
		return fmt.Errorf("the service did not answer as build %s within %s: %v", build, timeout, last)
	}
}

// recoverForUninstall does what a starting service does with what the last one
// left, except that no session is waited for: the uninstall has already found
// none live. With no journal directory there is nothing journalled, and only a
// stray anchor can be left.
func recoverForUninstall(a service.BrokerArgs, out io.Writer) error {
	if err := recoverState(a, out); err != nil {
		return err
	}
	// The keeper is the broker's own and goes last: with it gone nothing keeps
	// conntrack on, which is fine once the broker is. A failure is not worth
	// failing the uninstall over; the table is inert.
	if tunGOOS == "linux" {
		if k := tunConntrack(); k != nil {
			if err := k.Remove(); err != nil {
				fmt.Fprintf(out, "removing the connection tracking table failed: %v\n", err)
			}
		}
	}
	return nil
}

func recoverState(a service.BrokerArgs, out io.Writer) error {
	if _, err := os.Stat(a.State); errors.Is(err, os.ErrNotExist) {
		return tunPF(a.Core).Flush(tun.Anchor)
	}
	m, err := newTUN(a.State, filepath.Dir(a.Endpoint), tunFlags{GID: a.GID, UID: a.CaptureUID, Core: a.Core, Digest: a.Digest}, out)
	if err != nil {
		return err
	}
	// Shutdown stops the guard goroutine and its nft monitor child, also when
	// Recover fails.
	defer func() { _ = m.Shutdown() }()
	if err := m.Recover(func(string) bool { return false }); err != nil {
		return err
	}
	rep, err := broker.NewSystemEffects(nil, a.State).Recover()
	if err != nil {
		return err
	}
	if rep.Unreadable > 0 {
		return fmt.Errorf("%d journal(s) could not be read", rep.Unreadable)
	}
	return nil
}

// verifyRestored fails unless mode 3's leftovers are gone, checked the way the
// OS keeps them.
func verifyRestored() error {
	switch serviceGOOS {
	case "linux":
		return verifyRestoredLinux()
	case "darwin":
		return verifyRestoredDarwin()
	case "windows":
		return verifyRestoredWindows()
	}
	return fmt.Errorf("no restore check for %s", serviceGOOS)
}

// verifyRestoredWindows fails unless no filter of Noctis' WFP sublayer is
// left, no route is left on the capture adapter, no Wintun device of the
// capture is left (a killed core's outlives it), and nothing answers on the
// broker's pipe. Every check runs, and each failure is named.
func verifyRestoredWindows() error {
	var errs []error
	if rules, err := tunPF("").Rules(tun.Anchor); err != nil {
		errs = append(errs, fmt.Errorf("reading the WFP filters: %w", err))
	} else if strings.TrimSpace(rules) != "" {
		errs = append(errs, errors.New("filters of the Noctis WFP provider are still in place"))
	}
	// An adapter that is gone takes its routes with it.
	if iface, err := verifyIface(tun.CaptureIface); err == nil {
		if n, err := verifyRoutesOn(iface.Index); err != nil {
			errs = append(errs, fmt.Errorf("reading the routes of %s: %w", tun.CaptureIface, err))
		} else if n > 0 {
			errs = append(errs, fmt.Errorf("%d route(s) on the capture adapter %s are still in place", n, tun.CaptureIface))
		}
	}
	if id, err := verifyCaptureDevice(); err != nil {
		errs = append(errs, fmt.Errorf("looking up the capture adapter's device: %w", err))
	} else if id != "" {
		errs = append(errs, fmt.Errorf("the capture adapter's device %s is still there", id))
	}
	endpoint := privileged.DefaultEndpoint("windows")
	if lay, err := serviceLayout(); err == nil {
		endpoint = lay.Endpoint
	}
	if _, err := statEndpoint(endpoint); err == nil {
		errs = append(errs, fmt.Errorf("the broker's pipe %s is still open", endpoint))
	} else if !errors.Is(err, privileged.ErrNoBroker) {
		errs = append(errs, fmt.Errorf("looking up the broker's pipe: %w", err))
	}
	return errors.Join(errs...)
}

// Ending a service the SCM cannot stop (reviews H2, F6 1 and 6). The seams:
// the SCM's record of the service (QueryServiceStatusEx's state and process
// id, and the binary its configuration starts); opening a process to read its
// image and end it; and taking the SCM's restart of a failed service away,
// which returns what puts it back. Windows binds them (winservice_windows.go);
// elsewhere there is nothing to end.
var (
	serviceRecord = func() (svcRecord, error) { return svcRecord{}, errNoSCM }
	openProcess   = func(int) (svcProcess, error) { return nil, errNoSCM }
	holdRestarts  = func() (func() error, error) { return nil, errNoSCM }
)

var errNoSCM = errors.New("no service manager on this system")

// svcRecord is what the SCM says of the service.
type svcRecord struct {
	State, PID uint32
	// Program is the binary the service's configured command line starts.
	Program string
}

// Service states as QueryServiceStatusEx reports them (winsvc.h).
const (
	svcStopped     = 1 // SERVICE_STOPPED
	svcStopPending = 3 // SERVICE_STOP_PENDING
	svcRunning     = 4 // SERVICE_RUNNING
)

// svcProcess is a process held open: its id cannot name another one while
// the handle is open.
type svcProcess interface {
	// Image is the full path of the process's executable.
	Image() (string, error)
	// End terminates the process and waits up to wait for it to exit.
	End(wait time.Duration) error
	Close() error
}

// endWait bounds how long unblock waits for an ended service process to exit,
// and then for the SCM to report the service stopped; stoppedPoll is how
// often it asks.
var (
	endWait     = 10 * time.Second
	stoppedPoll = 100 * time.Millisecond
)

// samePath compares two Windows paths as the file system does: without case,
// without the \\?\ prefix, with either slash.
func samePath(a, b string) bool {
	norm := func(p string) string {
		p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
		p = strings.TrimPrefix(p, `\\?\`)
		return strings.TrimRight(p, `\`)
	}
	return norm(a) != "" && strings.EqualFold(norm(a), norm(b))
}

// endService ends the service's process when the SCM could not stop it, and
// returns once the SCM reports the service stopped. The SCM's restart of a
// failed service must already be taken away, or the end would start a
// replacement that loads the journal again. Only positive evidence counts: a
// stopped state, or a process the SCM names, held open, whose image is the
// binary the service's configuration starts, and which the SCM still names
// once it is held. Anything less is an error, and the caller changes nothing.
func endService(out io.Writer) error {
	rec, err := serviceRecord()
	if err != nil {
		return fmt.Errorf("asking the SCM for the service's process: %w", err)
	}
	if rec.State == svcStopped {
		fmt.Fprintln(out, "the service has stopped after all")
		return nil
	}
	pid := int(rec.PID)
	switch {
	case pid == 0:
		// Outside the stopped state a zero shows neither that the broker has
		// exited nor which process it is.
		return fmt.Errorf("the SCM reports the service in state %d with no process id", rec.State)
	case pid == os.Getpid():
		return fmt.Errorf("the SCM names process %d, this process", pid)
	case strings.TrimSpace(rec.Program) == "":
		return errors.New("the service's configuration names no binary to check its process against")
	}
	p, err := openProcess(pid)
	if err != nil {
		return fmt.Errorf("opening the service's process %d: %w", pid, err)
	}
	defer p.Close()
	image, err := p.Image()
	if err != nil {
		return fmt.Errorf("reading the image of process %d: %w", pid, err)
	}
	if !samePath(image, rec.Program) {
		return fmt.Errorf("process %d is %s, not the service's %s", pid, image, rec.Program)
	}
	// The open handle keeps the id from naming any other process: the SCM
	// naming it still is the SCM naming the process held.
	again, err := serviceRecord()
	switch {
	case err != nil:
		return fmt.Errorf("asking the SCM for the service's process again: %w", err)
	case again.State == svcStopped:
		fmt.Fprintln(out, "the service has stopped after all")
		return nil
	case int(again.PID) != pid:
		return fmt.Errorf("the SCM named process %d, then %d", pid, again.PID)
	}
	if err := p.End(endWait); err != nil {
		return fmt.Errorf("ending the service's process %d: %w", pid, err)
	}
	for deadline := time.Now().Add(endWait); ; time.Sleep(stoppedPoll) {
		rec, err := serviceRecord()
		if err == nil && rec.State == svcStopped {
			break
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = fmt.Errorf("state %d", rec.State)
			}
			return fmt.Errorf("ended the service's process %d, but the SCM does not report the service stopped (%v)", pid, err)
		}
	}
	fmt.Fprintf(out, "ended the service's process %d (%s); the SCM reports the service stopped\n", pid, image)
	return nil
}

// stoppedNote is what unblock says of a service it stopped.
const stoppedNote = "the service is stopped: it starts again at the next boot, or with `noctis service install`"

// runUnblock is `noctis-broker unblock`, Windows' emergency unblock: what
// pfctl -F and nft delete table are elsewhere, for a machine left blocked
// with nothing able to recover it. It stops the service first, or its guard
// would load the filter again, then removes Noctis' filters, sublayer and
// provider, the routes a killed capture core left on its adapter, the Wintun
// device such a core left, and the DNS answers cached while the capture ran.
// The SCM's restart of a failed service is held off while it works. A
// service the SCM cannot stop has its process ended, once shown to be the
// broker; one whose process cannot be ended, or not shown to be it, leaves
// everything as it was (reviews H2, F6 1 and 6). Past that it goes on past a
// step that fails and says what it did.
func runUnblock(args []string, out, errw io.Writer) (retErr error) {
	fs := flag.NewFlagSet("noctis-broker unblock", flag.ContinueOnError)
	fs.SetOutput(errw)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if serviceGOOS != "windows" {
		return fmt.Errorf("unblock is the Windows command; on %s run: %s", serviceGOOS, service.UnblockCommandFor(serviceGOOS))
	}
	if !elevated() {
		return needsAdmin("unblock")
	}
	var errs []error
	step := func(done string, err error) {
		if err != nil {
			errs = append(errs, err)
			fmt.Fprintf(out, "failed: %v\n", err)
			return
		}
		fmt.Fprintln(out, done)
	}
	// The journal is retired only once the service is known to be stopped:
	// a broker still running would write it again, and its guard would load
	// the filter back from it within seconds.
	stopped := false
	lay, layErr := serviceLayout()
	if layErr != nil {
		step("", layErr)
	}
	plat, err := servicePlatform()
	if err != nil {
		step("", err)
	} else {
		running, rerr := service.Running(serviceSystem, plat)
		switch {
		case rerr == nil && !running:
			stopped = true
			fmt.Fprintln(out, "the service was not running")
		default:
			// The SCM restarts a service that fails, and a broker it restarts
			// loads the filter again from the journal: that is taken away
			// for the whole unblock, before the stop (a broker the stop ends
			// with a failure would be restarted too), and put back last, the
			// service left stopped.
			restore, herr := holdRestarts()
			if herr != nil {
				herr = fmt.Errorf("taking away the service's restart after a failure: %w", herr)
				fmt.Fprintf(out, "could not take away the service's restart after a failure: %v\n", herr)
			} else {
				defer func() {
					if err := restore(); err != nil {
						err = fmt.Errorf("putting back the service's restart after a failure: %w", err)
						fmt.Fprintf(out, "failed: %v\n", err)
						retErr = errors.Join(retErr, err)
					}
					if stopped {
						fmt.Fprintln(out, stoppedNote)
					}
				}()
			}
			// An unreadable state is stopped all the same: Stop is a no-op on
			// a service that is not running.
			if err := plat.Stop(serviceSystem); err != nil {
				// A broker that runs on would load the filter again from its
				// journal: it is ended, or nothing is changed at all.
				serr := errors.Join(rerr, fmt.Errorf("stopping the service: %w", err))
				fmt.Fprintf(out, "the service did not stop: %v; ending its process\n", serr)
				kerr := herr
				if kerr == nil {
					kerr = endService(out)
				}
				if kerr != nil {
					return fmt.Errorf("the service %s could not be stopped (%v), and %v; nothing was changed, since a "+
						"broker still running would load the filters again. End it with `taskkill /F /FI \"SERVICES eq %s\"`, "+
						"or set the service to Disabled and restart Windows, then run unblock again",
						service.ServiceName, serr, kerr, service.ServiceName)
				}
				stopped = true
			} else {
				stopped = true
				step("stopped the service "+service.ServiceName, nil)
			}
		}
	}
	if err := tunPF("").Flush(tun.Anchor); err != nil {
		step("", fmt.Errorf("removing the WFP filters: %w", err))
	} else {
		step("removed Noctis' WFP filters, sublayer and provider", nil)
		// The record of the capture would make the next service start, at
		// the next boot for one, load the filter again and block the network
		// it was just freed from. It is set aside, not deleted, for a person.
		switch {
		case !stopped:
			fmt.Fprintln(out, "kept the capture journal: the service may still be running")
		case layErr != nil:
			fmt.Fprintln(out, "kept the capture journal: its directory is unknown")
		default:
			state := lay.State
			if a, err := plat.ReadArgs(serviceSystem, lay); err == nil && a.State != "" {
				state = a.State
			}
			if path, err := tun.Quarantine(state); err != nil {
				step("", fmt.Errorf("setting aside the capture journal: %w", err))
			} else if path != "" {
				step("set aside the capture journal as "+path+"; the next service start will not block the network again", nil)
			}
		}
	}
	// The route cleaner is the capture core's own (internal/broker/tun); a
	// build without one on this system has nothing to clean with.
	if clean := tunCleanRoutes(); clean != nil {
		if err := clean(); err != nil {
			step("", fmt.Errorf("removing the routes of %s: %w", tun.CaptureIface, err))
		} else {
			step("removed the routes left on "+tun.CaptureIface, nil)
		}
	}
	// Stopping the service ended its core (the job kills it with the broker),
	// so a device that stays present is held by something else and is left.
	if clear := tunClearDevice(); clear != nil {
		// Looked up first only to say what was removed.
		left, _ := verifyCaptureDevice()
		switch err := clear(); {
		case err == nil && left != "":
			step("removed "+left+", the device of "+tun.CaptureIface+" a stopped capture core left", nil)
		case err == nil:
			step("no device of "+tun.CaptureIface+" was left", nil)
		case errors.Is(err, tun.ErrCaptureDeviceInUse):
			fmt.Fprintf(out, "left %s's adapter: it is present, so something still holds it\n", tun.CaptureIface)
		default:
			step("", err)
		}
	}
	flush := tunFlushDNS()
	if flush == nil {
		flush = flushDNSCache
	}
	if err := flush(); err != nil {
		step("", fmt.Errorf("flushing the DNS cache: %w", err))
	} else {
		step("flushed the DNS cache", nil)
	}
	return errors.Join(errs...)
}

// verifyRestoredLinux fails unless the nftables table, the policy rules that
// route into the capture's table and the capture link are all gone.
func verifyRestoredLinux() error {
	// A removed table makes `nft list table` fail; that failure is the good answer.
	if _, err := tunPF("").Rules(tun.Anchor); err == nil {
		return errors.New("the firewall table inet noctis is still loaded")
	} else if !strings.Contains(err.Error(), "No such file or directory") {
		return err
	}
	left := 0
	for _, fam := range []string{"-4", "-6"} {
		out, err := verifyIPRules(fam)
		if err != nil {
			if fam == "-6" && strings.Contains(err.Error(), "Address family not supported") {
				continue
			}
			return fmt.Errorf("ip %s rule show: %w", fam, err)
		}
		var rules []struct {
			Table string `json:"table"`
		}
		if err := json.Unmarshal(out, &rules); err != nil {
			return fmt.Errorf("ip %s rule show: %w", fam, err)
		}
		for _, r := range rules {
			if r.Table == "2022" {
				left++
			}
		}
	}
	if left > 0 {
		return fmt.Errorf("%d routing rule(s) of the capture are still in place", left)
	}
	if _, err := verifyIface(tun.CaptureIface); err == nil {
		return fmt.Errorf("the capture interface %s still exists", tun.CaptureIface)
	}
	return nil
}

// verifyRestoredDarwin fails unless mode 3's filter is gone and the system's
// DNS no longer points at the capture.
func verifyRestoredDarwin() error {
	rules, err := tunPF("").Rules(tun.Anchor)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rules) != "" {
		return fmt.Errorf("the anchor %s still has rules", tun.Anchor)
	}
	shown, err := scutilShow(tun.DNSOverrideKey)
	if err != nil {
		return fmt.Errorf("reading %s: %w", tun.DNSOverrideKey, err)
	}
	if !strings.Contains(shown, "No such key") {
		return fmt.Errorf("%s is still in the dynamic store", tun.DNSOverrideKey)
	}
	return nil
}
