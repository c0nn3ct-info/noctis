package tun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"noctis/internal/present"
	"noctis/internal/privileged"
)

// Capture supervises one run of the capture core. It is single-use: a restart
// is a new Capture, so a stale Exited value can never be read as the new run's.
type Capture interface {
	// Start writes cfg where the core reads it, verifies the core against its
	// pinned digest, runs it and returns once the default route goes through a
	// utun that did not exist before, naming it. A core that fails verification
	// is never started; any later failure kills and reaps it before Start
	// returns.
	Start(cfg []byte) (iface string, err error)
	// Exited receives the core's wait error (nil for a clean exit) exactly once
	// and is then closed. It is sent once the core's output has reached Log,
	// so the tail read on an exit holds its last lines.
	Exited() <-chan error
	// Stop ends the core: SIGTERM, then SIGKILL after a grace period. It is
	// idempotent, and nil for a core that has already exited.
	Stop() error
	// Healthy fails once the core has exited, its utun is gone, or the default
	// route no longer goes through it.
	Healthy() error
	// Log is the tail of the core's output, every line passed through
	// present.Line, for the message a failure shows.
	Log() string
}

// RouteProbe reads what readiness and health need from the routing table and
// the interface list. A seam: tests answer from fields and touch no route.
type RouteProbe interface {
	// DefaultVia names the interface the whole address space leaves through
	// (see splitProbes: the capture does not move the system default route).
	DefaultVia() (iface string, err error)
	// Interfaces lists every interface name, so the utuns that predate the core
	// can be told from the one it makes.
	Interfaces() ([]string, error)
	// Exists reports whether the interface is listed; a list that cannot be read
	// reads as absent, which fails a health check rather than passing it.
	Exists(iface string) bool
	// IsCapture reports whether the interface is the capture's own: it carries
	// 172.19.0.1, has MTU 9000 and, when wantV6, carries fdfe:dcba:9876::1.
	// Readiness uses it to tell the capture's utun from any other new one that
	// also carries the split routes (a VPN coming up in the same window); the
	// address alone is not enough, because sing-box-based clients use the same
	// /30. An interface that cannot be read reads as not the capture.
	IsCapture(iface string, wantV6 bool) bool
}

// Starter starts the prepared command; a seam over (*exec.Cmd).Start.
type Starter func(cmd *exec.Cmd) error

// captureFile is the config's name in the capture directory.
const captureFile = "capture.json"

// logCap bounds what is kept of the core's output: enough tail for an error
// message, never the whole of a long run.
const logCap = 64 << 10

// Package vars so tests can shorten them. readyTimeout bounds the wait for the
// route to move; readyPoll is how often it is read; stopGrace is how long a
// SIGTERM, and then a SIGKILL, is given to take effect.
var (
	readyTimeout = 10 * time.Second
	readyPoll    = 100 * time.Millisecond
	stopGrace    = 5 * time.Second
	// logDrain bounds how long a reaped core's output is waited for before
	// Exited is sent: something it spawned may hold the output open.
	logDrain = time.Second
)

// copyLog moves the core's output into the log; a seam so a test can make it
// slow.
var copyLog = io.Copy

type capture struct {
	binary, dir string
	digest      string
	verify      func(path, digest string) error
	uid, gid    int
	// own hands a path to the core's user; nil leaves ownership alone (macOS,
	// where the core is root).
	own func(path string) error
	// refuseRoot makes Start fail for uid 0: on linux the core is never root.
	refuseRoot bool
	// noIDs skips the gid check: on Windows the filter lets the core out by its
	// path, so neither id is used.
	noIDs bool
	// clearStale removes what a capture core that was killed left of its
	// adapter, before the start looks for one (Windows: the Wintun device,
	// clearCaptureDevice); nil has nothing to remove. ErrCaptureDeviceInUse
	// is no failure: an adapter that is present is the start's to refuse.
	clearStale func() error
	probe      RouteProbe
	start      Starter
	prepare    func(*exec.Cmd)
	// The package's seams as they were when the capture was made, so its
	// goroutines never read a var a test is changing.
	copyLog  func(io.Writer, io.Reader) (int64, error)
	logDrain time.Duration

	log     *ring
	logDone chan struct{} // closed once the core's output has all reached log
	exited  chan error
	done    chan struct{} // closed once the wait goroutine has reaped the core

	mu       sync.Mutex
	started  bool
	stopping bool
	reaped   bool
	proc     *os.Process
	iface    string
	waitErr  error
}

// newCapture is NewCapture without the OS's defaults: prepare sets what the
// platform puts on the command (credentials, process group). A nil start is
// (*exec.Cmd).Start.
func newCapture(binary, digest string, uid, gid int, dir string, probe RouteProbe, start Starter, prepare func(*exec.Cmd)) *capture {
	if start == nil {
		start = (*exec.Cmd).Start
	}
	return &capture{
		binary: binary, digest: digest, verify: VerifyCore,
		uid: uid, gid: gid, dir: dir, probe: probe, start: start, prepare: prepare,
		copyLog: copyLog, logDrain: logDrain,
		log:     &ring{max: logCap},
		logDone: make(chan struct{}),
		exited:  make(chan error, 1),
		done:    make(chan struct{}),
	}
}

func (c *capture) Exited() <-chan error { return c.exited }

func (c *capture) Log() string { return c.log.String() }

func (c *capture) Start(cfg []byte) (iface string, err error) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return "", errors.New("capture: already started")
	}
	c.started = true
	c.mu.Unlock()

	if !filepath.IsAbs(c.binary) || !filepath.IsAbs(c.dir) {
		return "", errors.New("capture: the core and its directory must be absolute paths")
	}
	if !c.noIDs && (c.gid < 1 || c.gid > 65535) {
		return "", fmt.Errorf("capture: gateway gid %d is outside 1-65535", c.gid)
	}
	if c.refuseRoot && c.uid == 0 {
		return "", errors.New("capture: on linux the capture core does not run as root")
	}
	if c.refuseRoot && (c.uid < 1 || c.uid > 65535) {
		return "", fmt.Errorf("capture: core uid %d is outside 1-65535", c.uid)
	}
	if c.clearStale != nil {
		if err := c.clearStale(); err != nil && !errors.Is(err, ErrCaptureDeviceInUse) {
			return "", fmt.Errorf("capture: %w", err)
		}
	}
	names, err := c.probe.Interfaces()
	if err != nil {
		return "", fmt.Errorf("capture: listing interfaces: %w", err)
	}
	before := map[string]bool{}
	for _, n := range names {
		if n == CaptureIface && captureIfaceName(n) {
			return "", fmt.Errorf("capture: %s %w; a previous capture was not cleaned up, or another program uses the name", CaptureIface, ErrCaptureIfaceTaken)
		}
		if captureIfaceName(n) {
			before[n] = true
		}
	}
	// The core runs as another user on linux: it must be able to read its
	// config and write its working files before it starts.
	// Handing the directory over by path is safe only because its parent is
	// not writable by the core's user (linux: root's /run/noctis), so nobody
	// can swap the directory for a link between the checks and the chown.
	if c.own != nil {
		if err := c.own(c.dir); err != nil {
			return "", fmt.Errorf("capture: handing the capture directory to the core's user: %w", err)
		}
		if err := os.Chmod(c.dir, 0o700); err != nil {
			return "", fmt.Errorf("capture: handing the capture directory to the core's user: %w", err)
		}
	}
	file := filepath.Join(c.dir, captureFile)
	if err := writeAtomic(c.dir, captureFile, cfg); err != nil {
		return "", fmt.Errorf("capture: writing the config: %w", err)
	}
	// By path again, and again safe only because the parent is root's: the
	// directory now belongs to the core's user, who could swap the config for
	// a link here, so own must not follow links (linux uses Lchown; a swapped
	// link leaves the core without a readable config, which fails closed).
	if c.own != nil {
		if err := c.own(file); err != nil {
			os.Remove(file)
			return "", fmt.Errorf("capture: handing the capture directory to the core's user: %w", err)
		}
	}
	cmd := exec.Command(c.binary, "run", "-c", file, "-D", c.dir)
	if c.prepare != nil {
		c.prepare(cmd)
	}
	// Verified here, not by the caller: nothing but the exec itself lies
	// between the check and the start.
	if err := c.verify(c.binary, c.digest); err != nil {
		os.Remove(file)
		return "", fmt.Errorf("capture: %w", err)
	}
	// The output goes through a pipe of our own rather than one exec copies:
	// Wait then returns at the reap, even while something the core spawned
	// still holds the pipe, so the reap is known the moment it happens.
	r, w, err := os.Pipe()
	if err != nil {
		os.Remove(file)
		return "", fmt.Errorf("capture: %w", err)
	}
	cmd.Stdout, cmd.Stderr = w, w
	err = c.start(cmd)
	w.Close()
	if err == nil && cmd.Process == nil {
		err = errors.New("the core was not started")
	}
	if err != nil {
		r.Close()
		os.Remove(file)
		return "", fmt.Errorf("capture: starting the core: %w", err)
	}
	go func() {
		defer close(c.logDone)
		_, _ = c.copyLog(c.log, r)
		r.Close()
	}()
	c.mu.Lock()
	c.proc = cmd.Process
	stopping := c.stopping
	c.mu.Unlock()
	go c.wait(cmd, file)

	// From here every way out but success kills and reaps the core, a panic
	// included. A kill that does not take is joined to the error, so a child
	// left behind is never silent.
	defer func() {
		if iface == "" {
			err = errors.Join(err, c.kill())
		}
	}()
	// A Stop that came while the core was being started found no process to
	// signal; it is honoured here instead of being lost.
	if stopping {
		return "", errors.New("capture: stopped while starting")
	}
	ready, err := c.awaitReady(before, bytes.Contains(cfg, []byte(captureInet6)))
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.iface = ready
	c.mu.Unlock()
	return ready, nil
}

// wait is the one place cmd.Wait is called. The config goes with the process:
// it holds the session's credentials and has no use once the core is gone.
//
// reaped is set the moment Wait returns: the output is a pipe of our own, not
// one exec copies, so Wait returns at the reap, not when every holder of the
// pipe has let go of it. done closes only after Exited holds its value, so
// whoever waited on done finds the value there.
//
// Right after the reap, whatever the core spawned is swept, however the core
// went: stopped, killed, or on its own. A group id stays reserved while any
// member lives, so a sweep sent this soon reaches only what is left of the
// core's group. It also lets go of the output those members held open.
//
// Exited waits for the core's output to have reached the log, logDrain at
// most, so the tail a blocked error carries, and the Log() of a failed Start,
// hold the core's last words rather than whatever the copier had got to.
func (c *capture) wait(cmd *exec.Cmd, file string) {
	err := cmd.Wait()
	c.mu.Lock()
	c.reaped = true
	c.waitErr = err
	c.mu.Unlock()
	sweepGroup(cmd.Process)
	os.Remove(file)
	drain := time.NewTimer(c.logDrain)
	select {
	case <-c.logDone:
	case <-drain.C:
	}
	drain.Stop()
	c.exited <- err
	close(c.exited)
	close(c.done)
}

func (c *capture) isReaped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reaped
}

// awaitReady polls until the default route goes through a utun that was not
// there before the core started, while the core is still running.
//
// The utun must also carry captureAddr, the address only this core configures:
// a new utun that carries the split routes but not our address is someone
// else's tunnel coming up in the same window, and is not the capture (the Task 8
// concern, closed in Task 13's fix round; the first root run showed the utun the
// core holds cannot be named by lsof, so the address is the tie).
func (c *capture) awaitReady(before map[string]bool, wantV6 bool) (string, error) {
	deadline := time.NewTimer(readyTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(readyPoll)
	defer tick.Stop()
	for {
		if via, err := c.probe.DefaultVia(); err == nil && captureIfaceName(via) && !before[via] && c.alive() && c.probe.IsCapture(via, wantV6) {
			return via, nil
		}
		select {
		case <-c.done:
			return "", fmt.Errorf("capture: the core exited before it was ready: %v", c.exitErr())
		case <-deadline.C:
			return "", fmt.Errorf("capture: the default route did not move to a new utun within %s; the core was not ready", readyTimeout)
		case <-tick.C:
		}
	}
}

// alive is whether the core is still running: not reaped by the wait
// goroutine, and still running by the OS's own account (procAlive).
func (c *capture) alive() bool {
	return !c.isReaped() && procAlive(c.running())
}

func (c *capture) exitErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waitErr
}

func (c *capture) running() *os.Process {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proc
}

// kill sends SIGKILL to the core's group and waits for the reap.
func (c *capture) kill() error {
	// Once reaped, the pid and its group id are the system's to hand out
	// again, and a root SIGKILL must not reach whoever holds them now.
	if c.isReaped() {
		<-c.done
		return nil
	}
	p := c.running()
	signalGroup(p, syscall.SIGKILL)
	select {
	case <-c.done:
		return nil
	case <-time.After(stopGrace):
		return fmt.Errorf("capture: the core (pid %d) did not exit after SIGKILL", p.Pid)
	}
}

func (c *capture) Stop() error {
	c.mu.Lock()
	c.stopping = true
	p := c.proc
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	if c.isReaped() {
		<-c.done
		return nil
	}
	signalGroup(p, syscall.SIGTERM)
	select {
	case <-c.done:
		// The core went on SIGTERM; what it spawned and did not was swept
		// by the wait goroutine, right after the reap.
		return nil
	case <-time.After(stopGrace):
	}
	return c.kill()
}

func (c *capture) Healthy() error {
	c.mu.Lock()
	iface := c.iface
	c.mu.Unlock()
	if iface == "" {
		return errors.New("capture: not running")
	}
	if c.isReaped() {
		return fmt.Errorf("capture: the core exited: %v", c.exitErr())
	}
	if !c.probe.Exists(iface) {
		return fmt.Errorf("capture: %s is gone", iface)
	}
	via, err := c.probe.DefaultVia()
	if err != nil {
		return fmt.Errorf("capture: reading the default route: %w", err)
	}
	if via != iface {
		return fmt.Errorf("capture: the default route goes through %s, not %s", via, iface)
	}
	return nil
}

// writeAtomic writes data to dir/name through an fsynced 0600 temp file and a
// rename, so the core never reads a half-written config.
func writeAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, name+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// CreateTemp makes the file 0600: the config carries session credentials.
	_, err = f.Write(data)
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, name))
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// ring keeps the last max bytes written to it.
type ring struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if over := len(r.buf) - r.max; over > 0 {
		r.buf = append(r.buf[:0], r.buf[over:]...)
		r.truncated = true
	}
	return len(p), nil
}

// String returns the kept lines, each through present.Line: the core's output
// is not ours, and it reaches a terminal. A line the cap cut into is dropped,
// and so are lines with nothing left to show.
func (r *ring) String() string {
	r.mu.Lock()
	s := string(r.buf)
	cut := r.truncated
	r.mu.Unlock()
	lines := strings.Split(s, "\n")
	if cut {
		lines = lines[1:]
	}
	var out []string
	for _, l := range lines {
		if l = present.Line(l); strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

var _ io.Writer = (*ring)(nil)

// routeProbe is the RouteProbe over `route -n get` and `ifconfig -l`.
type routeProbe struct{ route, ifconfig Runner }

var routeIface = regexp.MustCompile(`(?m)^\s*interface:\s*(\S+)\s*$`)

func parseRouteInterface(out string) (string, error) {
	m := routeIface.FindStringSubmatch(out)
	if m == nil {
		return "", errors.New("route: no interface for the route")
	}
	return m[1], nil
}

// halfProbes are public addresses in each half of the IPv4 space. sing-box's
// auto_route leaves the system default route on the physical adapter and
// installs the capture as two halves (0.0.0.0/1 and 128.0.0.0/1, which macOS
// lists split further as 1, 2/7, 4/6, 8/5, ... and 128/1), so `route -n get
// default` never names the utun: the first root run (Task 13) waited out the
// whole readiness timeout with the core up and the routes in place. The probe
// asks about an address in each half instead. None is contacted: route(8) only
// reads the table.
//
// An address can be answered by a route narrower than the half it stands for: a
// host route macOS cloned for an address in use, or one another VPN installs
// past its own tunnel (Happ puts 8.8.8.8 on the physical adapter, measured
// 2026-11-18). Such an answer says where that one host goes, not the half, so
// the next address of the half is asked. The first of each half is the one the
// probe has always asked.
var halfProbes = [2][]string{
	{"8.8.8.8", "51.0.0.1", "97.0.0.1"},
	{"208.67.222.222", "139.0.0.1", "185.0.0.1"},
}

// narrowestHalfPiece is the longest prefix the capture's own routes have
// (1.0.0.0/8); an answer from a longer one is an exception, not the half.
const narrowestHalfPiece = 8

var (
	routeDest = regexp.MustCompile(`(?m)^\s*destination:\s*(\S+)\s*$`)
	routeMask = regexp.MustCompile(`(?m)^\s*mask:\s*(\S+)\s*$`)
)

// parseRoutePrefix is the prefix length of the route `route -n get` answered
// with: 0 for the default route, 32 for a host route (macOS prints no mask for
// one), else the mask's length.
func parseRoutePrefix(out string) (int, error) {
	d := routeDest.FindStringSubmatch(out)
	if d == nil {
		return 0, errors.New("route: no destination for the route")
	}
	if d[1] == "default" {
		return 0, nil
	}
	m := routeMask.FindStringSubmatch(out)
	if m == nil {
		return 32, nil
	}
	ip := net.ParseIP(m[1]).To4()
	if ip == nil {
		return 0, fmt.Errorf("route: mask %q is not an IPv4 mask", m[1])
	}
	ones, bits := net.IPMask(ip).Size()
	if bits == 0 {
		return 0, fmt.Errorf("route: mask %q is not contiguous", m[1])
	}
	return ones, nil
}

// routeLookup answers which interface an address leaves through and the prefix
// length of the route that answered.
type routeLookup func(addr string) (via string, prefix int, err error)

// halfVia is the interface a half of the address space leaves through: the one
// the first of its addresses not answered by a narrower route goes through.
func halfVia(addrs []string, lookup routeLookup) (string, error) {
	for _, addr := range addrs {
		via, prefix, err := lookup(addr)
		if err != nil {
			return "", err
		}
		if prefix <= narrowestHalfPiece {
			return via, nil
		}
	}
	return "", fmt.Errorf("route: every probe address of the half (%s) is answered by a route narrower than /%d", strings.Join(addrs, ", "), narrowestHalfPiece)
}

// lookup is the routeLookup over `route -n get`.
func (p routeProbe) lookup(addr string) (string, int, error) {
	out, errOut, err := p.route(context.Background(), "", "-n", "get", addr)
	if err != nil {
		return "", 0, fmt.Errorf("route -n get %s: %w: %s", addr, err, present.Line(strings.TrimSpace(errOut)))
	}
	via, err := parseRouteInterface(out)
	if err != nil {
		return "", 0, err
	}
	prefix, err := parseRoutePrefix(out)
	if err != nil {
		return "", 0, err
	}
	return via, prefix, nil
}

// routeSplit is the two halves of the address space leaving through different
// interfaces: part of the traffic is captured and part is not, or a teardown is
// half done.
type routeSplit struct{ A, B string }

func (e *routeSplit) Error() string {
	return fmt.Sprintf("route: the two halves of the address space go through %s and %s, not one interface", e.A, e.B)
}

// uses is whether one of the halves goes through iface.
func (e *routeSplit) uses(iface string) bool { return e.A == iface || e.B == iface }

// defaultVia is the interface the whole address space leaves through: the one
// both halves route to. Halves that disagree are a *routeSplit.
func defaultVia(lookup routeLookup) (string, error) {
	var via [2]string
	for i, addrs := range halfProbes {
		var err error
		if via[i], err = halfVia(addrs, lookup); err != nil {
			return "", err
		}
	}
	if via[0] != via[1] {
		return "", &routeSplit{A: via[0], B: via[1]}
	}
	return via[0], nil
}

func (p routeProbe) DefaultVia() (string, error) { return defaultVia(p.lookup) }

func (p routeProbe) Interfaces() ([]string, error) {
	out, errOut, err := p.ifconfig(context.Background(), "", "-l")
	if err != nil {
		return nil, fmt.Errorf("ifconfig -l: %w: %s", err, present.Line(strings.TrimSpace(errOut)))
	}
	return strings.Fields(out), nil
}

func (p routeProbe) Exists(iface string) bool {
	names, err := p.Interfaces()
	if err != nil {
		return false
	}
	for _, n := range names {
		if n == iface {
			return true
		}
	}
	return false
}

// CoreInfo is what VerifyCore's ownership rule needs about the core binary or
// one of the directories above it.
type CoreInfo struct {
	// Symlink is any reparse point on Windows: a junction redirects a path as
	// well as a link does.
	Regular, Symlink bool
	// OwnerUID is -1 when it cannot be read, which is never trusted.
	OwnerUID int
	Mode     fs.FileMode
	// SIDs is set by the Windows stats, and selects the rule that reads
	// OwnerSID and ACL instead of OwnerUID and the mode's permission bits.
	SIDs bool
	// OwnerSID is "" when it cannot be read, which is never trusted.
	OwnerSID string
	// ACL is every allowing entry of the DACL (privileged.HandleSecurity).
	ACL []privileged.DACLEntry
}

// Seams: a root-owned file under root-owned directories cannot be made without
// root, so a test describes them over files it can actually create and hash.
// statOpen describes the opened core (fstat, so what is checked is what is
// hashed); statPath describes a directory without following a symlink.
var (
	statOpen = fstatCore
	statPath = lstatCore
)

var hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// coreTrusted are the SIDs that may own the core, or a directory above it, and
// hold the right to change it: the machine, its administrators and the
// installer service, who already hold the machine. CREATOR OWNER is not among
// them: on an object that exists it stands for nobody, and one that names it
// is not one an installer made.
var coreTrusted = map[string]bool{
	privileged.SystemSID: true, privileged.AdminsSID: true, privileged.TrustedInstallerSID: true,
}

// dirReplaceRights are the rights on a directory above the core that let a
// holder put something else at the core's path: create a file in it (or plant
// a DLL beside the core), delete or rename what is in it or the directory
// itself, rewrite its DACL or owner, and the generic and maximum forms of
// those. Creating a subdirectory, and writing attributes or extended
// attributes, change no path that already exists, and the root of a Windows
// volume grants Authenticated Users the first.
const dirReplaceRights = 0x2 | 0x40 | // ADD_FILE, DELETE_CHILD
	0x10000 | 0x40000 | 0x80000 | // DELETE, WRITE_DAC, WRITE_OWNER
	0x01000000 | 0x02000000 | 0x10000000 | 0x40000000 // ACCESS_SYSTEM_SECURITY, MAXIMUM_ALLOWED, GENERIC_ALL, GENERIC_WRITE

// coreExecuteRights are the rights that let a holder run the core: FILE_EXECUTE
// and the generic and maximum forms that include it. The filter exempts the
// core by its image path, so whoever can run that file gets the exemption
// (review H2); the installer gives the core D:P(A;;GA;;;SY)(A;;GA;;;BA).
const coreExecuteRights = 0x20 | 0x02000000 | 0x10000000 | 0x20000000 // FILE_EXECUTE, MAXIMUM_ALLOWED, GENERIC_ALL, GENERIC_EXECUTE

// coreRunners may hold coreExecuteRights on the core: the service's own
// account and the administrators, who hold the machine anyway. Not
// TrustedInstaller: the installer never grants it, and it is a service SID
// any process started by that service runs as.
var coreRunners = map[string]bool{privileged.SystemSID: true, privileged.AdminsSID: true}

// systemOnly is rootOnly's Windows form: owned by SYSTEM, Administrators or
// TrustedInstaller, and no right to change it held by anyone else. On the core
// itself every write right counts, whatever the entry; on a directory, only
// the rights that could replace the path, and only the entries that apply to
// the directory itself (an inherit-only one reaches only what is made inside
// later, and the core's own descriptor is read on its own). On the core, only
// coreRunners may run it.
func systemOnly(path string, info CoreInfo) error {
	if !coreTrusted[info.OwnerSID] {
		return fmt.Errorf("core: %s is owned by %q, not SYSTEM, Administrators or TrustedInstaller", path, info.OwnerSID)
	}
	dir := info.Mode.IsDir()
	rights := uint32(privileged.WriteRights)
	if dir {
		rights = dirReplaceRights
	}
	for _, e := range info.ACL {
		if !dir && e.Mask&coreExecuteRights != 0 && !coreRunners[e.SID] {
			return fmt.Errorf("core: %s lets %q execute it (access mask %#x)", path, e.SID, e.Mask)
		}
		if dir && e.InheritOnly {
			continue
		}
		if e.Mask&rights != 0 && !coreTrusted[e.SID] {
			return fmt.Errorf("core: %s lets %q change it (access mask %#x)", path, e.SID, e.Mask)
		}
	}
	return nil
}

// rootOnly fails unless info is root's and writable by no one else.
func rootOnly(path string, info CoreInfo) error {
	if info.SIDs {
		return systemOnly(path, info)
	}
	if info.OwnerUID != 0 {
		return fmt.Errorf("core: %s is owned by uid %d, not root", path, info.OwnerUID)
	}
	if perm := info.Mode.Perm(); perm&0o022 != 0 {
		return fmt.Errorf("core: %s is writable by others (%#o)", path, perm)
	}
	return nil
}

// VerifyCore refuses a core binary a non-root user could have replaced, or one
// whose SHA-256 is not the pinned lowercase-hex digest. The core is root's to
// run, so this is the last gate before root runs it.
//
// The exec that follows is by path, so three things make the answer hold until
// then:
//   - every directory from the core's up to / is a real directory, root's,
//     writable by no one else, not sticky and with no ACL, so only root can
//     put anything else at the path between this check and the exec;
//   - the core itself carries no ACL either, which could grant the write its
//     mode denies;
//   - the core is opened without following a symlink, and the ownership rule is
//     read from that open file, so what is checked is what is hashed;
//   - Start calls this immediately before it starts the core.
func VerifyCore(path, digest string) error {
	if !hexDigest.MatchString(digest) {
		return errors.New("core: the pinned digest is not lowercase hex SHA-256")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("core: %s is not an absolute path", path)
	}
	path = filepath.Clean(path)
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if err := checkParent(dir); err != nil {
			return err
		}
		if err := aclCheck(dir); err != nil {
			return err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	f, err := openNoFollow(path)
	if err != nil {
		return fmt.Errorf("core: %w", err)
	}
	defer f.Close()
	info, err := statOpen(f)
	if err != nil {
		return fmt.Errorf("core: %w", err)
	}
	if !info.Regular {
		return fmt.Errorf("core: %s is not a regular file", path)
	}
	if err := rootOnly(path, info); err != nil {
		return err
	}
	if err := aclCheck(path); err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("core: reading %s: %w", path, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != digest {
		// The expected digest is shown in part only: enough to tell pins apart.
		return fmt.Errorf("core: %s has digest %s…, the pinned one is %s…", path, got[:12], digest[:12])
	}
	return nil
}

// aclEntry is one entry line `ls -le` prints under an entry that carries an
// ACL: " 0: group:everyone allow write".
var aclEntry = regexp.MustCompile(`^\s*\d+: `)

// checkACL refuses path when it carries an extended access control list. An
// ACL can grant a write, or the right to add a file to a directory, that the
// mode bits deny, so the ownership rule alone would pass an entry anyone could
// change.
//
// It is read with `/bin/ls -lde`, which reads the ACL through the system's
// own acl_get_file, and stays cgo-free. The alternative, getxattr on
// com.apple.system.Security, reads a private on-disk encoding through a
// protected attribute namespace, and would need golang.org/x/sys besides. ls
// marks an ACL with a + after the mode, but only when the entry has no
// extended attributes (which the @ takes the place of), so the entry lines -e
// prints under it are what is relied on, and a + as well. A listing that cannot
// be read, or that says nothing, is no evidence of no ACL: refused.
func checkACL(path string) error {
	if lsRun == nil {
		return fmt.Errorf("core: %w", errNoACLCheck)
	}
	out, errOut, err := lsRun(context.Background(), "", "-lde", path)
	if err != nil {
		return fmt.Errorf("core: reading the access control list of %s: %w: %s", path, err, present.Line(strings.TrimSpace(errOut)))
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	mode := strings.Fields(lines[0])
	if len(mode) == 0 {
		return fmt.Errorf("core: ls printed nothing for %s", path)
	}
	acl := strings.HasSuffix(mode[0], "+")
	for _, l := range lines[1:] {
		acl = acl || aclEntry.MatchString(l)
	}
	if acl {
		return fmt.Errorf("core: %s carries an access control list", path)
	}
	return nil
}

// errNoACLCheck is a platform with no way to read an ACL.
var errNoACLCheck = errors.New("access control lists cannot be read on this platform")

// checkParent refuses a directory above the core that anyone but root could
// change. A sticky directory is refused even when root's: its own mode is what
// lets others create in it.
func checkParent(dir string) error {
	info, err := statPath(dir)
	if err != nil {
		return fmt.Errorf("core: %w", err)
	}
	switch {
	case info.Symlink:
		return fmt.Errorf("core: %s is a symlink", dir)
	case !info.Mode.IsDir():
		return fmt.Errorf("core: %s is not a directory", dir)
	case info.Mode&fs.ModeSticky != 0:
		return fmt.Errorf("core: %s is a sticky directory", dir)
	}
	return rootOnly(dir, info)
}

// dnsFlusher empties macOS's resolver cache the way the system does it:
// dscacheutil -flushcache, then a HUP to mDNSResponder. The HUP is the part that
// matters: dscacheutil alone left a cached fake address in place (measured on
// macOS 27, Task 13). Both are tried and both failures reported.
func dnsFlusher(dscacheutil, killall Runner) func() error {
	return func() error {
		ctx := context.Background()
		_, e1, err1 := dscacheutil(ctx, "", "-flushcache")
		_, e2, err2 := killall(ctx, "", "-HUP", "mDNSResponder")
		var errs []error
		if err1 != nil {
			errs = append(errs, fmt.Errorf("dscacheutil -flushcache: %w: %s", err1, present.Line(strings.TrimSpace(e1))))
		}
		if err2 != nil {
			errs = append(errs, fmt.Errorf("killall -HUP mDNSResponder: %w: %s", err2, present.Line(strings.TrimSpace(e2))))
		}
		return errors.Join(errs...)
	}
}

// captureAddr is the capture's own IPv4 address, without its prefix.
var (
	captureAddr  = strings.SplitN(captureInet4, "/", 2)[0]
	captureAddr6 = strings.SplitN(captureInet6, "/", 2)[0]
)

var ifconfigMTU = regexp.MustCompile(`(?m)^\S+: .* mtu (\d+)`)

func (p routeProbe) IsCapture(iface string, wantV6 bool) bool {
	if !utunName.MatchString(iface) {
		return false
	}
	out, _, err := p.ifconfig(context.Background(), "", iface)
	if err != nil {
		return false
	}
	if m := ifconfigMTU.FindStringSubmatch(out); m == nil || m[1] != strconv.Itoa(captureMTU) {
		return false
	}
	v4, v6 := false, !wantV6
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch {
		case f[0] == "inet" && f[1] == captureAddr:
			v4 = true
		case f[0] == "inet6" && f[1] == captureAddr6:
			v6 = true
		}
	}
	return v4 && v6
}
