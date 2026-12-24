// Command noctis-broker is the privileged component (§4.5): the narrow system
// service that leases the machine's scopes, performs the operations needing
// elevation, and puts the machine back when its owner goes.
//
// It is not meant to be run by hand. An owner that starts its own broker gains
// nothing — the client checks that the endpoint and its directory belong to
// root before it sends a byte, so a user-run instance is refused exactly as a
// planted one is. What runs this is an installed service: a LaunchDaemon, a
// systemd unit, a Windows service, placed by an elevated install.
//
// Everything it needs is on the command line, because a service's environment
// is not its own: the endpoint to listen on, the directory to journal into, the
// owners allowed to drive it (uids on unix, SIDs on Windows), and, for mode 3,
// the gateway gid and the pinned capture core. It verifies both paths before it serves, and refuses rather
// than running with a journal anyone could forge.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"noctis/internal/broker"
	"noctis/internal/broker/tun"
	"noctis/internal/present"
	"noctis/internal/privileged"
	"noctis/internal/runtimefs"
)

// exit is a seam, so main's own reporting is provable.
var exit = os.Exit

func main() {
	// Started by Windows' SCM, the broker runs under its control instead: the
	// same serve path, with the SCM's stop and the service's status in place of
	// signals and sd_notify.
	if asService() {
		if err := runAsService(os.Args[1:]); err != nil {
			exit(1)
		}
		return
	}
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "noctis-broker: %v\n", err)
		exit(1)
	}
}

// asService reports a process the SCM started; never off Windows.
// runAsService runs it under the SCM (winservice_windows.go).
var (
	asService    = func() bool { return false }
	runAsService = func([]string) error { return errors.New("not a service on this system") }
)

// tunFlags are what mode 3 needs from the installer: the gateway gid, passed as
// a number because Directory Services groups are invisible to cgo-free os/user,
// and the capture core with its pinned digest. All three or none: without
// them the TUN operations are unsupported and the proxy ones carry on. Windows
// has no gateway gid: its filter lets the core out by its path, so there the
// core and its digest go together alone.
type tunFlags struct {
	GID    int
	UID    int // the uid the capture core runs as (--capture-uid); linux only, 0 on macOS
	Core   string
	Digest string
}

var lowerHex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (f tunFlags) enabled() bool { return f.GID != 0 || f.Core != "" || f.Digest != "" }

func (f tunFlags) validate() error {
	if !f.enabled() {
		return nil
	}
	if tunGOOS == "windows" {
		if f.GID != 0 {
			return errors.New("--gateway-gid is not used on windows: the filter lets the capture core out by its path")
		}
		if f.UID != 0 {
			return errors.New("--capture-uid is for linux only")
		}
		if f.Core == "" || f.Digest == "" {
			return errors.New("--capture-core and --capture-digest go together; mode 3 needs both")
		}
	} else {
		if f.GID == 0 || f.Core == "" || f.Digest == "" {
			return errors.New("--gateway-gid, --capture-core and --capture-digest go together; mode 3 needs all three")
		}
		if f.GID < 1 || f.GID > 65535 {
			return fmt.Errorf("--gateway-gid %d is outside 1-65535", f.GID)
		}
	}
	if !absFor(tunGOOS, f.Core) {
		return fmt.Errorf("--capture-core %q is not an absolute path", f.Core)
	}
	if !lowerHex64.MatchString(f.Digest) {
		return errors.New("--capture-digest is not 64 lowercase hex characters (a SHA-256)")
	}
	switch tunGOOS {
	case "linux":
		if f.UID == 0 {
			return errors.New("--capture-uid is required on linux")
		}
		if f.UID < 1 || f.UID > 65535 {
			return fmt.Errorf("--capture-uid %d is outside 1-65535", f.UID)
		}
	case "darwin":
		if f.UID != 0 {
			return errors.New("--capture-uid is for linux only")
		}
	}
	return nil
}

// absFor is filepath.IsAbs for goos's paths: a unix path is absolute by its
// leading slash wherever the rules for it are checked.
func absFor(goos, p string) bool {
	if goos == "windows" {
		return filepath.IsAbs(p)
	}
	return path.IsAbs(p)
}

// tunGOOS is the OS whose rules validate applies; a seam so a test covers both.
var tunGOOS = runtime.GOOS

// Seams. Ownership by root cannot be arranged through a real filesystem without
// being root, so the two stats are swapped in tests — the same seam the client
// side and runtimefs take, and for the same reason.
var (
	statEndpoint = privileged.StatEndpoint
	statState    = privileged.StatStateDir
)

// Seams over what mode 3 drives, so the service's wiring runs in a test with
// no pfctl, no route table and no core.
var (
	// tunPF is the system's filter; core is the capture core's path, which only
	// the Windows filter uses (it lets the core out by path, not by gid).
	tunPF      = func(core string) tun.PF { return tun.NewSystemFilterFor(core) }
	tunProbe   = tun.NewRouteProbe
	tunCapture = func(core, digest string, uid, gid int, dir string, probe tun.RouteProbe) tun.Capture {
		return tun.NewCapture(core, digest, uid, gid, dir, probe, nil)
	}
	// tunPS lists processes for the startup sweep of left-over capture cores;
	// nil is the real /bin/ps.
	tunPS tun.Runner
	// tunFlushDNS is the resolver-cache flush each capture runs; nil is none.
	tunFlushDNS = tun.NewDNSFlusher
	// tunResolvers reads the system resolvers each capture routes; nil is none.
	tunResolvers = tun.NewResolverReader
	// tunPinGateway keeps the default gateway reachable when it is a routed resolver.
	tunPinGateway = tun.NewGatewayPin
	// tunGatewayRoute puts back the system's own route to that gateway, which the
	// capture replaces.
	tunGatewayRoute = tun.NewGatewayRoute
	// tunDNSOverride points the system's DNS at the capture and puts it back
	// (nil, nil is none): DHCP's own resolvers are interface-bound and cannot be
	// routed into it.
	tunDNSOverride = tun.NewDNSOverrider
	// tunFilterWatch reports changes to the system's firewall (nft monitor on
	// linux, WFP change notifications on Windows); nil is none.
	tunFilterWatch = tun.NewFilterWatcher
	// tunWantDNS selects whether the system's DNS needs the override (linux:
	// only when systemd-resolved runs it); nil is the Manager's default.
	tunWantDNS = tun.NewDNSWanter
	// tunCleanRoutes removes the policy rules a killed core leaves (linux); nil is none.
	tunCleanRoutes = tun.NewRoutesCleaner
	// tunClearDevice removes the adapter a killed core leaves (Windows' Wintun
	// device); nil is none.
	tunClearDevice = tun.NewCaptureDeviceCleaner
	// tunReplyRule adds the IPv6 reply rule for reverse-path filters (linux); nil is none.
	tunReplyRule = tun.NewSystemReplyRule
	// tunConntrack keeps connection tracking on while the broker runs (linux); nil is none.
	tunConntrack = tun.NewSystemConntrackKeeper
	// tunBootID reads the kernel's boot identity, so a new session can take over a capture after a reboot.
	tunBootID = tun.NewBootID
)

// filterCheckEvery is how long a removed filter table can stay unnoticed when
// the watcher misses it (or, on macOS, has none).
const filterCheckEvery = 5 * time.Second

func run(args []string, out, errw io.Writer) error {
	return runIn(context.Background(), args, out, errw)
}

// runIn is run under a context that can end the service from outside, as the
// SCM's stop does; a signal ends it too.
func runIn(parent context.Context, args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "install" || args[0] == "uninstall") {
		return runService(args[0], args[1:], out, errw)
	}
	if len(args) > 0 && args[0] == "unblock" {
		return runUnblock(args[1:], out, errw)
	}
	fs := flag.NewFlagSet("noctis-broker", flag.ContinueOnError)
	fs.SetOutput(errw)
	endpoint := fs.String("endpoint", privileged.DefaultEndpoint(runtime.GOOS),
		"socket to listen on; the installed service's own path for this platform")
	state := fs.String("state", privileged.SystemStateDir(runtime.GOOS, os.Getenv),
		"directory to journal into; must be root's and writable by nobody else")
	check := fs.Bool("check", false, "verify the paths and the arguments, then exit")
	showVersion := fs.Bool("version", false, "print the version and build, then exit")
	kind := fs.String("manifest", "", "print the service definition an installer places: launchd, systemd or windows-service")
	program := fs.String("program", "/usr/local/libexec/noctis-broker",
		"where the installer puts this binary, for a manifest to name")
	var owners ownerList
	fs.Var(&owners, "owner", "a uid (a SID on Windows) allowed to drive this broker; may be repeated")
	var tf tunFlags
	fs.IntVar(&tf.GID, "gateway-gid", 0, "the gid the capture core runs under, which pf lets out; mode 3 on macOS and linux only")
	fs.StringVar(&tf.Core, "capture-core", "", "absolute path of the capture core (sing-box); mode 3 only")
	fs.StringVar(&tf.Digest, "capture-digest", "", "the capture core's pinned SHA-256, lowercase hex; mode 3 only")
	fs.IntVar(&tf.UID, "capture-uid", 0, "the uid the capture core runs as; mode 3 on linux only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := tf.validate(); err != nil {
		return err
	}
	// Which flags were actually given, so a manifest for another platform takes
	// that platform's paths rather than this host's defaults.
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	if *showVersion {
		fmt.Fprintf(out, "noctis-broker %s %s\n", version, selfBuild())
		return nil
	}
	if *kind != "" {
		return writeManifest(out, *kind, *program, *endpoint, *state, owners, tf, given)
	}
	if *endpoint == "" {
		return fmt.Errorf("no endpoint is defined for %s; pass --endpoint", runtime.GOOS)
	}
	if *state == "" {
		return fmt.Errorf("no state directory is defined for %s; pass --state", runtime.GOOS)
	}
	if len(owners) == 0 {
		return errors.New("no --owner was given; a broker nobody may drive is not worth starting")
	}
	if err := checkState(*state); err != nil {
		return err
	}
	if *check {
		fmt.Fprintf(out, "endpoint %s\nstate %s\nowners %v\n", *endpoint, *state, []string(owners))
		if tf.enabled() && tf.GID == 0 {
			fmt.Fprintf(out, "mode 3 core %s\n", tf.Core)
		} else if tf.enabled() {
			fmt.Fprintf(out, "mode 3 gid %d core %s\n", tf.GID, tf.Core)
		} else {
			fmt.Fprintln(out, "mode 3 off")
		}
		return checkEndpointPlace(*endpoint)
	}
	// The signal handler is installed before the endpoint opens, so a stop that
	// arrives the instant the socket appears is caught rather than killing the
	// service mid-bind.
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	l, err := openListener(ctx, *endpoint, out)
	if err != nil {
		return err
	}
	return serve(ctx, l, *state, owners, tf, out)
}

// writeManifest prints a service definition. It checks no paths: the point of a
// manifest is to describe a machine that has not been set up yet, so the
// directories it names are the ones the installer is about to make.
func writeManifest(out io.Writer, kind, program, endpoint, state string, owners ownerList, tf tunFlags, given map[string]bool) error {
	goos, ok := manifestKinds[kind]
	if !ok {
		return fmt.Errorf("manifest %q is not launchd, systemd or windows-service", kind)
	}
	if len(owners) == 0 {
		return errors.New("no --owner was given; a manifest must name who may drive the service")
	}
	// launchd and systemd definitions name owners by uid, a Windows one by SID.
	if goos == "windows" {
		for _, o := range owners {
			if _, err := parseOwner("windows", o); err != nil {
				return err
			}
		}
	} else if _, err := owners.uids(); err != nil {
		return err
	}
	if !given["endpoint"] {
		endpoint = privileged.DefaultEndpoint(goos)
	}
	if !given["state"] {
		state = privileged.SystemStateDir(goos, os.Getenv)
	}
	text, err := manifest(kind, manifestInput{Program: program, Endpoint: endpoint, State: state, Owners: owners, TUN: tf})
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, text)
	return err
}

// checkState refuses a journal directory that is not root's alone.
func checkState(dir string) error {
	info, err := statState(dir)
	if err != nil {
		return err
	}
	return privileged.CheckStateDir(info)
}

// checkEndpointPlace verifies the directory the socket will be bound in, which
// is what a client's own check will judge. A missing socket is expected before
// the first start, so only the surroundings are read.
func checkEndpointPlace(path string) error {
	info, err := statEndpoint(path)
	if errors.Is(err, privileged.ErrNoBroker) {
		return nil // nothing bound yet, which is the state before a first start
	}
	if err != nil {
		return err
	}
	return privileged.CheckEndpoint(info)
}

// serve recovers what a previous instance left, then answers owners until the
// context ends. Recovery runs before the first connection is accepted: a
// machine left changed by an instance that died is put back before anything is
// allowed to change it again.
//
// The listener is passed in rather than opened here, so the whole loop — the
// ordinary stop, and a listener that fails under it — is drivable without a
// signal and without a privileged path.
// recoverRetry is how often a mode 3 recovery that failed at startup is tried
// again. At boot the machine is still starting and a tool the recovery runs
// can time out; one failure must not leave the service blocked for good.
var recoverRetry = 10 * time.Second

func serve(ctx context.Context, l net.Listener, state string, owners ownerList, tf tunFlags, out io.Writer) error {
	// Mode 3 reports from its own goroutines, so the log is written under a
	// lock.
	out = &lockedWriter{w: out}
	// Read before anything else the broker does at boot: it is about what
	// was already there when it started.
	bootNotice := bootNetworkNotice()
	if bootNotice != "" {
		fmt.Fprintf(out, "boot: %s\n", bootNotice)
	}
	rd := &readiness{out: out}
	eff := broker.NewSystemEffects(nil, state)
	var mode3 *tun.Manager
	// modeThreeReady is false only while mode 3 is in use and its startup
	// recovery failed: READY=1 lets the network come up, which must not happen
	// while the fail-closed filter is not loaded.
	modeThreeReady := true
	if tf.enabled() {
		// The capture is recovered before the first connection too: a filter
		// left by an instance that died is flushed, or held for its session's
		// return, before anyone can start another.
		//
		// Connection tracking is switched on first: loading the mode 3 table is
		// what would otherwise switch it on, and a session already open then
		// meets it mid-stream and is reset. A failure leaves mode 3 fail-closed
		// and only widens that residual, so it is logged and serving goes on.
		if tunGOOS == "linux" {
			if k := tunConntrack(); k != nil {
				if err := k.Ensure(); err != nil {
					fmt.Fprintf(out, "keeping connection tracking on failed: %v\n", err)
				}
			}
		}
		m, err := newTUN(state, filepath.Dir(l.Addr().String()), tf, out)
		if err != nil {
			fmt.Fprintf(out, "mode 3 is off: %v\n", err)
			// A journal left by an earlier run means its filter may still be
			// up with nothing able to recover it; READY would open the network
			// over it. An unreadable journal counts: it cannot be ruled out.
			if rec, jerr := tun.Load(state); rec != nil || jerr != nil {
				modeThreeReady = false
				fmt.Fprintf(out, "mode 3 is off but its journal says the filter must be up: %v\n", err)
			}
		} else {
			eff.WithTUN(m)
			mode3 = m
			if err := m.Recover(nil); err != nil {
				modeThreeReady = false
				fmt.Fprintf(out, "mode 3 recovery reported a problem: %v\n", err)
			}
		}
	}
	// A recovery that could not finish is said out loud and not fatal: the
	// journals it could read have been put back, and refusing to start would
	// leave the machine with no service at all. What it did is said too, so an
	// operator reading the service's log knows whether the machine was left
	// changed by whatever went before.
	switch rep, err := eff.Recover(); {
	case err != nil:
		fmt.Fprintf(out, "recovery reported a problem: %v\n", err)
	case rep.Transactions > 0 || rep.Unreadable > 0:
		fmt.Fprintf(out, "recovered %d transaction(s): put back %v, left %v, %d journal(s) unreadable\n",
			rep.Transactions, rep.Restored, rep.Conflicts, rep.Unreadable)
	}
	if modeThreeReady {
		rd.ready()
	}
	if mode3 != nil {
		// A no-op when startup recovery already sent READY=1.
		go retryRecovery(ctx, mode3, out, rd.ready, recoverRetry)
	}
	go func() {
		<-ctx.Done()
		// The capture core goes first, and only it: launchd does not reap it,
		// because it runs in a process group of its own, outside the job's.
		// The filter and the journal stay, so the machine is fail-closed and a
		// restarted broker resumes the session within its grace; from here
		// connections that end are the broker going, not their owners.
		if mode3 != nil {
			if err := mode3.Shutdown(); err != nil {
				report(out, err)
			}
		}
		// Closing the listener ends the accept loop; each served connection
		// gives its scopes back as it goes, which puts the machine back.
		_ = l.Close()
	}()
	listening := "listening on"
	if r, ok := l.(*retryListener); ok && r.waiting() {
		listening = "serving once it opens"
	}
	fmt.Fprintf(out, "%s %s, journalling into %s, for owners %v\n", listening, l.Addr(), state, []string(owners))
	err := privileged.ServeListener(l, stamped{Effects: eff, version: version, build: selfBuild(), bootNotice: bootNotice}, ownerOf(owners))
	if ctx.Err() != nil {
		return nil // the close was ours
	}
	return err
}

// captureDirIn places the capture directory and says whether the core's user
// shares it. On linux the core runs as another user and must reach it: the
// state directory is root 0700, so the directory lives in the runtime directory
// (root 0755), where the ownership hook hands it to the core's user; it is then
// not ours any more, so EnsureDir's owner check cannot be used on it. macOS
// keeps it under the state directory.
var captureDirIn = func(state, runDir string) (string, bool, error) {
	return captureDirFor(runtime.GOOS, state, runDir)
}

func captureDirFor(goos, state, runDir string) (string, bool, error) {
	if goos == "linux" {
		if !path.IsAbs(runDir) {
			return "", false, fmt.Errorf("the runtime directory %q is not an absolute path", runDir)
		}
		return path.Join(runDir, "capture"), true, nil
	}
	return filepath.Join(state, "capture"), false, nil
}

// newTUN builds mode 3's Manager. The capture core's config and working files
// go in a directory of their own (captureDirIn).
func newTUN(state, runDir string, tf tunFlags, out io.Writer) (*tun.Manager, error) {
	dir, shared, err := captureDirIn(state, runDir)
	if err != nil {
		return nil, err
	}
	if shared {
		// systemd removes the runtime directory when the service stops, and
		// the uninstall recovery runs after that. The broker is root, so what
		// it makes here is root's; an existing one is left as it is.
		if _, serr := os.Stat(runDir); errors.Is(serr, fs.ErrNotExist) {
			if err := os.MkdirAll(runDir, 0o755); err != nil {
				return nil, err
			}
			if err := os.Chmod(runDir, 0o755); err != nil {
				return nil, err
			}
		}
		err = tun.EnsureCaptureDir(dir, tf.UID)
	} else if runtime.GOOS == "windows" {
		// The state directory's protected DACL, set on the capture directory
		// itself (tun.EnsureCaptureDir): the core's config holds the session's
		// credentials, and its working files are LocalSystem's.
		err = tun.EnsureCaptureDir(dir, tf.UID)
	} else {
		err = runtimefs.EnsureDir(dir)
	}
	if err != nil {
		return nil, err
	}
	return tun.NewManager(tunConfig(state, dir, tf, out)), nil
}

// tunConfig is what the Manager is given, apart from the directory work, so the
// wiring is checkable without starting its guard.
func tunConfig(state, dir string, tf tunFlags, out io.Writer) tun.ManagerConfig {
	probe := tunProbe()
	pin, unpin := tunPinGateway()
	findGW, restoreGW := tunGatewayRoute()
	override, restore := tunDNSOverride()
	// The filter is re-checked on a timer on every system; Linux (nft
	// monitor) and Windows (WFP change notifications) also have a watcher that
	// notices a removal at once. On Windows the 5 s check stays: it also
	// recomputes the set for adapters that come and go, which no filter
	// notification reports.
	var filterChanges func(<-chan struct{}) <-chan struct{}
	var filterCheck time.Duration
	switch tunGOOS {
	case "linux", "windows":
		filterChanges, filterCheck = tunFilterWatch(), filterCheckEvery
	case "darwin":
		filterCheck = filterCheckEvery
	}
	var keepTracking func() error
	if tunGOOS == "linux" {
		if k := tunConntrack(); k != nil {
			keepTracking = k.Ensure
		}
	}
	return tun.ManagerConfig{
		KeepTracking: keepTracking,
		StateDir:     state,
		PF:           tunPF(tf.Core),
		NewCapture:   func() tun.Capture { return tunCapture(tf.Core, tf.Digest, tf.UID, tf.GID, dir, probe) },
		Probe:        probe,
		BootID:       tunBootID(),
		GatewayGID:   tf.GID,
		CaptureUID:   tf.UID,
		Report:       func(err error) { report(out, err) },
		// A core a crashed broker left is swept before anything is trusted.
		CaptureCore:  tf.Core,
		CaptureDir:   dir,
		PS:           tunPS,
		FlushDNS:     tunFlushDNS(),
		Resolvers:    tunResolvers(),
		PinGateway:   pin,
		UnpinGateway: unpin,
		OverrideDNS:  override,
		RestoreDNS:   restore,
		// The filter is watched, and looked at on a timer too: nft monitor can
		// miss a table's removal.
		FilterChanges: filterChanges,
		FilterCheck:   filterCheck,
		WantDNS:       tunWantDNS(),
		CleanRoutes:   tunCleanRoutes(),
		ReplyRule:     tunReplyRule(),
		// A killed core's Wintun device goes with the capture's end.
		ClearCaptureDevice: tunClearDevice(),
		// The system's own route to the gateway, put back when the capture ends.
		FindGatewayRoute:    findGW,
		RestoreGatewayRoute: restoreGW,
	}
}

// report writes what mode 3 says when nobody is waiting on it. Its text carries
// pfctl's and the core's output, so every line goes through present.Line.
func report(out io.Writer, err error) {
	lines := strings.Split(err.Error(), "\n")
	for i, l := range lines {
		lines[i] = present.Line(l)
	}
	fmt.Fprintf(out, "mode 3: %s\n", strings.Join(lines, "\n  "))
}

// lockedWriter serialises writes to the service's log.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// retrier is the part of *tun.Manager the retry loop uses.
type retrier interface{ RetryRestore() (bool, error) }

// retryRecovery runs mode 3's recovery again while the one at startup left it
// unfinished, and stops once there is nothing left to finish. A failure is
// logged only when it says something new, so a machine stuck on one cause
// does not fill the log every few seconds. The interval is a parameter, not
// read from recoverRetry here, so the goroutine never touches a package var
// that another caller may rewrite while it runs.
func retryRecovery(ctx context.Context, m retrier, out io.Writer, onRecovered func(), every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pending, err := m.RetryRestore()
		switch {
		case err == nil && pending:
			fmt.Fprintln(out, "mode 3 recovered on retry")
			onRecovered()
			return
		case err == nil:
			onRecovered()
			return
		case err.Error() != last:
			last = err.Error()
			fmt.Fprintf(out, "mode 3 recovery retry: %v\n", err)
		}
	}
}
