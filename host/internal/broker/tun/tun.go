package tun

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"noctis/internal/present"
	"noctis/internal/privileged"
)

// The defaults a ManagerConfig falls back to (§5): how long a recovered capture
// waits for its owner to come back, and how often a running one is checked.
const (
	DefaultGrace  = 60 * time.Second
	DefaultHealth = 2 * time.Second
)

// Package vars so tests can shorten them. routeSettle bounds the wait for the
// default route to leave a stopped capture's utun; routePoll is how often it is
// read meanwhile. (A dead core's output needs no settling time: a Capture sends
// Exited only once its output has reached the log.)
var (
	routeSettle = 3 * time.Second
	routePoll   = 50 * time.Millisecond
	// orphanWait bounds the wait for a swept core to be gone.
	orphanWait = 5 * time.Second
)

// errClosed is any change asked of a Manager after Shutdown.
var errClosed = errors.New("the broker is shutting down")

// ErrCaptureIfaceTaken is a capture start refused because an interface already
// holds the capture's name. That interface is not the start's: the rollback
// leaves routes alone (review C5).
var ErrCaptureIfaceTaken = errors.New("already exists")

// tunBuilt is whether mode 3 exists on this platform: it exists where its
// filter (pf on darwin, nftables on linux, WFP on windows) and capture core are
// built. A var so the refusal elsewhere is provable here.
var tunBuilt = runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows"

// randRead is the gateway credentials' entropy; a seam so a test can pin them.
var randRead = rand.Read

// credLen is the length of a generated gateway user and password.
const credLen = 32

// logTail is how many lines of the core's output a blocked error carries.
const logTail = 10

// ManagerConfig is what a Manager drives and how. StateDir, PF, NewCapture and
// GatewayGID are required; the rest have defaults.
type ManagerConfig struct {
	// StateDir is the broker's protected state directory; the journal lives
	// there.
	StateDir string
	PF       PF
	// NewCapture builds a fresh, unstarted Capture. A Capture runs once, so
	// every start and every retry asks for a new one.
	NewCapture func() Capture
	// Probe is the route probe the captures are built with. Teardown asks it
	// whether the default route has left the stopped capture's utun. Nil is the
	// real one.
	Probe      RouteProbe
	GatewayGID int
	// CaptureUID is the uid the capture core runs as; 0 on macOS. The orphan
	// sweep matches only processes of this uid.
	CaptureUID int
	// Now is the clock the grace window is judged by; nil is time.Now.
	Now func() time.Time
	// Grace is how long a capture recovered after a broker crash waits for its
	// session to come back; Health is the interval of the health check.
	Grace  time.Duration
	Health time.Duration
	// BootID reads the running kernel's boot identity (linux: /proc/sys/kernel/random/boot_id; macOS:
	// kern.bootsessionuuid). "" or nil means unknown, and then no takeover is ever allowed.
	BootID func() string
	// FreePort finds a free loopback port for the gateway; nil asks the kernel.
	FreePort func() (int, error)
	// Report receives what nobody is waiting on: why a capture was blocked, a
	// teardown left unfinished on an owner's EOF, a pf reference that could not
	// be given back. Nil discards it.
	Report func(error)
	// CaptureCore and CaptureDir are the core's path and the -D directory the
	// captures are built with. Recover sweeps any root process running that
	// core in that directory before it trusts the machine's state; empty skips
	// the sweep.
	CaptureCore string
	CaptureDir  string
	// PS lists processes for the sweep; nil is the real /bin/ps.
	PS Runner
	// KeepTracking loads the table that keeps connection tracking registered
	// (linux); nil does nothing (macOS). Without it, loading the filter makes the
	// kernel see open sessions mid-stream and the filter's final reject resets
	// them. A ruleset flush removes it with everything else, so it runs before
	// every load of the filter, not only at broker start. A failure is reported,
	// never fatal: it only widens that residual.
	KeepTracking func() error
	// FlushDNS empties the system resolver's cache; nil does nothing. It runs on
	// every start (fresh, retry, resume), once a teardown is done and when a
	// recovery clears a stray anchor, because the fake addresses the resolver
	// cached for one capture are dead in the next (and after the last), and a TTL
	// does not reliably expire them.
	FlushDNS func() error
	// Resolvers reads the system's resolver addresses, as root, when a capture
	// is configured (a start, a retry, a resume); nil routes none. They are
	// filtered (FilterResolvers) and routed into the capture, so a resolver on
	// the connected subnet is answered by its DNS hijack instead of being
	// blocked. A read that fails is reported and the capture goes ahead without.
	// A resolver that changes after the capture started is not seen until the
	// next retry or restart.
	Resolvers func() ([]netip.Addr, error)
	// PinGateway keeps the default gateway reachable for the gateway's direct
	// dials when it is also a routed resolver (see GatewayPin); nil does nothing.
	// It runs after a capture starts; the route it adds goes into the journal.
	PinGateway PinFunc
	// UnpinGateway removes the route a PinGateway added and checks that it went. It
	// runs wherever a capture ends, for the route the journal names, so a route a
	// crashed broker left is removed by the next one.
	UnpinGateway UnpinFunc
	// FindGatewayRoute reads, before a capture starts, the system's own route to the
	// default gateway that the capture is about to replace (see GatewayRoute); nil
	// reads none. RestoreGatewayRoute puts it back once the capture is gone.
	FindGatewayRoute    FindGatewayRouteFunc
	RestoreGatewayRoute RestoreGatewayRouteFunc
	// ReplyRule adds the policy rule a reverse-path filter needs to find the
	// capture's IPv6 replies (see NewReplyRule); nil does nothing (macOS). It
	// runs wherever PinGateway does, after the capture is up; a failure is
	// reported, never fatal: only IPv6 behind such a filter needs it. The
	// teardown's CleanRoutes removes it with the core's rules.
	ReplyRule func() error
	// FilterChanges, when set, reports that the system's firewall changed (on linux: nft monitor saw
	// one of our objects deleted). Every report makes the Manager check its filter. Nil reports nothing.
	FilterChanges func(stop <-chan struct{}) <-chan struct{}
	// FilterCheck is how often the Manager checks its filter without a report; 0 checks only on reports.
	FilterCheck time.Duration
	// WantDNS selects and snapshots a fresh override. Nil selects WantedDNSOverride.
	WantDNS func() (DNSOverride, error)
	// OverrideDNS points the system's DNS at the capture, and RestoreDNS puts it
	// back (see DNSOverrider); both nil leaves the system's DNS alone. The
	// override is journalled before it is written and removed on every path that
	// ends a capture; while the capture is blocked it stays, so lookups fail, not
	// leak. A failed apply is reported and the capture goes on; a failed restore
	// keeps the filter, like any other step of a teardown that did not finish.
	OverrideDNS DNSApplyFunc
	RestoreDNS  DNSRestoreFunc
	// CleanRoutes removes the policy rules a killed capture core left behind and
	// fails while any remain, which keeps the filter like any unfinished teardown
	// step. Nil: nothing to clean (macOS).
	CleanRoutes func() error
	// ClearCaptureDevice removes the adapter a killed capture core left (on
	// Windows its Wintun device, which outlives the core); nil: the kernel
	// takes the TUN with its process (darwin, linux). It runs wherever a
	// capture has ended and no core runs: in a teardown once the routes are
	// clean, and in a recovery that finds no record. A device that is
	// present is never removed. A failure is reported, never fatal: the
	// device holds no traffic, and the next start removes it before it
	// starts (or refuses, naming it).
	ClearCaptureDevice func() error
}

// Manager is mode 3's state machine in the broker: it raises the fail-closed
// filter before the capture, keeps it when the capture dies, tears down in
// order, and recovers what a crashed broker left (§2, §5).
//
// Two locks. op serialises everything that changes the machine and is held
// across pfctl and the capture's start and stop. mu guards only the published
// TUNInfo and its wake channel, and is never held across a system call, so a
// read or a watch is never stuck behind a slow pfctl.
type Manager struct {
	cfg ManagerConfig
	// The package's timings as they were when the Manager was made, so a
	// goroutine of this Manager never reads a var a test is changing.
	routeSettle, routePoll, orphanWait time.Duration

	op sync.Mutex
	// Held under op.
	j                  *Journal
	rec                *Record // the capture's record; nil when there is none
	scope              string  // the scope it serves; "" while recovering, until claimed
	cap                Capture // the running capture; nil while blocked or recovering
	quit               chan struct{}
	deadline           time.Time         // the grace end, while recovering
	grace              *time.Timer       // fires the restore at the grace end
	failed             bool              // a teardown did not finish; the filter is kept
	dnsWarn            string            // why the last override write failed, for the owner; "" when it worked
	filterPending      bool              // recovery has not yet loaded and verified the filter; nothing may start
	startupPending     bool              // recovery could not read the journal or flush a stray filter; nothing may start
	keepRoutes         bool              // the rollback under way is for a start refused over a taken name; no route is the capture's
	recoveryOwnerAlive func(string) bool // the startup recovery's owner check, for its retries
	orphan             error             // the sweep or a stray key's removal failed; nothing is trusted and the anchor stays
	closed             bool              // Shutdown ran: the machine is left for the next broker
	trace              func(Step)        // a test's view of each journalled step

	// The filter guard's goroutine; it takes op itself, so Shutdown stops it
	// by closing guardStop. Shutdown waits for guardDone, bounded, before it
	// takes op, so the watcher's nft monitor is gone when the broker exits.
	guardStop chan struct{}
	guardDone chan struct{}
	stopWait  time.Duration // guardStopWait as it was at NewManager, so a test's reset cannot race the goroutine
	guardOnce sync.Once
	guardLast string // the failure the guard reported last; held under op
	// loaded is the rule set last loaded, or last found in place by the guard;
	// "" when none is known. Held under op. It tells the guard a wanted set
	// that changed (on Windows, an internal Hyper-V switch came or went) from
	// a filter another program removed or altered.
	loaded string
	// loadedIface is the capture interface loaded was rendered for. When only
	// that changed (the capture went down or came up), the new set is this
	// Manager's own doing, not the machine's: the guard updates it quietly.
	loadedIface string

	mu   sync.Mutex
	info privileged.TUNInfo
	wake chan struct{}
}

// NewManager builds a Manager. It touches nothing: the journal is opened by
// Recover, which the broker runs before it serves, or by the first Start.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Grace <= 0 {
		cfg.Grace = DefaultGrace
	}
	if cfg.Health <= 0 {
		cfg.Health = DefaultHealth
	}
	if cfg.FreePort == nil {
		cfg.FreePort = freeLoopbackPort
	}
	if cfg.Probe == nil {
		cfg.Probe = NewRouteProbe()
	}
	if cfg.Report == nil {
		cfg.Report = func(error) {}
	}
	if cfg.PS == nil {
		cfg.PS = psRunner()
	}
	m := &Manager{
		cfg:      cfg,
		stopWait: guardStopWait, routeSettle: routeSettle, routePoll: routePoll, orphanWait: orphanWait,
		info: privileged.TUNInfo{Phase: privileged.PhaseOff}, wake: make(chan struct{}),
	}
	if cfg.FilterChanges != nil || cfg.FilterCheck > 0 {
		m.guardStop = make(chan struct{})
		m.guardDone = make(chan struct{})
		go m.guardFilter(m.guardStop)
	}
	return m
}

// stopGuard ends the filter guard; safe to call again, and a no-op without one.
func (m *Manager) stopGuard() {
	if m.guardStop == nil {
		return
	}
	m.guardOnce.Do(func() { close(m.guardStop) })
}

// State is the capture as it stands, gateway included.
func (m *Manager) State() privileged.TUNInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.info
}

// Watch waits until the generation passes since or the deadline comes, and
// reports the state either way. The generation is read and the wake channel
// taken under the lock that bumps the generation, so a change between the two
// cannot be missed.
func (m *Manager) Watch(since uint64, deadline time.Time) privileged.TUNInfo {
	m.mu.Lock()
	info, wake := m.info, m.wake
	m.mu.Unlock()
	if info.Gen > since {
		return info
	}
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case <-wake:
	case <-t.C:
	}
	return m.State()
}

// publish sets the published state at generation gen and wakes every watcher.
// Only an op holder publishes, so gen is always the next one.
//
// A generation published while a record exists is recorded in it, in memory
// and in the journal, so a restarted broker starts past it (Recover) and the
// generation a session last saw is never handed out again. It is written
// before anyone is woken, so what a watcher sees is already on disk, and
// outside mu, which is never held across a system call. A write that fails is
// reported, and costs only a watcher's wait after a restart.
func (m *Manager) publish(gen uint64, info privileged.TUNInfo) {
	if m.rec != nil && m.rec.Gen < gen {
		m.rec.Gen = gen
	}
	if m.j != nil {
		if err := m.j.Stamp(gen); err != nil {
			m.cfg.Report(fmt.Errorf("recording generation %d: %w", gen, err))
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info.Gen = gen
	m.info = info
	close(m.wake)
	m.wake = make(chan struct{})
}

// seedGen starts the generations past gen, a previous broker's last, without
// publishing anything.
func (m *Manager) seedGen(gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.info.Gen < gen {
		m.info.Gen = gen
	}
}

func (m *Manager) nextGen() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.info.Gen + 1
}

func (m *Manager) phase() privileged.TUNPhase { return m.State().Phase }

func (m *Manager) journal() (*Journal, error) {
	if m.j == nil {
		j, err := Open(m.cfg.StateDir)
		if err != nil {
			return nil, err
		}
		m.j = j
	}
	return m.j, nil
}

// advance journals r at step s. r takes the step even on an error: forward,
// the caller rolls back from it, and a rollback from one step further than was
// reached is the same teardown.
func (m *Manager) advance(r *Record, s Step) error {
	r.Phase = s
	if err := m.j.Advance(*r); err != nil {
		return fmt.Errorf("journal %s: %w", s, err)
	}
	if m.trace != nil {
		m.trace(s)
	}
	return nil
}

// Start raises the capture for one session, or answers a repeated start: the
// current TUNInfo while active, a retry while blocked, a resume while a
// recovered capture waits for this session. Any failure before active is rolled
// back before it is returned.
func (m *Manager) Start(scope, session string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	if !tunBuilt {
		return privileged.TUNInfo{}, privileged.ErrUnsupported
	}
	if err := spec.Validate(); err != nil {
		return privileged.TUNInfo{}, err
	}
	m.op.Lock()
	defer m.op.Unlock()
	if m.closed {
		return privileged.TUNInfo{}, errClosed
	}
	if m.filterPending {
		return privileged.TUNInfo{}, fmt.Errorf("%w: recovering the filter", privileged.ErrRestoreFailed)
	}
	if m.startupPending {
		return privileged.TUNInfo{}, fmt.Errorf("%w: the startup recovery has not finished", privileged.ErrRestoreFailed)
	}
	if m.orphan != nil {
		return privileged.TUNInfo{}, fmt.Errorf("%w: %v; run a recovery", privileged.ErrRestoreFailed, m.orphan)
	}
	if m.rec != nil {
		return m.again(scope, session, spec)
	}
	return m.fresh(scope, session, spec)
}

// bootID is the kernel's boot identity, "" when unknown.
func (m *Manager) bootID() string {
	if m.cfg.BootID == nil {
		return ""
	}
	return m.cfg.BootID()
}

// short is a session id's first 8 characters, for a report line.
func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// again is a start while a capture exists.
func (m *Manager) again(scope, session string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	if m.failed {
		return privileged.TUNInfo{}, fmt.Errorf("%w: the last capture was not torn down; stop it or run a recovery first",
			privileged.ErrRestoreFailed)
	}
	if m.rec.Session != session {
		// After a reboot the journalled session's CLI died with the machine and
		// cannot come back, so a new one takes the held capture at once, under
		// the same filter. Without a known restart, only the session that held
		// it may resume.
		recovering := m.phase() == privileged.PhaseRecovering
		if recovering && m.cfg.Now().Before(m.deadline) && m.rec.Boot != "" {
			if cur := m.bootID(); cur != "" && cur != m.rec.Boot {
				m.cfg.Report(fmt.Errorf("session %s took over the capture held for %s, which was running before the machine restarted",
					short(session), short(m.rec.Session)))
				m.rec.Session = session
				m.rec.Boot = cur
				m.scope = scope
				m.stopGrace()
				return m.resume(scope, spec)
			}
		}
		if recovering {
			remaining := m.deadline.Sub(m.cfg.Now()).Round(time.Second)
			return privileged.TUNInfo{}, fmt.Errorf("mode 3 is held for another session that was running when the privileged component restarted; the network is given back in %s if it does not return", remaining)
		}
		return privileged.TUNInfo{}, errors.New("mode 3 is in use by another session")
	}
	switch m.phase() {
	case privileged.PhaseActive:
		m.scope = scope
		return m.State(), nil
	case privileged.PhaseRecovering:
		if !m.cfg.Now().Before(m.deadline) {
			return privileged.TUNInfo{}, errors.New("the grace window for this session has ended; the capture is being restored")
		}
		// The session is back: the capture is its scope's from here, whatever
		// the resume comes to. A resume that fails leaves it blocked under an
		// owner who can retry or restore, and whose leaving restores it, as
		// for any capture lost while active; the grace end, which is for a
		// session that never came back, no longer applies.
		m.scope = scope
		m.stopGrace()
	}
	return m.resume(scope, spec)
}

// fresh raises a capture from nothing, in the order of §2: journal, filter,
// filter checked, capture, filter reloaded for the capture's utun, journal.
func (m *Manager) fresh(scope, session string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	if _, err := m.journal(); err != nil {
		return privileged.TUNInfo{}, err
	}
	gw, err := m.gateway(spec.Upstream)
	if err != nil {
		return privileged.TUNInfo{}, err
	}
	// The config is pure, so a spec it refuses is refused before anything is
	// journalled or touched.
	rs := m.resolvers(spec)
	cfg, err := CaptureConfigFor(captureGOOS, spec, gw, gw.Port, rs)
	if err != nil {
		return privileged.TUNInfo{}, err
	}
	// The owner's uid is not known here: Effects carries no peer. Recovery
	// keys on the session id, which is.
	rec := &Record{Session: session, Boot: m.bootID(), OwnerUID: -1, Upstream: spec.Upstream, Gateway: gw, GatewayPort: gw.Port, Spec: spec,
		Gen: m.nextGen()}
	m.noteGatewayRoute(rec, rs)
	// A record that may not be on disk is not acted on: nothing is touched.
	if err := m.advance(rec, Preparing); err != nil {
		return privileged.TUNInfo{}, err
	}
	m.publish(rec.Gen, privileged.TUNInfo{Phase: privileged.PhasePreparing})

	var c Capture
	fail := func(err error) (privileged.TUNInfo, error) {
		return privileged.TUNInfo{}, m.rollback(scope, rec, c, err)
	}
	token, err := m.cfg.PF.Enable()
	if err != nil {
		return fail(err)
	}
	rec.PFToken = token
	if err := m.advance(rec, FilterUp); err != nil {
		return fail(err)
	}
	// Loaded first with no utun rule: until the kernel names the capture's
	// interface, nothing but loopback, the gateway's gid and the link-local
	// protocols leaves.
	m.keepTracking()
	if err := m.loadAnchor("", spec.LANPolicy); err != nil {
		return fail(err)
	}
	if err := m.cfg.PF.Hooked(); err != nil {
		return fail(err)
	}
	if err := m.cfg.PF.KillStates("foreign"); err != nil {
		return fail(err)
	}
	c = m.cfg.NewCapture()
	iface, err := c.Start(cfg)
	if err != nil {
		if errors.Is(err, ErrCaptureIfaceTaken) {
			// The name resolves to another adapter, and the core never ran:
			// no route on it is the capture's, so the rollback deletes none.
			m.keepRoutes = true
			defer func() { m.keepRoutes = false }()
		}
		return fail(withLog(err, c))
	}
	// Known from here, so any teardown waits for the route to leave it.
	rec.Interface = iface
	m.pinGateway(rec, rs)
	m.addReplyRule()
	if rec.Pin != nil {
		// Journalled before anything else can fail, so a crash from here on, or a
		// rollback, knows the route is ours to remove.
		if err := m.advance(rec, FilterUp); err != nil {
			return fail(err)
		}
	}
	// One `-f -`: the anchor goes from the first ruleset to this one with
	// nothing in between, so the block is never lifted.
	if err := m.loadAnchor(iface, spec.LANPolicy); err != nil {
		return fail(err)
	}
	// Only now: the anchor passes the utun, so the capture can answer what the
	// system's resolver sends it.
	if err := m.overrideDNS(rec, FilterUp); err != nil {
		return fail(err)
	}
	if err := m.advance(rec, CaptureUp); err != nil {
		return fail(err)
	}
	gen := m.nextGen()
	rec.Gen = gen
	if err := m.advance(rec, Active); err != nil {
		return fail(err)
	}
	m.rec, m.scope, m.failed = rec, scope, false
	m.install(c)
	// Every start flushes, the first included: fake addresses a capture whose
	// teardown flush failed left behind are dead in this one. (The stall of the
	// first lookups once blamed on this HUP is mDNSResponder's own, after a DNS
	// configuration change followed by a HUP; starts with the flush measured 0.0 s.)
	m.flushDNS()
	m.publish(gen, privileged.TUNInfo{Interface: iface, Gateway: gw, Phase: privileged.PhaseActive, Warning: m.dnsWarn})
	return m.State(), nil
}

// resume starts a fresh capture under a filter that is already up: a retry
// after a block, or a recovered capture whose session came back. The journalled
// gateway is reused, so the session's core keeps dialling what it has. A
// failure leaves the capture blocked, the filter as it was.
func (m *Manager) resume(scope string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	// A core whose stop failed before is still held: it goes before another
	// one is started on the same gateway.
	if m.cap != nil {
		if err := m.cap.Stop(); err != nil {
			return privileged.TUNInfo{}, m.stayBlocked(fmt.Errorf("the last capture core has not stopped: %w", err))
		}
		m.cap = nil
	}
	rec := *m.rec
	rec.Spec, rec.Upstream = spec, spec.Upstream
	rs := m.resolvers(spec)
	cfg, err := CaptureConfigFor(captureGOOS, spec, rec.Gateway, rec.GatewayPort, rs)
	if err != nil {
		return privileged.TUNInfo{}, m.stayBlocked(err)
	}
	// A core that was killed leaves its routing rules behind; a new one must
	// not start on top of them.
	if err := m.cleanRoutes(); err != nil {
		return privileged.TUNInfo{}, m.stayBlocked(err)
	}
	// On another network by now there is another route to put back.
	if m.noteGatewayRoute(&rec, rs) {
		if err := m.advance(&rec, Blocked); err != nil {
			return privileged.TUNInfo{}, m.stayBlocked(err)
		}
		m.rec.GatewayRoute = rec.GatewayRoute
	}
	c := m.cfg.NewCapture()
	iface, err := c.Start(cfg)
	if err != nil {
		return privileged.TUNInfo{}, m.stayBlocked(withLog(err, c))
	}
	rec.Interface = iface
	// The pin of the capture before this one (a crashed broker's included) goes
	// first; the new one is in both records, so a later stop removes it whatever
	// happens to this resume.
	had := rec.Pin != nil
	m.pinGateway(&rec, rs)
	m.addReplyRule()
	m.rec.Pin, m.rec.StalePins = rec.Pin, rec.StalePins
	fail := func(err error) (privileged.TUNInfo, error) {
		if serr := c.Stop(); serr != nil {
			// Kept, with its utun, so a later restore stops it again and
			// waits for its route before anything is flushed.
			m.cap, m.rec.Interface = c, iface
			err = errors.Join(err, serr)
		}
		return privileged.TUNInfo{}, m.stayBlocked(err)
	}
	if had || rec.Pin != nil || len(rec.StalePins) > 0 {
		if err := m.advance(&rec, Blocked); err != nil {
			return fail(err)
		}
	}
	m.keepTracking()
	if err := m.loadAnchor(iface, spec.LANPolicy); err != nil {
		return fail(err)
	}
	// Still in force from before the block, as the journal says; written again so
	// a resume converges whatever happened to the entry meanwhile (a crashed
	// broker's, or one a failed apply never made).
	err = m.overrideDNS(&rec, Blocked)
	m.rec.DNS = rec.DNS
	if err != nil {
		return fail(err)
	}
	if err := m.advance(&rec, CaptureUp); err != nil {
		return fail(err)
	}
	gen := m.nextGen()
	rec.Gen = gen
	if err := m.advance(&rec, Active); err != nil {
		return fail(err)
	}
	*m.rec = rec
	m.scope = scope
	m.install(c)
	m.flushDNS()
	m.publish(gen, privileged.TUNInfo{Interface: iface, Gateway: rec.Gateway, Phase: privileged.PhaseActive, Warning: m.dnsWarn})
	return m.State(), nil
}

// stayBlocked is how a failed resume ends: the filter untouched and the phase
// blocked. The journal is already at blocked: a resume starts from nothing
// else, and its own steps were taken on a copy of the record.
func (m *Manager) stayBlocked(err error) error {
	if m.phase() != privileged.PhaseBlocked {
		m.publish(m.nextGen(), privileged.TUNInfo{Gateway: m.rec.Gateway, Phase: privileged.PhaseBlocked})
	}
	return err
}

// keepTracking puts the conntrack keeper back; a failure is only reported.
func (m *Manager) keepTracking() {
	if m.cfg.KeepTracking == nil {
		return
	}
	if err := m.cfg.KeepTracking(); err != nil {
		m.cfg.Report(fmt.Errorf("keeping connection tracking on failed: %w", err))
	}
}

// loadAnchor renders the anchor for iface ("" for none), loads it and checks
// what the filter read back.
func (m *Manager) loadAnchor(iface, lan string) error {
	rules, err := m.cfg.PF.Render(iface, m.cfg.GatewayGID, lan)
	if err != nil {
		return err
	}
	if err := m.cfg.PF.Load(Anchor, rules); err != nil {
		return err
	}
	m.loaded, m.loadedIface = rules, iface
	back, err := m.cfg.PF.Rules(Anchor)
	if err != nil {
		return err
	}
	return m.cfg.PF.Verify(rules, back)
}

// rollback undoes a start that failed before active. A rollback that cannot
// finish keeps the filter and reports a failed restore rather than a rolled
// back start: the machine is fail-closed, not put back.
func (m *Manager) rollback(scope string, rec *Record, c Capture, cause error) error {
	if err := m.teardown(rec, c); err != nil {
		m.rec, m.scope, m.failed = rec, scope, true
		m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseBlocked})
		return fmt.Errorf("%w: starting: %v; rolling back: %v", privileged.ErrRestoreFailed, cause, err)
	}
	m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseOff})
	return cause
}

// install makes c the running capture and supervises it.
func (m *Manager) install(c Capture) {
	m.cap = c
	m.quit = make(chan struct{})
	go m.supervise(c, m.quit)
}

// unwatch ends the supervision of the running capture, so its exit from here
// on is expected and never read as a crash.
func (m *Manager) unwatch() {
	if m.quit != nil {
		close(m.quit)
		m.quit = nil
	}
}

// supervise blocks the capture when its core exits or a health check fails. It
// never restarts it: a restart is the owner's Retry.
func (m *Manager) supervise(c Capture, quit chan struct{}) {
	t := time.NewTicker(m.cfg.Health)
	defer t.Stop()
	for {
		select {
		case <-quit:
			return
		case err := <-c.Exited():
			m.block(c, quit, fmt.Errorf("the capture core exited: %v", err), false)
			return
		case <-t.C:
			if err := c.Healthy(); err != nil {
				serr := c.Stop()
				if serr != nil {
					err = errors.Join(err, serr)
				}
				m.block(c, quit, err, serr != nil)
				return
			}
		}
	}
}

// block is a capture lost while active: the anchor stays exactly as loaded,
// the phase becomes blocked and the generation moves, so every session sees it.
// A capture whose stop failed is kept, so the next retry or restore stops it
// again first.
func (m *Manager) block(c Capture, quit chan struct{}, cause error, keep bool) {
	m.op.Lock()
	defer m.op.Unlock()
	if m.quit != quit {
		return // unwatched before the lock was ours: this exit was expected
	}
	m.unwatch()
	if !keep {
		m.cap = nil
	}
	m.cfg.Report(withLog(fmt.Errorf("mode 3 is blocked: %w", cause), c))
	gen := m.nextGen()
	m.rec.Gen = gen
	if err := m.advance(m.rec, Blocked); err != nil {
		m.cfg.Report(err)
	}
	m.publish(gen, privileged.TUNInfo{Gateway: m.rec.Gateway, Phase: privileged.PhaseBlocked})
}

// Stop tears the capture down for its scope. Nothing to stop is not an error.
// A teardown that cannot finish keeps the filter and wraps
// privileged.ErrRestoreFailed.
func (m *Manager) Stop(scope string) error {
	m.op.Lock()
	defer m.op.Unlock()
	if m.closed {
		return errClosed
	}
	if m.rec == nil {
		return nil
	}
	if m.scope != "" && m.scope != scope {
		return fmt.Errorf("the capture is held under scope %q, not %q", m.scope, scope)
	}
	return m.stop()
}

// OwnerGone is the owner's connection ending: an intentional restore. It acts
// only for the scope the capture serves; a recovered capture nobody has claimed
// yet is the grace timer's.
func (m *Manager) OwnerGone(scope string) {
	m.op.Lock()
	defer m.op.Unlock()
	// After Shutdown a connection's end is the broker going, not its owner:
	// the capture is left for the next broker's grace.
	if m.closed || m.rec == nil || m.scope != scope {
		return
	}
	if err := m.stop(); err != nil {
		m.cfg.Report(err)
	}
}

// RetryRestore finishes a teardown that failed before, for the recover op. It
// reports whether there was one to finish.
func (m *Manager) RetryRestore() (bool, error) {
	m.op.Lock()
	defer m.op.Unlock()
	if m.closed {
		return false, errClosed
	}
	if m.filterPending || m.startupPending {
		// The startup recovery could not load or verify the filter, read the
		// journal or flush a stray filter: it is run again whole, and only its
		// success lets the broker report ready.
		return true, m.recover(m.recoveryOwnerAlive)
	}
	if m.orphan != nil {
		// The sweep, or a stray key's removal, failed at start: the whole
		// recovery is run again.
		m.orphan = nil
		return true, m.recover(nil)
	}
	if !m.failed {
		return false, nil
	}
	return true, m.stop()
}

// Shutdown is the broker going away (§5 "broker crash, owner alive", done on
// purpose). The capture core is stopped, because launchd does not reap it: it
// runs in a process group of its own, outside the job's. The anchor and the
// journal are left exactly as they are, so the machine stays fail-closed and a
// restarted broker resumes the session within its grace. Nothing changes the
// machine through this Manager afterwards.
func (m *Manager) Shutdown() error {
	m.stopGuard()
	if m.guardDone != nil {
		timer := time.NewTimer(m.stopWait)
		select {
		case <-m.guardDone:
		case <-timer.C:
		}
		timer.Stop()
	}
	m.op.Lock()
	defer m.op.Unlock()
	m.closed = true
	m.stopGrace()
	m.unwatch()
	if m.cap == nil {
		return nil
	}
	if err := m.cap.Stop(); err != nil {
		return fmt.Errorf("stopping the capture core: %w", err)
	}
	m.cap = nil
	return nil
}

func (m *Manager) stop() error {
	m.stopGrace()
	if err := m.teardown(m.rec, m.cap); err != nil {
		m.failed = true
		if m.phase() != privileged.PhaseBlocked {
			m.publish(m.nextGen(), privileged.TUNInfo{Gateway: m.rec.Gateway, Phase: privileged.PhaseBlocked})
		}
		return fmt.Errorf("%w: %v", privileged.ErrRestoreFailed, err)
	}
	m.rec, m.scope, m.failed = nil, "", false
	m.flushDNS()
	m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseOff})
	return nil
}

// resolvers is the system's resolver list as this capture will route it.
func (m *Manager) resolvers(spec privileged.TUNSpec) []netip.Addr {
	if m.cfg.Resolvers == nil {
		return nil
	}
	rs, err := m.cfg.Resolvers()
	if err != nil {
		m.cfg.Report(fmt.Errorf("the system's resolvers were not read, so none is routed into the capture: %w", err))
		return nil
	}
	return FilterResolvers(rs, spec)
}

func (m *Manager) addReplyRule() {
	if m.cfg.ReplyRule == nil {
		return
	}
	if err := m.cfg.ReplyRule(); err != nil {
		m.cfg.Report(fmt.Errorf("the IPv6 reply rule was not added; a reverse-path filter may drop IPv6 through the capture: %w", err))
	}
}

// pinGateway removes the pin rec carries and pins again for rs, leaving the new
// route, if one was added, in rec. A failure is reported and the capture goes on
// (without the pin, direct dials through a gateway that is also the resolver fail,
// closed).
func (m *Manager) pinGateway(rec *Record, rs []netip.Addr) {
	m.unpinGateway(rec)
	if m.cfg.PinGateway == nil {
		return
	}
	p, err := m.cfg.PinGateway(rs)
	switch {
	case err != nil && p != nil:
		m.cfg.Report(fmt.Errorf("the pin of the default gateway is not confirmed: %w", err))
	case err != nil:
		m.cfg.Report(fmt.Errorf("the default gateway was not pinned to its interface: %w", err))
	}
	// A route that came with an error is there, or may be, and goes into the
	// journal too: every path that ends the capture removes what is named there.
	rec.Pin = p
}

// unpinGateway removes the scoped routes rec names, the pin and any an earlier
// failure left in StalePins. A route that will not go is reported, with the
// command that removes it, and stays in StalePins for the next try, but is not
// held: it only shortens the path to one address (ADR 0005), which is not worth
// keeping the machine blocked for.
func (m *Manager) unpinGateway(rec *Record) {
	routes := rec.StalePins
	if rec.Pin != nil {
		routes = append(append([]ScopedRoute(nil), routes...), *rec.Pin)
	}
	rec.Pin, rec.StalePins = nil, nil
	if m.cfg.UnpinGateway == nil {
		return
	}
	for _, p := range routes {
		if err := m.cfg.UnpinGateway(p); err != nil {
			m.cfg.Report(fmt.Errorf("the scoped route for %s on %s was not removed (route -n delete -net %s/32 -ifscope %s removes it): %w",
				p.Address, p.Interface, p.Address, p.Interface, err))
			// Kept in the record: the next teardown or recovery tries again.
			rec.StalePins = append(rec.StalePins, p)
		}
	}
}

// noteGatewayRoute puts the system's route to the default gateway into rec before a
// capture that routes rs replaces it, and says whether rec changed. A route that is
// not there now leaves the record as it was: the capture before this one may have
// replaced it. A failure is reported and the capture goes on.
func (m *Manager) noteGatewayRoute(rec *Record, rs []netip.Addr) bool {
	if m.cfg.FindGatewayRoute == nil {
		return false
	}
	r, err := m.cfg.FindGatewayRoute(rs)
	if err != nil {
		m.cfg.Report(fmt.Errorf("the system's route to the default gateway was not read and will not be put back after the capture: %w", err))
	}
	if r == nil || rec.GatewayRoute != nil && *rec.GatewayRoute == *r {
		return false
	}
	rec.GatewayRoute = r
	return true
}

// restoreGatewayRoute puts the system's route to the default gateway back once the
// capture's own is gone. A route that will not go back is reported, with the command
// that adds it, but does not hold the machine: on most networks the subnet's route
// covers for it.
func (m *Manager) restoreGatewayRoute(rec *Record) {
	if rec.GatewayRoute == nil || m.cfg.RestoreGatewayRoute == nil {
		return
	}
	r := *rec.GatewayRoute
	if err := m.cfg.RestoreGatewayRoute(r); err != nil {
		m.cfg.Report(fmt.Errorf("the system's route to the default gateway %s was not put back (route -n add -net %s/32 -interface %s -cloning adds it): %w",
			r.Address, r.Address, r.Interface, err))
	}
}

// Without a journal only the fixed scutil key can be safely restored.
func (m *Manager) wantedDNS() *DNSOverride {
	if m.cfg.OverrideDNS == nil || overrideGOOS != "darwin" {
		return nil
	}
	o := WantedDNSOverride()
	return &o
}

// overrideDNS journals the override and then writes it. An error is the
// journal's, which fails the step: nothing is written that a recovery could not
// find. A write that fails is reported and the capture goes on, with the system's
// DNS as it was (a DHCP-only network then has no name resolution under mode 3,
// closed, not open).
func (m *Manager) overrideDNS(rec *Record, at Step) error {
	m.dnsWarn = ""
	if rec.DNS != nil {
		if err := checkOverride(*rec.DNS); err != nil {
			return err
		}
	}
	if m.cfg.OverrideDNS == nil {
		return nil
	}
	if rec.DNS == nil {
		o := WantedDNSOverride()
		var err error
		if m.cfg.WantDNS != nil {
			o, err = m.cfg.WantDNS()
		}
		if errors.Is(err, ErrNoDNSOverride) {
			// Its DNS already reaches the capture: nothing to write, say or journal.
			return nil
		}
		if err == nil {
			err = checkOverride(o)
		}
		if err != nil {
			m.reportDNSError(err)
			return nil
		}
		rec.DNS = &o
		if err := m.advance(rec, at); err != nil {
			// Apply has not run. Teardown has no DNS change to undo.
			rec.DNS = nil
			return err
		}
	}
	if err := m.cfg.OverrideDNS(*rec.DNS); err != nil {
		m.reportDNSError(err)
	}
	return nil
}

func (m *Manager) reportDNSError(err error) {
	m.cfg.Report(fmt.Errorf("the system's DNS was not pointed at the capture: %w", err))
	m.dnsWarn = dnsWarning(err)
}

// dnsWarning is the owner's one line for a failed apply: the broker's own
// sentence and the cause, sanitised and cut, since the cause is scutil's output.
func dnsWarning(err error) string {
	const max = 200
	cause := []rune(present.Line(err.Error()))
	if len(cause) > max {
		cause = append(cause[:max], '…')
	}
	return "The system's DNS was not pointed at the capture, so lookups by name fail while it holds: " + string(cause)
}

// restoreDNS removes the override rec names. An error keeps rec.DNS, so the next
// teardown or recovery tries again, and stops the teardown with the filter loaded.
func (m *Manager) restoreDNS(rec *Record) error {
	if rec.DNS == nil || m.cfg.RestoreDNS == nil {
		return nil
	}
	if err := checkOverride(*rec.DNS); err != nil {
		return err
	}
	if err := m.cfg.RestoreDNS(*rec.DNS); err != nil {
		return fmt.Errorf("restoring the system's DNS: %w", err)
	}
	rec.DNS = nil
	return nil
}

// flushDNS empties the system resolver's cache. A failure is reported and
// nothing more: the cache is a convenience, the filter is the guarantee.
func (m *Manager) flushDNS() {
	if m.cfg.FlushDNS == nil {
		return
	}
	if err := m.cfg.FlushDNS(); err != nil {
		m.cfg.Report(fmt.Errorf("the system resolver's cache was not flushed: %w", err))
	}
}

func (m *Manager) stopGrace() {
	if m.grace != nil {
		m.grace.Stop()
		m.grace = nil
	}
}

// teardownAt is how far a record's phase says teardown has got.
var teardownAt = map[Step]int{Stopping: 1, CaptureDown: 2, FilterDown: 3, Done: 4}

// teardown is §2's stop order from wherever rec stands: journal stopping,
// stop the capture and see the default route leave its utun, flush the
// anchor, give pf's enable reference back, done.
//
// A step that fails stops the teardown with the filter still loaded, which is
// fail-closed. The journal does not: a step it could not record is still
// carried out, because a record behind what was done only makes a recovery
// redo teardown that is idempotent. The enable reference is the exception the
// design allows: one that cannot be given back leaves pf enabled with an empty
// anchor, which is benign, so it is reported and the teardown completes.
func (m *Manager) teardown(rec *Record, c Capture) error {
	at := teardownAt[rec.Phase]
	var jerr []error
	note := func(s Step) {
		if err := m.advance(rec, s); err != nil {
			jerr = append(jerr, err)
		}
	}
	if at < 1 {
		note(Stopping)
	}
	if at < 2 {
		m.unwatch()
		if c != nil {
			if err := c.Stop(); err != nil {
				// Held, so a later restore stops it again before it flushes.
				m.cap = c
				return fmt.Errorf("stopping the capture: %w", err)
			}
		}
		m.cap = nil
		m.unpinGateway(rec)
		if err := m.cleanRoutes(); err != nil {
			return err
		}
		if err := m.routeLeft(rec.Interface); err != nil {
			return err
		}
		m.restoreGatewayRoute(rec)
		m.clearCaptureDevice()
		// The capture is gone and the filter still holds: the system's DNS goes
		// back before the anchor is flushed, never after, so no lookup runs
		// against a dead capture with the filter open.
		if err := m.restoreDNS(rec); err != nil {
			return err
		}
		note(CaptureDown)
	} else {
		// A retry that starts past the capture's end: a route whose removal
		// failed before is tried again (the capture is down, so it is safe), and
		// so is an override whose removal failed.
		m.unpinGateway(rec)
		if err := m.cleanRoutes(); err != nil {
			return err
		}
		m.restoreGatewayRoute(rec)
		m.clearCaptureDevice()
		if err := m.restoreDNS(rec); err != nil {
			return err
		}
	}
	if at < 3 {
		if err := m.cfg.PF.Flush(Anchor); err != nil {
			return fmt.Errorf("flushing the anchor: %w", err)
		}
		note(FilterDown)
	}
	if at < 4 {
		if rec.PFToken != "" {
			if err := m.cfg.PF.Release(rec.PFToken); err != nil {
				m.cfg.Report(fmt.Errorf("pf's enable reference was not given back: %w", err))
			}
		}
		note(Done)
	}
	if err := m.j.Clear(); err != nil {
		jerr = append(jerr, err)
	}
	if len(jerr) > 0 {
		m.cfg.Report(errors.Join(jerr...))
	}
	return nil
}

// cleanRoutes removes the routing rules the capture core left; an error stops the
// teardown with the filter loaded.
func (m *Manager) cleanRoutes() error {
	if m.cfg.CleanRoutes == nil || m.keepRoutes {
		return nil
	}
	if err := m.cfg.CleanRoutes(); err != nil {
		return fmt.Errorf("removing the capture's routing rules: %w", err)
	}
	return nil
}

// clearCaptureDevice removes the adapter a killed core left, and reports what
// it could not remove; a present one is only reported (ClearCaptureDevice).
func (m *Manager) clearCaptureDevice() {
	if m.cfg.ClearCaptureDevice == nil {
		return
	}
	if err := m.cfg.ClearCaptureDevice(); err != nil {
		m.cfg.Report(fmt.Errorf("the capture's adapter was not removed: %w", err))
	}
}

// routeLeft waits for the default route to stop naming iface. A route that
// cannot be read is no route through the capture: a machine with no network
// has none, and must still be restorable.
func (m *Manager) routeLeft(iface string) error {
	deadline := time.Now().Add(m.routeSettle)
	for {
		via, err := m.cfg.Probe.DefaultVia()
		// Halves that still disagree, one of them through iface, are a teardown
		// not finished: only a route nothing reads, or one that no longer names
		// iface at all, is gone.
		var split *routeSplit
		if errors.As(err, &split) && split.uses(iface) {
			via, err = iface, nil
		}
		if err != nil || iface == "" || via != iface {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the default route still goes through %s", iface)
		}
		time.Sleep(m.routePoll)
	}
}

// Recover is the broker's start (§5). First every capture core a previous
// broker left running is killed: nothing else is trusted while one lives,
// since it still holds a utun, the route and the gateway port. Then a journal
// that cannot be read is flushed past and set aside; no record means no
// session, so a stray anchor is flushed; an active record waits Grace for its
// session; a teardown in progress is finished. ownerAlive, when given, can rule
// out the wait for a session it knows is gone; nil waits.
func (m *Manager) Recover(ownerAlive func(session string) bool) error {
	if !tunBuilt {
		return nil
	}
	m.op.Lock()
	defer m.op.Unlock()
	return m.recover(ownerAlive)
}

// recover runs the startup recovery once. A filter that could not be loaded
// or shown to be evaluated leaves filterPending set (review H8), and a journal
// that could not be read or a stray filter that could not be flushed leaves
// startupPending set (review C6): the retry loop then runs the whole recovery
// again with the same owner check, Start refuses, and readiness waits until
// the recovery has finished.
func (m *Manager) recover(ownerAlive func(string) bool) error {
	err := m.recoverOnce(ownerAlive)
	if err == nil {
		m.filterPending, m.startupPending, m.recoveryOwnerAlive, m.orphan = false, false, nil, nil
	} else if m.filterPending || m.startupPending {
		m.recoveryOwnerAlive = ownerAlive
	}
	m.showPending()
	return err
}

// showPending puts whether the startup recovery is still pending into the
// published state, which a status read, a watch, the installer's readiness
// and a drain see (review F6 4). A recovery that published nothing (an
// unreadable journal, a stray filter not flushed) would otherwise read as an
// idle off while the filter may hold the network: it is shown recovering. One
// that published blocked keeps its phase. Run under op.
func (m *Manager) showPending() {
	pending := m.filterPending || m.startupPending || m.orphan != nil
	info := m.State()
	if info.Pending == pending {
		return
	}
	info.Pending = pending
	if pending && (info.Phase == "" || info.Phase == privileged.PhaseOff) {
		info = privileged.TUNInfo{Phase: privileged.PhaseRecovering, Pending: true}
	}
	m.publish(m.nextGen(), info)
}

func (m *Manager) recoverOnce(ownerAlive func(string) bool) error {
	if err := m.sweep(); err != nil {
		// A core that will not die may still route through its utun: the
		// filter is the only guard left, so nothing is flushed.
		m.orphan = err
		m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseBlocked})
		return fmt.Errorf("%w: %v", privileged.ErrRestoreFailed, err)
	}
	// Until the record is in hand (or there is none and the stray filter is
	// gone), a failure leaves the recovery for the retry to run again.
	pending := func(err error) error {
		m.startupPending = true
		return err
	}
	rec, err := Load(m.cfg.StateDir)
	corrupt := errors.Is(err, ErrCorrupt)
	if err != nil && !corrupt {
		// Unreadable is not corrupt: what is on disk may be a live capture's,
		// so the anchor is kept and nothing starts until it can be read. A
		// transient failure (a sharing violation) is retried; a record this
		// broker will not trust waits for an administrator, as no retry can
		// change it.
		m.startupPending = !errors.Is(err, ErrUntrusted)
		return fmt.Errorf("tun journal: %w", err)
	}
	var flushErr error
	if rec == nil {
		// The override's key is the broker's own: with no record to name it (a
		// journal that was lost or corrupt), it is removed all the same, and
		// before the anchor goes, as in every teardown: with the filter lifted
		// and the key in place, lookups would leave en0 in clear text for an
		// address nothing answers. A removal that fails keeps the anchor and fails
		// the recovery, in a state a recover op retries from the start.
		if err := m.restoreDNS(&Record{DNS: m.wantedDNS()}); err != nil {
			m.orphan = err
			m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseBlocked})
			return fmt.Errorf("%w: %v", privileged.ErrRestoreFailed, err)
		}
		// The sweep left no core running, so an adapter a killed one left is
		// nobody's.
		m.clearCaptureDevice()
		// No session is active, so whatever is in the anchor is a crash's
		// leftover. There is no token to give back: a lost one is benign.
		if err := m.cfg.PF.Flush(Anchor); err != nil {
			flushErr = fmt.Errorf("flushing a leftover anchor: %w", err)
		} else {
			// A capture that died with no record may have handed out fake
			// addresses the resolver still caches.
			m.flushDNS()
		}
	}
	if corrupt {
		path, qerr := Quarantine(m.cfg.StateDir)
		if path == "" {
			return pending(errors.Join(err, qerr, flushErr))
		}
		m.cfg.Report(fmt.Errorf("%w; it was set aside as %s", err, path))
		if qerr != nil {
			m.cfg.Report(qerr)
		}
	}
	if _, err := m.journal(); err != nil {
		return pending(errors.Join(err, flushErr))
	}
	if rec == nil {
		if flushErr != nil {
			return pending(flushErr)
		}
		// A recovery run again after a failed sweep had published blocked.
		if m.phase() != privileged.PhaseOff {
			m.publish(m.nextGen(), privileged.TUNInfo{Phase: privileged.PhaseOff})
		}
		return nil
	}
	// From here a failure is the filter's (filterPending) or the teardown's
	// (failed), each with its own retry.
	m.startupPending = false
	m.rec = rec
	m.seedGen(rec.Gen)
	switch rec.Phase {
	case Active, CaptureUp, Blocked:
		return m.awaitOwner(ownerAlive)
	case Stopping, CaptureDown:
		// The filter a failed teardown kept is gone after a reboot; it is up
		// again before the teardown goes on, which flushes it as its last step.
		if err := m.reloadFilter(); err != nil {
			return err
		}
	}
	return m.stop()
}

// awaitOwner holds a recovered capture for its session. The core died with the
// old broker, so the journal is brought to blocked, which is the truth now, and
// from which a resume is a legal capture-up. A capture-up record passes through
// active on the way; a crash between the two reads the same to a recovery.
func (m *Manager) awaitOwner(ownerAlive func(string) bool) error {
	// After a reboot the kernel holds no table, and the broker must not report
	// ready with the network open: the filter goes up first, before the journal
	// moves. A failure keeps the record for the caller's retry.
	if err := m.reloadFilter(); err != nil {
		return err
	}
	if m.rec.Phase == CaptureUp {
		if err := m.advance(m.rec, Active); err != nil {
			m.cfg.Report(err)
		}
	}
	if m.rec.Phase == Active {
		if err := m.advance(m.rec, Blocked); err != nil {
			m.cfg.Report(err)
		}
	}
	if ownerAlive != nil && !ownerAlive(m.rec.Session) {
		return m.stop()
	}
	m.deadline = m.cfg.Now().Add(m.cfg.Grace)
	m.grace = time.AfterFunc(m.cfg.Grace, m.graceEnd)
	m.publish(m.nextGen(), privileged.TUNInfo{Gateway: m.rec.Gateway, Phase: privileged.PhaseRecovering})
	m.cfg.Report(fmt.Errorf("a session was running when the broker last stopped; the filter is up and holds the network for %s while it comes back", m.cfg.Grace))
	return nil
}

// renewToken takes a fresh enable reference and gives the journalled one back.
// After a reboot pf is off and the journalled reference died with the kernel,
// so pf is switched on again; after a mere broker crash the old reference is
// live and is given back, so a later stop still leaves pf as it found it.
func (m *Manager) renewToken() error {
	token, err := m.cfg.PF.Enable()
	if err != nil {
		return err
	}
	old := m.rec.PFToken
	if token == old {
		return nil
	}
	m.rec.PFToken = token
	if err := m.advance(m.rec, m.rec.Phase); err != nil {
		// Not journalled, so not ours to keep: a stop would release the old one.
		m.rec.PFToken = old
		if rerr := m.cfg.PF.Release(token); rerr != nil {
			m.cfg.Report(fmt.Errorf("pf's enable reference was not given back: %w", rerr))
		}
		return err
	}
	if old != "" {
		// After a reboot pfctl refuses a reference from the last boot; that
		// refusal is expected and says nothing.
		_ = m.cfg.PF.Release(old)
	}
	return nil
}

// reloadFilter loads the filter for the recovered record with no capture
// interface: none runs now, and a utun from before a reboot may not exist.
// After a mere broker crash it loads the same rules again, which is harmless.
// It also switches pf on with a fresh reference (see renewToken) and checks
// that the anchor is evaluated.
func (m *Manager) reloadFilter() error {
	// A retry can run long after the broker's own load, past a flush that took
	// the keeper with the table.
	m.keepTracking()
	blocked := func(what string, err error) error {
		m.filterPending = true
		m.publish(m.nextGen(), privileged.TUNInfo{Gateway: m.rec.Gateway, Phase: privileged.PhaseBlocked})
		return fmt.Errorf("%w: %s: %v", privileged.ErrRestoreFailed, what, err)
	}
	if err := m.renewToken(); err != nil {
		return blocked("switching the filter on", err)
	}
	if err := m.loadAnchor("", m.rec.Spec.LANPolicy); err != nil {
		return blocked("loading the filter", err)
	}
	// At boot the broker can run before the system loads pf's main ruleset; an
	// anchor nothing evaluates is no filter, and the retry tries again.
	if err := m.cfg.PF.Hooked(); err != nil {
		return blocked("the filter is not evaluated", err)
	}
	m.filterPending = false
	return nil
}

// graceEnd restores a recovered capture whose session did not come back.
func (m *Manager) graceEnd() {
	m.op.Lock()
	defer m.op.Unlock()
	if m.grace == nil {
		return // claimed, or stopped, before the timer got the lock
	}
	m.grace = nil
	if err := m.stop(); err != nil {
		m.cfg.Report(err)
		return
	}
	m.cfg.Report(errors.New("no session came back within the grace window; the network is given back"))
}

// gateway mints the gateway's port and credentials for a new session. They
// must never be the upstream's: the capture would then be dialling itself.
func (m *Manager) gateway(up privileged.Upstream) (privileged.Upstream, error) {
	port, err := m.cfg.FreePort()
	if err != nil {
		return privileged.Upstream{}, fmt.Errorf("finding a gateway port: %w", err)
	}
	user, err := credential()
	if err != nil {
		return privileged.Upstream{}, err
	}
	pass, err := credential()
	if err != nil {
		return privileged.Upstream{}, err
	}
	gw := privileged.Upstream{Port: port, User: user, Pass: pass}
	if port == up.Port || user == up.User || pass == up.Pass {
		return privileged.Upstream{}, errors.New("the gateway would share the upstream's port or credentials")
	}
	return gw, gw.Validate()
}

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// credential is credLen random letters and digits, drawn without modulo bias.
func credential() (string, error) {
	out := make([]byte, 0, credLen)
	buf := make([]byte, 2*credLen)
	limit := byte(256 - 256%len(alphabet))
	for len(out) < credLen {
		if _, err := randRead(buf); err != nil {
			return "", fmt.Errorf("gateway credentials: %w", err)
		}
		for _, b := range buf {
			if b < limit && len(out) < credLen {
				out = append(out, alphabet[int(b)%len(alphabet)])
			}
		}
	}
	return string(out), nil
}

// freeLoopbackPort asks the kernel for a free loopback port. The listener is
// closed at once; the capture core binds the port moments later.
func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// withLog adds the tail of the core's output to err, for a person to read.
func withLog(err error, c Capture) error {
	lines := strings.Split(c.Log(), "\n")
	if len(lines) > logTail {
		lines = lines[len(lines)-logTail:]
	}
	tail := strings.TrimSpace(strings.Join(lines, "\n"))
	if tail == "" {
		return err
	}
	return fmt.Errorf("%w\ncapture core output:\n%s", err, tail)
}

// sweep kills every capture core a previous broker left running and waits for
// each to be gone. launchd does not reap the core with the broker's job: the
// core has a process group of its own (Setpgid, so a stop reaches what it
// spawns), and launchd kills only the job's group.
func (m *Manager) sweep() error {
	if m.cfg.CaptureCore == "" || m.cfg.PS == nil {
		return nil
	}
	out, errOut, err := m.cfg.PS(context.Background(), "", psArgs...)
	if err != nil {
		return fmt.Errorf("listing processes to find a left-over capture core: %w: %s",
			err, present.Line(strings.TrimSpace(errOut)))
	}
	pids, err := orphansIn(out, m.cfg.CaptureCore, m.cfg.CaptureDir, m.cfg.CaptureUID)
	if err != nil {
		return fmt.Errorf("reading the process list to find a left-over capture core: %w", err)
	}
	for _, pid := range pids {
		killPid(pid)
	}
	deadline := time.Now().Add(m.orphanWait)
	for _, pid := range pids {
		for pidAlive(pid) {
			if time.Now().After(deadline) {
				return fmt.Errorf("a left-over capture core (pid %d) is still running after SIGKILL", pid)
			}
			time.Sleep(m.routePoll)
		}
	}
	if len(pids) > 0 {
		m.cfg.Report(fmt.Errorf("killed %d left-over capture core(s): %v", len(pids), pids))
	}
	return nil
}

// The sweep's process list is per OS: psArgs are the arguments PS is run with
// and orphansIn reads what it prints. darwin and linux run ps with unixPSArgs
// and read it with psOrphans; Windows' PS takes no arguments and prints a JSON
// list of processes (orphansFromJSON).
var unixPSArgs = []string{"-axww", "-o", "pid=,uid=,command="}

// psOrphans is orphans as the sweep's reader: ps's text cannot fail to parse,
// a line it cannot read is just not a core.
func psOrphans(psOut, core, dir string, uid int) ([]int, error) {
	return orphans(psOut, core, dir, uid), nil
}

// orphans reads `ps -axww -o pid=,uid=,command=` and returns the processes
// of the capture core's uid whose command is core, whatever spaces its path holds, and whose
// arguments carry -D dir exactly. A user's process, or the core run for
// another directory, is never matched.
func orphans(psOut, core, dir string, uid int) []int {
	var pids []int
	for _, line := range strings.Split(psOut, "\n") {
		pidField, rest := cutField(line)
		uidField, cmd := cutField(rest)
		pid, err := strconv.Atoi(pidField)
		if err != nil || pid <= 1 || uidField != strconv.Itoa(uid) {
			continue
		}
		if cmd != core && !strings.HasPrefix(cmd, core+" ") {
			continue
		}
		if !strings.Contains(cmd+" ", " -D "+dir+" ") {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

// cutField splits off the first space-separated field.
func cutField(s string) (field, rest string) {
	s = strings.TrimLeft(s, " \t")
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], strings.TrimLeft(s[i:], " \t")
	}
	return s, ""
}
