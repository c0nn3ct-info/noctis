package tun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// events is one ordered log the fake filter, the fake capture and the journal
// trace all write to, so a test reads the order across all three.
type events struct {
	mu  sync.Mutex
	l   []string
	cfg string
}

func (e *events) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.l = append(e.l, s)
}

func (e *events) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.l...)
}

func (e *events) setConfig(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = s
}

// lastConfig is the config the latest capture was started with.
func (r *rig) lastConfig() string {
	r.ev.mu.Lock()
	defer r.ev.mu.Unlock()
	return r.ev.cfg
}

// since is what was logged after the first n events.
func (e *events) since(n int) []string { return e.list()[n:] }

func (e *events) has(s string) bool {
	for _, x := range e.list() {
		if x == s {
			return true
		}
	}
	return false
}

// fakePF holds one anchor's rules, as the kernel would, and fails a method
// named in fail. Load is named "load" for every load, or "load<n>" for the nth.
type fakePF struct {
	ev     *events
	mu     sync.Mutex
	rules  string
	loads  int
	fail   map[string]error
	back   *string // when set, what Rules reads back instead of the rules
	tokens int
	token  string // what Enable returns; "" means "1234"
	off    bool   // Enabled reports pf off
	// note, when set, is a comment line Render adds, so a test can change
	// the wanted set the way a new network interface does on Windows; exact
	// makes Verify compare the texts whole, as the WFP filter's does.
	note  string
	exact bool
}

func (p *fakePF) err(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fail[name]
}

func (p *fakePF) set(name string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail == nil {
		p.fail = map[string]error{}
	}
	p.fail[name] = err
}

var utunRule = regexp.MustCompile(`on (utun[0-9]+) all`)

// utunOf names the utun a ruleset passes, or "none".
func utunOf(rules string) string {
	if m := utunRule.FindStringSubmatch(rules); m != nil {
		return m[1]
	}
	return "none"
}

func (p *fakePF) loaded() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rules
}

func (p *fakePF) Render(iface string, gatewayGID int, lan string) (string, error) {
	rules, err := RenderAnchor(iface, gatewayGID, lan)
	p.mu.Lock()
	note := p.note
	p.mu.Unlock()
	if err == nil && note != "" {
		rules = "# " + note + "\n" + rules
	}
	return rules, err
}

func (p *fakePF) Verify(rendered, readBack string) error {
	p.mu.Lock()
	exact := p.exact
	p.mu.Unlock()
	if exact && rendered != readBack {
		return errors.New("fake: the read-back is not the rendered set")
	}
	return VerifyLoaded(rendered, readBack)
}

// renote changes what Render adds, as a new interface changes the wanted set.
func (p *fakePF) renote(note string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.note = note
}

func (p *fakePF) Enable() (string, error) {
	p.ev.add("pf.enable")
	if err := p.err("enable"); err != nil {
		return "", err
	}
	p.mu.Lock()
	p.tokens++
	p.mu.Unlock()
	if p.token != "" {
		return p.token, nil
	}
	return "1234", nil
}

func (p *fakePF) Load(anchor, rules string) error {
	if err := checkRuleset(rules); err != nil || anchor != Anchor {
		return fmt.Errorf("fake refuses %q: %v", anchor, err)
	}
	p.mu.Lock()
	p.loads++
	n := p.loads
	p.mu.Unlock()
	p.ev.add("pf.load:" + utunOf(rules))
	if err := p.err("load"); err != nil {
		return err
	}
	if err := p.err(fmt.Sprintf("load%d", n)); err != nil {
		return err
	}
	p.mu.Lock()
	p.rules = rules
	p.mu.Unlock()
	return nil
}

func (p *fakePF) Rules(string) (string, error) {
	if err := p.err("rules"); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.back != nil {
		return *p.back, nil
	}
	return p.rules, nil
}

func (p *fakePF) Hooked() error {
	p.ev.add("pf.hooked")
	return p.err("hooked")
}

func (p *fakePF) Enabled() (bool, error) {
	p.mu.Lock()
	on := !p.off
	p.mu.Unlock()
	return on, p.err("enabled")
}

func (p *fakePF) Flush(string) error {
	p.ev.add("pf.flush")
	if err := p.err("flush"); err != nil {
		return err
	}
	p.mu.Lock()
	p.rules = ""
	p.mu.Unlock()
	return nil
}

func (p *fakePF) Release(token string) error {
	p.ev.add("pf.release:" + token)
	return p.err("release")
}

func (p *fakePF) KillStates(policy string) error {
	p.ev.add("pf.kill:" + policy)
	return p.err("kill")
}

// fakeCap is one run of a capture core. The route goes through its utun from
// a successful Start until it stops or dies, as the kernel's would.
type fakeCap struct {
	ev       *events
	probe    *fakeProbe
	iface    string
	startErr error
	stopErr  error
	log      string
	// sticky keeps the route on the utun after a stop: a teardown that
	// cannot see the route leave.
	sticky bool

	exited chan error
	once   sync.Once
	mu     sync.Mutex
	health error
}

func (c *fakeCap) Start(cfg []byte) (string, error) {
	c.ev.add("capture.start")
	c.ev.setConfig(string(cfg))
	if !strings.Contains(string(cfg), `"listen_port": 18081`) {
		return "", fmt.Errorf("the config does not carry the gateway port:\n%s", cfg)
	}
	if c.startErr != nil {
		return "", c.startErr
	}
	c.probe.set(func(p *fakeProbe) { p.via = c.iface })
	return c.iface, nil
}

func (c *fakeCap) Exited() <-chan error { return c.exited }

func (c *fakeCap) end(err error) {
	c.once.Do(func() {
		if !c.sticky {
			c.probe.set(func(p *fakeProbe) { p.via = "en0" })
		}
		c.exited <- err
		close(c.exited)
	})
}

func (c *fakeCap) Stop() error {
	c.ev.add("capture.stop")
	c.end(nil)
	return c.stopErr
}

func (c *fakeCap) die(err error) { c.end(err) }

func (c *fakeCap) Healthy() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.health
}

func (c *fakeCap) setHealth(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.health = err
}

func (c *fakeCap) Log() string { return c.log }

// rig is a Manager over the fakes, in a state dir of its own.
type rig struct {
	t      *testing.T
	m      *Manager
	dir    string
	ev     *events
	pf     *fakePF
	probe  *fakeProbe
	queue  []*fakeCap // the captures the next starts get, in order
	caps   []*fakeCap // every capture built
	mu     sync.Mutex
	now    time.Time
	report []error
}

// pinDarwin makes the test model macOS (utunN captures, resolvers routed, a
// pinned gateway) whatever OS runs it; the linux-specific tests set their own.
func pinDarwin(t *testing.T) {
	t.Helper()
	oldOS, oldName := captureGOOS, captureIfaceName
	captureGOOS, captureIfaceName = "darwin", utunName.MatchString
	t.Cleanup(func() { captureGOOS, captureIfaceName = oldOS, oldName })
}

func quick(t *testing.T) {
	t.Helper()
	pinDarwin(t)
	oldB, oldS, oldP := tunBuilt, routeSettle, routePoll
	tunBuilt, routeSettle, routePoll = true, 100*time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { tunBuilt, routeSettle, routePoll = oldB, oldS, oldP })
}

func newRig(t *testing.T, dir string, edit func(*ManagerConfig)) *rig {
	t.Helper()
	quick(t)
	if dir == "" {
		dir = t.TempDir()
	}
	ev := &events{}
	r := &rig{t: t, dir: dir, ev: ev, pf: &fakePF{ev: ev},
		probe: &fakeProbe{ifaces: []string{"lo0", "en0"}, via: "en0"},
		now:   time.Unix(1_800_000_000, 0)}
	cfg := ManagerConfig{
		StateDir: dir, PF: r.pf, NewCapture: r.newCap, Probe: r.probe, GatewayGID: 4242,
		Now: r.clock, Grace: time.Hour, Health: time.Hour,
		FreePort: func() (int, error) { return 18081, nil },
		Report:   r.reported,
	}
	if edit != nil {
		edit(&cfg)
	}
	r.m = NewManager(cfg)
	r.m.trace = func(s Step) { ev.add("j:" + string(s)) }
	// Nothing of this Manager outlives the test: an in-flight timer or
	// supervisor finishes under the op lock, and none starts after.
	t.Cleanup(func() {
		r.m.stopGuard()
		r.m.op.Lock()
		defer r.m.op.Unlock()
		r.m.stopGrace()
		r.m.unwatch()
	})
	return r
}

func (r *rig) newCap() Capture {
	r.mu.Lock()
	defer r.mu.Unlock()
	var c *fakeCap
	if len(r.queue) > 0 {
		c, r.queue = r.queue[0], r.queue[1:]
	} else {
		c = &fakeCap{}
	}
	if c.iface == "" {
		c.iface = fmt.Sprintf("utun%d", 4+len(r.caps))
	}
	c.ev, c.probe, c.exited = r.ev, r.probe, make(chan error, 1)
	r.caps = append(r.caps, c)
	return c
}

func (r *rig) next(c *fakeCap) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queue = append(r.queue, c)
}

func (r *rig) built() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.caps)
}

func (r *rig) cap(i int) *fakeCap {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.caps[i]
}

func (r *rig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

func (r *rig) reported(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.report = append(r.report, err)
}

func (r *rig) reports() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.report {
		b.WriteString(e.Error() + "\n")
	}
	return b.String()
}

const (
	scope = "machine/tun"
	sess  = "sess-1"
)

func (r *rig) start() privileged.TUNInfo {
	r.t.Helper()
	info, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err != nil {
		r.t.Fatalf("start: %v", err)
	}
	return info
}

func (r *rig) record() *Record {
	r.t.Helper()
	rec, err := Load(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	return rec
}

// waitPhase waits for the published phase, by watching.
func (r *rig) waitPhase(want privileged.TUNPhase) privileged.TUNInfo {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		info := r.m.State()
		if info.Phase == want {
			return info
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("phase %s, want %s", info.Phase, want)
		}
		r.m.Watch(info.Gen, time.Now().Add(50*time.Millisecond))
	}
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%s:\n got  %v\n want %v", what, got, want)
	}
}

var startOrder = []string{
	"j:preparing", "pf.enable", "j:filter-up", "pf.load:none", "pf.hooked", "pf.kill:foreign",
	"capture.start", "pf.load:utun4", "j:capture-up", "j:active",
}

var stopOrder = []string{"j:stopping", "capture.stop", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"}

var alnum32 = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)

// §2: the journal leads, the filter is up and checked before the capture, and
// the anchor is reloaded for the capture's utun once the kernel names it.
func TestStartTUNOrder(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	eq(t, "start order", r.ev.list(), startOrder)
	if info.Phase != privileged.PhaseActive || info.Interface != "utun4" || info.Gen == 0 {
		t.Fatalf("info %+v", info)
	}
	gw := info.Gateway
	up := spec("proxy", "respect-rules").Upstream
	if gw.Port != 18081 || !alnum32.MatchString(gw.User) || !alnum32.MatchString(gw.Pass) ||
		gw.User == gw.Pass || gw.User == up.User || gw.Pass == up.Pass {
		t.Fatalf("gateway %+v", gw)
	}
	rec := r.record()
	if rec.Phase != Active || rec.PFToken != "1234" || rec.Interface != "utun4" || rec.Gateway != gw ||
		rec.GatewayPort != 18081 || rec.Session != sess || rec.Upstream != up || rec.Gen != info.Gen {
		t.Fatalf("record %+v", rec)
	}
	if utunOf(r.pf.loaded()) != "utun4" {
		t.Fatalf("anchor %q", r.pf.loaded())
	}
	if r.m.State() != info {
		t.Fatalf("state %+v, start %+v", r.m.State(), info)
	}
	// Credentials are fresh per session.
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if again := r.start(); again.Gateway.User == gw.User || again.Gen <= info.Gen {
		t.Fatalf("second session %+v after %+v", again, info)
	}
}

// §5 "journal fsync fails before mutation": refused, nothing touched.
func TestStartTUNFsyncFailsTouchesNothing(t *testing.T) {
	for _, n := range []int{1, 2} { // the file's fsync, then the directory's
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r := newRig(t, "", nil)
			failNthSync(t, n)
			if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
				t.Fatal("started")
			}
			if l := r.ev.list(); len(l) != 0 || r.built() != 0 {
				t.Fatalf("touched: %v, %d captures", l, r.built())
			}
			if s := r.m.State(); s.Phase != privileged.PhaseOff || s.Gen != 0 {
				t.Fatalf("state %+v", s)
			}
			// The journal is still usable: a later start goes through.
			r.start()
		})
	}
}

// §5 "pfctl -E / anchor load / readback fails": flush, -X, rolled back.
func TestStartTUNFilterFailsRollsBack(t *testing.T) {
	boom := errors.New("boom")
	garbage := "pass out quick on lo0 all\n"
	unwind := []string{"j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"}
	for name, tc := range map[string]struct {
		set  func(*fakePF)
		want []string
	}{
		"enable": {func(p *fakePF) { p.set("enable", boom) },
			[]string{"j:preparing", "pf.enable", "j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "j:done"}},
		"load": {func(p *fakePF) { p.set("load", boom) },
			append([]string{"j:preparing", "pf.enable", "j:filter-up", "pf.load:none"}, unwind...)},
		"rules": {func(p *fakePF) { p.set("rules", boom) },
			append([]string{"j:preparing", "pf.enable", "j:filter-up", "pf.load:none"}, unwind...)},
		"readback": {func(p *fakePF) { p.back = &garbage },
			append([]string{"j:preparing", "pf.enable", "j:filter-up", "pf.load:none"}, unwind...)},
		"hooked": {func(p *fakePF) { p.set("hooked", boom) },
			append([]string{"j:preparing", "pf.enable", "j:filter-up", "pf.load:none", "pf.hooked"}, unwind...)},
		"kill": {func(p *fakePF) { p.set("kill", boom) },
			append([]string{"j:preparing", "pf.enable", "j:filter-up", "pf.load:none", "pf.hooked", "pf.kill:foreign"}, unwind...)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "", nil)
			tc.set(r.pf)
			_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
			if err == nil || errors.Is(err, privileged.ErrRestoreFailed) {
				t.Fatalf("err %v", err)
			}
			eq(t, "rollback", r.ev.list(), tc.want)
			if r.built() != 0 {
				t.Fatal("a capture was built")
			}
			if rec := r.record(); rec != nil {
				t.Fatalf("record left: %+v", rec)
			}
			if s := r.m.State(); s.Phase != privileged.PhaseOff {
				t.Fatalf("state %+v", s)
			}
		})
	}
}

// §5 "capture fails to start or readiness": kill, verify route, flush, -X.
func TestStartTUNCaptureFailsRollsBack(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.next(&fakeCap{startErr: errors.New("not ready"), log: "line1\nFATAL bind failed"})
		_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
		if err == nil || !strings.Contains(err.Error(), "not ready") || !strings.Contains(err.Error(), "FATAL bind failed") {
			t.Fatalf("err %v", err)
		}
		r.probe.mu.Lock()
		hits := r.probe.viaHits
		r.probe.mu.Unlock()
		if hits == 0 {
			t.Fatal("the route was not checked")
		}
		eq(t, "rollback", r.ev.since(6), append([]string{"capture.start"}, stopOrder...))
		if r.record() != nil || r.m.State().Phase != privileged.PhaseOff {
			t.Fatal("not rolled back")
		}
	})
	t.Run("reload", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.pf.set("load2", errors.New("bad reload"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("started")
		}
		eq(t, "rollback", r.ev.since(6), append([]string{"capture.start", "pf.load:utun4"}, stopOrder...))
	})
	t.Run("config", func(t *testing.T) {
		// A gateway port that is the upstream's never reaches a capture.
		r := newRig(t, "", func(c *ManagerConfig) { c.FreePort = func() (int, error) { return 18080, nil } })
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || len(r.ev.list()) != 0 {
			t.Fatalf("err %v, events %v", err, r.ev.list())
		}
	})
}

// §5 "capture crash while active": blocked, the anchor kept exactly, gen++,
// and no restart.
func TestStartTUNCaptureCrashKeepsFilter(t *testing.T) {
	r := newRig(t, "", nil)
	r.next(&fakeCap{log: "INFO ok\nFATAL panic: runtime error"})
	info := r.start()
	anchor := r.pf.loaded()
	n := len(r.ev.list())
	r.cap(0).die(errors.New("exit status 2"))
	blocked := r.waitPhase(privileged.PhaseBlocked)
	if blocked.Gen != info.Gen+1 || blocked.Interface != "" || blocked.Gateway != info.Gateway {
		t.Fatalf("blocked %+v after %+v", blocked, info)
	}
	eq(t, "after the crash", r.ev.since(n), []string{"j:blocked"})
	if r.pf.loaded() != anchor || r.built() != 1 {
		t.Fatalf("anchor changed or capture restarted (%d built)", r.built())
	}
	if rec := r.record(); rec.Phase != Blocked || rec.Gen != blocked.Gen {
		t.Fatalf("record %+v", rec)
	}
	if rep := r.reports(); !strings.Contains(rep, "exit status 2") || !strings.Contains(rep, "FATAL panic") {
		t.Fatalf("report %q", rep)
	}
	time.Sleep(20 * time.Millisecond)
	if r.built() != 1 {
		t.Fatal("restarted on its own")
	}
}

// §5 "utun gone, process alive": the health tick kills and blocks.
func TestHealthFailureBlocks(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) { c.Health = 5 * time.Millisecond })
	r.start()
	anchor := r.pf.loaded()
	r.cap(0).setHealth(errors.New("capture: utun4 is gone"))
	r.waitPhase(privileged.PhaseBlocked)
	if !r.ev.has("capture.stop") || r.ev.has("pf.flush") || r.pf.loaded() != anchor {
		t.Fatalf("events %v", r.ev.list())
	}
	if !strings.Contains(r.reports(), "utun4 is gone") {
		t.Fatalf("report %q", r.reports())
	}
}

// §5 "capture restart yields a new utunN": the retry reloads the anchor in one
// load for the new utun; the block is never lifted.
func TestRetryAfterBlockedReloadsAnchorOnNewUtun(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)

	// Another session cannot take a blocked capture over.
	if _, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules")); err == nil {
		t.Fatal("a stranger resumed the capture")
	}
	// A retry that fails stays blocked, filter untouched.
	r.next(&fakeCap{startErr: errors.New("still broken")})
	n := len(r.ev.list())
	before := r.m.State()
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("a failed retry succeeded")
	}
	eq(t, "failed retry", r.ev.since(n), []string{"capture.start"})
	if s := r.m.State(); s != before {
		t.Fatalf("state moved on a failed retry: %+v", s)
	}

	n = len(r.ev.list())
	again, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "retry", r.ev.since(n), []string{"capture.start", "pf.load:utun6", "j:capture-up", "j:active"})
	if again.Interface != "utun6" || again.Gateway != info.Gateway || again.Phase != privileged.PhaseActive {
		t.Fatalf("retry %+v", again)
	}
	if utunOf(r.pf.loaded()) != "utun6" || r.record().Interface != "utun6" {
		t.Fatal("anchor or record not on the new utun")
	}
	// The new capture is supervised like the first.
	r.cap(2).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
}

// A retry whose reload or journal fails stops the new capture and stays
// blocked.
func TestRetryFailuresStayBlocked(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	anchor := r.pf.loaded()
	r.pf.set("load", errors.New("bad"))
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("retry succeeded")
	}
	if !r.ev.has("capture.stop") || r.pf.loaded() != anchor || r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("events %v", r.ev.list())
	}
	r.pf.set("load", nil)
	// A spec the capture config refuses never reaches a capture.
	bad := spec("proxy", "respect-rules")
	bad.Upstream.Port = 18081
	built := r.built()
	if _, err := r.m.Start(scope, sess, bad); err == nil || r.built() != built {
		t.Fatalf("err %v", err)
	}
	// The journal refusing capture-up stops the new capture too.
	failNthSync(t, 1)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("retry succeeded without a journal")
	}
	if r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatal("not blocked")
	}
}

// §2 stop order, the token given back, the journal cleared.
func TestStopRestoresAndReleasesToken(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	if err := r.m.Stop("machine/other"); err == nil {
		t.Fatal("stopped under another scope")
	}
	n := len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	eq(t, "stop order", r.ev.since(n), stopOrder)
	if r.record() != nil || r.pf.loaded() != "" {
		t.Fatal("record or anchor left")
	}
	if s := r.m.State(); s.Phase != privileged.PhaseOff || s.Gen != info.Gen+1 || s.Gateway != (privileged.Upstream{}) {
		t.Fatalf("state %+v", s)
	}
	if err := r.m.Stop(scope); err != nil {
		t.Fatalf("a second stop: %v", err)
	}
	// The capture's exit on stop is not taken for a crash.
	time.Sleep(10 * time.Millisecond)
	if r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("stop read as a crash")
	}
}

// A pf reference that cannot be given back is benign once the anchor is
// flushed: reported, and the stop completes.
func TestStopReleaseFailureIsReported(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.pf.set("release", errors.New("no such token"))
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.reports(), "no such token") || r.m.State().Phase != privileged.PhaseOff {
		t.Fatalf("report %q", r.reports())
	}
}

// A blocked capture stops the same way, with no capture left to stop.
func TestStopWhileBlocked(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	eq(t, "stop", r.ev.since(n), []string{"j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"})
}

// §5 "owner EOF": an intentional restore, for the capture's own scope only.
func TestOwnerEOFRestores(t *testing.T) {
	r := newRig(t, "", nil)
	r.m.OwnerGone(scope) // nothing up: nothing happens
	r.start()
	r.m.OwnerGone("machine/other")
	if r.m.State().Phase != privileged.PhaseActive {
		t.Fatal("another scope's EOF stopped the capture")
	}
	n := len(r.ev.list())
	r.m.OwnerGone(scope)
	eq(t, "EOF", r.ev.since(n), stopOrder)
	if r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("not restored")
	}
	// A restore that fails on EOF is reported, there being nobody to answer.
	r.start()
	r.pf.set("flush", errors.New("pf wedged"))
	r.m.OwnerGone(scope)
	if !strings.Contains(r.reports(), "pf wedged") || r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("report %q, state %+v", r.reports(), r.m.State())
	}
}

// crashed leaves a journal as a broker that died while active would, with the
// filter it had loaded, and returns a fresh broker's rig over it.
func crashed(t *testing.T, edit func(*ManagerConfig)) (old privileged.TUNInfo, r *rig) {
	t.Helper()
	first := newRig(t, "", nil)
	old = first.start()
	r = newRig(t, first.dir, edit)
	r.pf.rules = first.pf.loaded()
	return old, r
}

// §5 "broker crash, owner alive": recovering, the anchor kept; the same session
// back within the grace resumes on the journalled gateway, with no flush.
func TestRecoverGraceResumesSameSession(t *testing.T) {
	old, r := crashed(t, func(c *ManagerConfig) { c.Grace = 40 * time.Millisecond })
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	s := r.m.State()
	if s.Phase != privileged.PhaseRecovering || s.Gateway != old.Gateway || s.Gen <= old.Gen {
		t.Fatalf("recovering %+v after %+v", s, old)
	}
	eq(t, "recover", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "j:blocked"})
	if r.record().Phase != Blocked {
		t.Fatal("record not brought to blocked")
	}
	if _, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules")); err == nil {
		t.Fatal("another session claimed the recovered capture")
	}
	r.advance(20 * time.Millisecond) // inside the grace, by the clock it is judged by
	info, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Phase != privileged.PhaseActive || info.Gateway != old.Gateway || info.Interface != "utun4" {
		t.Fatalf("resumed %+v", info)
	}
	eq(t, "resume", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "j:blocked", "capture.start", "pf.load:utun4", "j:capture-up", "j:active"})
	// The grace timer was stopped: its end does not restore a claimed capture.
	time.Sleep(80 * time.Millisecond)
	if r.m.State().Phase != privileged.PhaseActive || r.ev.has("pf.flush") {
		t.Fatalf("restored after the resume: %v", r.ev.list())
	}
	// Resumed, the capture belongs to the scope it was claimed under.
	r.m.OwnerGone(scope)
	if r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("the resumed capture did not follow its owner")
	}
}

// A session back after the grace end (by the clock) is not resumed.
func TestRecoverGraceEndedRefuses(t *testing.T) {
	_, r := crashed(t, nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Hour) // the rig's grace
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("resumed after the grace")
	}
	if r.built() != 0 {
		t.Fatal("a capture was built")
	}
	// An EOF for a scope before anyone claimed the capture leaves it to the
	// grace timer.
	r.m.OwnerGone(scope)
	if r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatal("an unclaimed capture was stopped by an EOF")
	}
}

// §5 "broker and owner dead": no owner by the grace end, or one known gone, is
// a restore.
func TestRecoverNoOwnerRestores(t *testing.T) {
	t.Run("grace", func(t *testing.T) {
		_, r := crashed(t, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		r.waitPhase(privileged.PhaseOff)
		eq(t, "restore", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "j:blocked", "j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"})
		if r.record() != nil {
			t.Fatal("record left")
		}
	})
	t.Run("owner gone", func(t *testing.T) {
		_, r := crashed(t, nil)
		asked := ""
		if err := r.m.Recover(func(s string) bool { asked = s; return false }); err != nil {
			t.Fatal(err)
		}
		if asked != sess || r.m.State().Phase != privileged.PhaseOff || !r.ev.has("pf.release:1234") {
			t.Fatalf("asked %q, events %v", asked, r.ev.list())
		}
	})
	t.Run("grace end fails", func(t *testing.T) {
		_, r := crashed(t, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
		r.pf.set("flush", errors.New("pf wedged"))
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		r.waitPhase(privileged.PhaseBlocked)
		deadline := time.Now().Add(time.Second)
		for !strings.Contains(r.reports(), "pf wedged") && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if !strings.Contains(r.reports(), "pf wedged") {
			t.Fatalf("report %q", r.reports())
		}
	})
}

// A capture-up record is recovered like an active one.
func TestRecoverCaptureUpRecord(t *testing.T) {
	r := newRig(t, "", nil)
	j, err := Open(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{Session: sess, Phase: Preparing, PFToken: "1234", Interface: "utun4", Gateway: gw, GatewayPort: 18081,
		Spec: spec("proxy", "respect-rules"), Upstream: spec("proxy", "respect-rules").Upstream}
	for _, p := range []Step{Preparing, FilterUp, CaptureUp} {
		rec.Phase = p
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "normalised", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "j:active", "j:blocked"})
	if r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatal("not recovering")
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
}

// §5 "crash between OS success and journal write": with no session on record
// the anchor is flushed regardless, and no token is given back.
func TestRecoverFlushesOrphanAnchorWithoutJournal(t *testing.T) {
	r := newRig(t, "", nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "orphan", r.ev.list(), []string{"pf.flush"})
	if r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("not off")
	}
	r.start() // the journal Recover opened is the one Start uses

	t.Run("flush fails", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.pf.set("flush", errors.New("pf wedged"))
		if err := r.m.Recover(nil); err == nil || !strings.Contains(err.Error(), "pf wedged") {
			t.Fatalf("err %v", err)
		}
	})
}

// A corrupt journal: the anchor is flushed, the record set aside, and the
// broker starts clean.
func TestRecoverCorruptJournal(t *testing.T) {
	r := newRig(t, "", nil)
	if err := os.WriteFile(filepath.Join(r.dir, journalFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "corrupt", r.ev.list(), []string{"pf.flush"})
	if m, _ := filepath.Glob(filepath.Join(r.dir, journalFile+".corrupt-*")); len(m) != 1 {
		t.Fatalf("quarantined: %v", m)
	}
	if !strings.Contains(r.reports(), "set aside") {
		t.Fatalf("report %q", r.reports())
	}
	r.start()

	t.Run("dir sync fails", func(t *testing.T) {
		if !journalDirSync {
			t.Skip("the quarantine's move is write-through: there is no directory sync to fail")
		}
		r := newRig(t, "", nil)
		if err := os.WriteFile(filepath.Join(r.dir, journalFile), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		failNthSync(t, 1)
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.reports(), "sync failed") {
			t.Fatalf("report %q", r.reports())
		}
	})
	t.Run("cannot move", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes through a read-only directory")
		}
		if runtime.GOOS == "windows" {
			t.Skip("windows: a directory's mode does not stop a rename in it; a record the broker cannot trust is TestJournalRefusesARecordUsersMayWrite")
		}
		r := newRig(t, "", nil)
		if err := os.WriteFile(filepath.Join(r.dir, journalFile), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(r.dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
		if err := r.m.Recover(nil); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("err %v", err)
		}
	})
}

// A journal that cannot be read at all may be a live capture's: the anchor is
// kept and nothing starts.
func TestRecoverUnreadableJournalKeepsAnchor(t *testing.T) {
	r := newRig(t, "", nil)
	if err := os.Mkdir(filepath.Join(r.dir, journalFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Recover(nil); err == nil {
		t.Fatal("recovered past an unreadable journal")
	}
	if len(r.ev.list()) != 0 {
		t.Fatalf("touched: %v", r.ev.list())
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("started over an unreadable journal")
	}
}

// A record in the middle of raising or tearing down is finished now.
func TestRecoverFinishesTeardown(t *testing.T) {
	for _, tc := range []struct {
		upTo Step
		want []string
	}{
		{Preparing, []string{"j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "j:done"}},
		{FilterUp, []string{"j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"}},
		{Stopping, []string{"pf.enable", "pf.load:none", "pf.hooked", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"}},
		{CaptureDown, []string{"pf.enable", "pf.load:none", "pf.hooked", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"}},
		{FilterDown, []string{"pf.release:1234", "j:done"}},
		{Done, nil},
	} {
		t.Run(string(tc.upTo), func(t *testing.T) {
			r := newRig(t, "", nil)
			j, err := Open(r.dir)
			if err != nil {
				t.Fatal(err)
			}
			rec := Record{Session: sess, Gateway: gw, GatewayPort: 18081, Spec: spec("proxy", "respect-rules")}
			for _, p := range []Step{Preparing, FilterUp, Stopping, CaptureDown, FilterDown, Done} {
				rec.Phase = p
				if p == FilterUp {
					rec.PFToken = "1234"
				}
				if err := j.Advance(rec); err != nil {
					t.Fatal(err)
				}
				if p == tc.upTo {
					break
				}
			}
			if err := r.m.Recover(nil); err != nil {
				t.Fatal(err)
			}
			eq(t, "teardown", r.ev.list(), tc.want)
			if r.record() != nil || r.m.State().Phase != privileged.PhaseOff {
				t.Fatal("not finished")
			}
		})
	}
}

// §5 "lost ack, repeated request": a start from the active session answers
// with the current TUNInfo and changes nothing; another session is refused.
func TestRepeatedStartReturnsCurrentInfo(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	n := len(r.ev.list())
	again := r.start()
	if again != info || len(r.ev.list()) != n || r.built() != 1 {
		t.Fatalf("repeat %+v after %+v, events %v", again, info, r.ev.since(n))
	}
	if _, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules")); err == nil {
		t.Fatal("a second session took the capture")
	}
	if _, err := r.m.Start(scope, sess, privileged.TUNSpec{}); err == nil {
		t.Fatal("an invalid spec was accepted")
	}
}

// §5 "restore fails": restore_failed, the filter kept; a recovery finishes it.
func TestRestoreFailureKeepsFilter(t *testing.T) {
	for name, tc := range map[string]struct {
		break_ func(*rig)
		mend   func(*rig)
	}{
		"flush": {func(r *rig) { r.pf.set("flush", errors.New("pf wedged")) }, func(r *rig) { r.pf.set("flush", nil) }},
		"route": {func(r *rig) { r.cap(0).sticky = true },
			func(r *rig) { r.probe.set(func(p *fakeProbe) { p.via = "en0" }) }},
		"capture stop": {func(r *rig) { r.cap(0).stopErr = errors.New("did not exit after SIGKILL") },
			func(r *rig) { r.cap(0).stopErr = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "", nil)
			r.start()
			anchor := r.pf.loaded()
			tc.break_(r)
			err := r.m.Stop(scope)
			if !errors.Is(err, privileged.ErrRestoreFailed) {
				t.Fatalf("err %v", err)
			}
			if r.pf.loaded() != anchor {
				t.Fatal("the filter was not kept")
			}
			if s := r.m.State(); s.Phase != privileged.PhaseBlocked {
				t.Fatalf("state %+v", s)
			}
			if r.record() == nil {
				t.Fatal("the record went")
			}
			// Nothing new starts over an unfinished teardown.
			if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
				t.Fatalf("start over a failed restore: %v", err)
			}
			// A second failure does not move the generation again.
			gen := r.m.State().Gen
			if err := r.m.Stop(scope); !errors.Is(err, privileged.ErrRestoreFailed) || r.m.State().Gen != gen {
				t.Fatalf("second stop: %v", err)
			}
			tc.mend(r)
			if did, err := r.m.RetryRestore(); !did || err != nil {
				t.Fatalf("retry: %v %v", did, err)
			}
			if r.pf.loaded() != "" || r.record() != nil || r.m.State().Phase != privileged.PhaseOff {
				t.Fatal("not restored")
			}
			if did, err := r.m.RetryRestore(); did || err != nil {
				t.Fatalf("nothing to retry: %v %v", did, err)
			}
		})
	}
}

// A start whose rollback cannot finish reports a failed restore, not a
// rollback, and keeps the filter.
func TestStartRollbackFailureKeepsFilter(t *testing.T) {
	r := newRig(t, "", nil)
	r.next(&fakeCap{startErr: errors.New("not ready")})
	r.pf.set("flush", errors.New("pf wedged"))
	_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err %v", err)
	}
	if r.pf.loaded() == "" || r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatal("the filter was not kept")
	}
	r.pf.set("flush", nil)
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
}

// The journal failing during a teardown does not stop the teardown: a record
// behind what was done only makes a recovery redo idempotent steps.
func TestTeardownCarriesOnPastTheJournal(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	failNthSync(t, 1)
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if r.pf.loaded() != "" || !strings.Contains(r.reports(), "sync failed") {
		t.Fatalf("anchor %q, report %q", r.pf.loaded(), r.reports())
	}
}

// The journal refusing a forward step after the filter is up rolls back.
func TestStartJournalFailureAfterMutationRollsBack(t *testing.T) {
	for _, n := range []int{3, 5, 7} { // filter-up, capture-up, active (file fsyncs)
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r := newRig(t, "", nil)
			failNthSync(t, n)
			if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
				t.Fatal("started")
			}
			if !r.ev.has("pf.flush") || !r.ev.has("pf.release:1234") || r.m.State().Phase != privileged.PhaseOff {
				t.Fatalf("events %v", r.ev.list())
			}
		})
	}
}

// The generation is read and the wake channel taken together, so a watcher
// either sees a change at once or is woken by it.
func TestWatch(t *testing.T) {
	r := newRig(t, "", nil)
	start := time.Now()
	if got := r.m.Watch(0, time.Now().Add(20*time.Millisecond)); got.Phase != privileged.PhaseOff || time.Since(start) < 20*time.Millisecond {
		t.Fatalf("an unchanged watch returned %+v early", got)
	}
	done := make(chan privileged.TUNInfo)
	go func() { done <- r.m.Watch(0, time.Now().Add(5*time.Second)) }()
	time.Sleep(10 * time.Millisecond)
	info := r.start()
	select {
	case got := <-done:
		if got.Gen == 0 {
			t.Fatalf("woken with %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher was not woken")
	}
	if got := r.m.Watch(0, time.Now().Add(time.Hour)); got != info {
		t.Fatalf("a watch behind the generation: %+v", got)
	}
}

// Off darwin the Manager refuses rather than half-applying.
func TestManagerUnsupportedPlatform(t *testing.T) {
	r := newRig(t, "", nil)
	tunBuilt = false
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := r.m.Recover(nil); err != nil || len(r.ev.list()) != 0 {
		t.Fatalf("recover off darwin: %v %v", err, r.ev.list())
	}
}

func TestNewManagerDefaults(t *testing.T) {
	m := NewManager(ManagerConfig{})
	if m.cfg.Grace != DefaultGrace || m.cfg.Health != DefaultHealth || m.cfg.Now == nil ||
		m.cfg.FreePort == nil || m.cfg.Probe == nil || m.cfg.Report == nil {
		t.Fatalf("defaults %+v", m.cfg)
	}
	m.cfg.Report(errors.New("discarded"))
	if m.State().Phase != privileged.PhaseOff {
		t.Fatal("not off")
	}
	port, err := m.cfg.FreePort()
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("port %d %v", port, err)
	}
}

func TestGatewayCredentials(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c, err := credential()
		if err != nil || !alnum32.MatchString(c) || seen[c] {
			t.Fatalf("%q %v", c, err)
		}
		seen[c] = true
	}
	old := randRead
	t.Cleanup(func() { randRead = old })
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	if _, err := credential(); err == nil {
		t.Fatal("credentials without entropy")
	}
	r := newRig(t, "", nil)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || len(r.ev.list()) != 0 {
		t.Fatalf("err %v", err)
	}
	// A pass draw that fails after the user's succeeded is refused too.
	n := 0
	randRead = func(b []byte) (int, error) {
		if n++; n > 1 {
			return 0, errors.New("no entropy")
		}
		return old(b)
	}
	if _, err := r.m.gateway(gw); err == nil {
		t.Fatal("half-made credentials")
	}
	// A draw that repeats the upstream's is refused before anything is touched.
	randRead = func(b []byte) (int, error) {
		for i := range b {
			b[i] = 7 // one fixed draw, so both credentials come out the same
		}
		return len(b), nil
	}
	same, _ := credential()
	up := privileged.Upstream{Port: 18080, User: same, Pass: same}
	if _, err := r.m.gateway(up); err == nil {
		t.Fatal("gateway shares the upstream's credentials")
	}
	r.m.cfg.FreePort = func() (int, error) { return 0, errors.New("no ports") }
	if _, err := r.m.gateway(gw); err == nil {
		t.Fatal("gateway without a port")
	}
}

func TestWithLogKeepsTheTail(t *testing.T) {
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	err := withLog(errors.New("boom"), &fakeCap{log: strings.Join(lines, "\n")})
	if !strings.Contains(err.Error(), "line 29") || strings.Contains(err.Error(), "line 19\n") {
		t.Fatalf("%v", err)
	}
	if got := withLog(errors.New("boom"), &fakeCap{}); got.Error() != "boom" {
		t.Fatalf("%v", got)
	}
}

// A spec the capture config refuses, or a gid the anchor refuses, is caught:
// the first before anything is touched, the second by the rollback.
func TestStartRefusalsBeforeAndAfterTheFilter(t *testing.T) {
	r := newRig(t, "", nil)
	bad := spec("proxy", "respect-rules")
	bad.Inet4 = "10.9.0.1/30"
	if _, err := r.m.Start(scope, sess, bad); err == nil || len(r.ev.list()) != 0 {
		t.Fatalf("err %v, events %v", err, r.ev.list())
	}
	r = newRig(t, "", func(c *ManagerConfig) { c.GatewayGID = 0 })
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("started with no gateway gid")
	}
	eq(t, "rollback", r.ev.list(), []string{"j:preparing", "pf.enable", "j:filter-up",
		"j:stopping", "j:capture-down", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"})
}

// A resume that fails while the capture is recovering ends blocked, and the
// owner is then the one to retry or restore.
func TestRecoverResumeFailureBlocks(t *testing.T) {
	_, r := crashed(t, nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.next(&fakeCap{startErr: errors.New("not ready")})
	gen := r.m.State().Gen
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("resumed")
	}
	if s := r.m.State(); s.Phase != privileged.PhaseBlocked || s.Gen != gen+1 || r.ev.has("pf.flush") {
		t.Fatalf("state %+v, events %v", s, r.ev.list())
	}
	if r.m.grace != nil {
		t.Fatal("the grace timer outlived its owner's return")
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatalf("retry: %v", err)
	}
}

// A session that came back and whose resume failed has claimed the capture: it
// is blocked under that owner, who can retry or restore, and whose leaving is
// the restore (§5 "owner EOF") — never a machine left blocked with nobody able
// to act on it. The grace timer is not what ends it: the owner is there, and a
// grace end would lift the filter under an owner who has chosen neither.
func TestRecoverFailedResumeFollowsItsOwner(t *testing.T) {
	_, r := crashed(t, func(c *ManagerConfig) { c.Grace = 40 * time.Millisecond })
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.next(&fakeCap{startErr: errors.New("not ready")})
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("resumed")
	}
	time.Sleep(80 * time.Millisecond) // past the grace: the owner holds it now
	if s := r.m.State(); s.Phase != privileged.PhaseBlocked || r.ev.has("pf.flush") {
		t.Fatalf("a claimed capture was restored by the grace end: %+v %v", s, r.ev.list())
	}
	r.m.OwnerGone("another/scope")
	if r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatal("another scope's EOF restored the capture")
	}
	r.m.OwnerGone(scope)
	if s := r.m.State(); s.Phase != privileged.PhaseOff || !r.ev.has("pf.flush") || r.record() != nil {
		t.Fatalf("the owner left and the machine stayed blocked: %+v %v", s, r.ev.list())
	}
}

// The generation never goes back across a broker restart: every generation a
// broker published with a record is in the record, and a restarted broker
// starts past it, so a session watching with the last generation it saw hears
// of the restart at once instead of waiting out its watch.
func TestGenerationOutlivesBrokerRestarts(t *testing.T) {
	_, r := crashed(t, nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.next(&fakeCap{startErr: errors.New("not ready")})
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("resumed")
	}
	blocked := r.m.State()
	if blocked.Phase != privileged.PhaseBlocked || r.record().Gen != blocked.Gen {
		t.Fatalf("published %+v, recorded gen %d", blocked, r.record().Gen)
	}
	again := newRig(t, r.dir, nil)
	again.pf.rules = r.pf.loaded()
	if err := again.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if got := again.m.State(); got.Phase != privileged.PhaseRecovering || got.Gen <= blocked.Gen {
		t.Fatalf("after a restart %+v, before it %+v", got, blocked)
	}
	// A restart that finds a teardown to finish publishes past it too.
	again.pf.set("flush", errors.New("pf wedged"))
	if err := again.m.Stop(scope); err == nil {
		t.Fatal("a wedged flush restored")
	}
	failed := again.m.State()
	third := newRig(t, r.dir, nil)
	if err := third.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if got := third.m.State(); got.Phase != privileged.PhaseOff || got.Gen <= failed.Gen {
		t.Fatalf("after a finished teardown %+v, before it %+v", got, failed)
	}
}

// The failure paths of a retry after it has a running capture: a stop that
// fails is joined to the error, and a journal that refuses active stops it.
func TestRetryLateFailures(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	r.next(&fakeCap{stopErr: errors.New("did not exit")})
	r.pf.set("load", errors.New("bad"))
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "did not exit") {
		t.Fatalf("err %v", err)
	}
	r.pf.set("load", nil)
	failNthSync(t, 3) // capture-up is 1 and 2; active's file fsync is 3
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("active without a journal")
	}
	if r.m.State().Phase != privileged.PhaseBlocked || !r.ev.has("capture.stop") {
		t.Fatal("not blocked")
	}
}

// A health failure whose stop also fails reports both, and blocks.
func TestHealthFailureStopFails(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) { c.Health = 5 * time.Millisecond })
	r.next(&fakeCap{stopErr: errors.New("did not exit after SIGKILL")})
	r.start()
	r.cap(0).setHealth(errors.New("utun4 is gone"))
	r.waitPhase(privileged.PhaseBlocked)
	if !strings.Contains(r.reports(), "did not exit after SIGKILL") {
		t.Fatalf("report %q", r.reports())
	}
}

// A block whose journal write fails is still a block: the filter holds and the
// phase says so; the failure is reported.
func TestBlockJournalFailureStillBlocks(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	failNthSync(t, 1)
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	if !strings.Contains(r.reports(), "sync failed") {
		t.Fatalf("report %q", r.reports())
	}
}

// The guards of the goroutines that lose a race for the op lock: a supervisor
// unwatched before it got there, a grace timer claimed before it fired.
func TestLateGoroutinesStandDown(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	r.m.block(r.cap(0), make(chan struct{}), errors.New("stale"), false)
	r.m.graceEnd()
	if r.m.State() != info || r.reports() != "" {
		t.Fatalf("state %+v, report %q", r.m.State(), r.reports())
	}
}

// Recovery reports a journal it cannot bring to blocked, and still waits.
func TestRecoverNormaliseFailureIsReported(t *testing.T) {
	r := newRig(t, "", nil)
	j, err := Open(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{Session: sess, PFToken: "1234", Interface: "utun4", Gateway: gw, GatewayPort: 18081, Spec: spec("proxy", "respect-rules")}
	for _, p := range []Step{Preparing, FilterUp, CaptureUp} {
		rec.Phase = p
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
	}
	failNthSync(t, 1)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.reports(), "sync failed") || r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatalf("report %q, state %+v", r.reports(), r.m.State())
	}
}

// A state dir the journal refuses to open (a symlink) fails the recovery
// after the stray anchor is flushed.
func TestRecoverJournalOpenFails(t *testing.T) {
	r := newRig(t, "", nil)
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(r.dir, link); err != nil {
		t.Fatal(err)
	}
	r.m.cfg.StateDir = link
	if err := r.m.Recover(nil); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err %v", err)
	}
	eq(t, "flushed first", r.ev.list(), []string{"pf.flush"})
}

// A state dir that stops taking writes mid-session does not stop a restore:
// the filter comes down, and what the journal could not do is reported.
func TestStopWithAReadOnlyStateDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: a directory's mode does not stop writes in it; a journal that fails mid-teardown is TestTeardownCarriesOnPastTheJournal")
	}
	r := newRig(t, "", nil)
	r.start()
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if r.pf.loaded() != "" || !strings.Contains(r.reports(), "permission denied") {
		t.Fatalf("anchor %q, report %q", r.pf.loaded(), r.reports())
	}
}

// A fake address that macOS's resolver cache still holds from an earlier
// capture is dead in the next one: the new capture knows no domain for it, so
// the connection is refused. TTL 1 does not prevent it (mDNSResponder served
// the old record regardless, and only killall -HUP mDNSResponder cleared it; the
// dns scenario of the first root run, Task 13). The resolver cache is flushed
// on every start (fresh, retry, resume) and once a teardown is done. A start must
// flush too: a teardown whose flush failed, or a manual `pfctl -F` after a dead
// broker, leaves fake addresses behind (review N3). The first-lookup stall that
// once argued against it was measured in fix round 2 and is mDNSResponder's, not
// the flush's: three starts with the flush answered the first lookup in 0.0-0.1 s.
func TestResolverCacheIsFlushedWithEveryCapture(t *testing.T) {
	var r *rig
	flush := func() error { r.ev.add("dns.flush"); return nil }
	r = newRig(t, "", func(c *ManagerConfig) { c.FlushDNS = flush })

	after := func(list []string, from, then string) bool {
		a := -1
		for i, e := range list {
			if e == from && a < 0 {
				a = i
			}
			if e == then && a >= 0 {
				return true
			}
		}
		return false
	}
	r.start()
	if !after(r.ev.list(), "j:active", "dns.flush") {
		t.Fatalf("no flush after the capture went active: %v", r.ev.list())
	}
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	if !after(r.ev.since(n), "j:active", "dns.flush") {
		t.Fatalf("no flush after the retry: %v", r.ev.since(n))
	}
	n = len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if !after(r.ev.since(n), "pf.flush", "dns.flush") {
		t.Fatalf("no flush once the filter was down: %v", r.ev.since(n))
	}
}

// A resolver flush that fails is said and does not fail the capture: the cache
// is a convenience, the filter is the guarantee.
func TestResolverFlushFailureIsReportedNotFatal(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) { c.FlushDNS = func() error { return errors.New("no mDNSResponder") } })
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	info, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err != nil || info.Phase != privileged.PhaseActive {
		t.Fatalf("a failed flush stopped the retry: %+v %v", info, err)
	}
	if !strings.Contains(r.reports(), "no mDNSResponder") {
		t.Fatalf("the failure was not reported: %v", r.reports())
	}
}

// A recovery that finds no record flushes a stray anchor, and with it the
// resolver cache: a capture that died with no journal may have handed out fake
// addresses the cache still holds. A flush that failed on the anchor does not
// run it (the machine is not yet back to ordinary).
func TestRecoverWithNoRecordFlushesTheResolverCache(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) { c.FlushDNS = func() error { r.ev.add("dns.flush"); return nil } })
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if !r.ev.has("pf.flush") || !r.ev.has("dns.flush") {
		t.Fatalf("events %v", r.ev.list())
	}

	r = newRig(t, "", func(c *ManagerConfig) { c.FlushDNS = func() error { r.ev.add("dns.flush"); return nil } })
	r.pf.set("flush", errors.New("pf wedged"))
	_ = r.m.Recover(nil)
	if r.ev.has("dns.flush") {
		t.Fatalf("the cache was flushed though the anchor was not: %v", r.ev.list())
	}
}

type loadAnchorFilter struct {
	PF
	iface, lan         string
	gid                int
	loadAnchor, loaded string
	rulesAnchor        string
	rendered, readBack string
}

func (p *loadAnchorFilter) Render(iface string, gid int, lan string) (string, error) {
	p.iface, p.gid, p.lan = iface, gid, lan
	return "R", nil
}

func (p *loadAnchorFilter) Load(anchor, rules string) error {
	p.loadAnchor, p.loaded = anchor, rules
	return nil
}

func (p *loadAnchorFilter) Rules(anchor string) (string, error) {
	p.rulesAnchor = anchor
	return "B", nil
}

func (p *loadAnchorFilter) Verify(rendered, readBack string) error {
	p.rendered, p.readBack = rendered, readBack
	return nil
}

func TestLoadAnchorUsesFilterRender(t *testing.T) {
	filter := &loadAnchorFilter{}
	cfg := ManagerConfig{PF: filter, GatewayGID: 4242}
	m := &Manager{cfg: cfg}
	if err := m.loadAnchor("utun9", "bypass"); err != nil {
		t.Fatal(err)
	}
	if filter.iface != "utun9" || filter.gid != cfg.GatewayGID || filter.lan != "bypass" {
		t.Errorf("Render received (%q, %d, %q)", filter.iface, filter.gid, filter.lan)
	}
	if filter.loadAnchor != Anchor || filter.loaded != "R" || filter.rulesAnchor != Anchor {
		t.Errorf("Load received (%q, %q), Rules received %q", filter.loadAnchor, filter.loaded, filter.rulesAnchor)
	}
	if filter.rendered != "R" || filter.readBack != "B" {
		t.Errorf("Verify received (%q, %q)", filter.rendered, filter.readBack)
	}
}

// A reverse-path filter drops the capture's IPv6 replies unless a policy rule
// answers the lookup of their source; the rule goes in after every capture start
// (a stop's sweep removes it) and a failure to add it never fails the capture.
func TestManagerAddsTheReplyRuleAfterEveryCaptureStart(t *testing.T) {
	calls := 0
	r := newRig(t, "", func(c *ManagerConfig) {
		c.ReplyRule = func() error { calls++; return nil }
	})
	r.start()
	if calls != 1 {
		t.Fatalf("fresh start: %d calls", calls)
	}
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("second start: %d calls", calls)
	}

	r2 := newRig(t, "", func(c *ManagerConfig) {
		c.ReplyRule = func() error { return errors.New("ip: boom") }
	})
	if info := r2.start(); info.Phase != privileged.PhaseActive || !strings.Contains(r2.reports(), "IPv6 reply rule") {
		t.Fatalf("%+v %q", info, r2.reports())
	}
}

// bootRig is a broker restarted over a journal written under boot first, whose
// kernel now reports boot now; a "" first writes an old journal with no boot.
func bootRig(t *testing.T, first, now string) (old privileged.TUNInfo, r *rig) {
	t.Helper()
	f := newRig(t, "", func(c *ManagerConfig) { c.BootID = func() string { return first } })
	old = f.start()
	r = newRig(t, f.dir, func(c *ManagerConfig) {
		if now != "-" {
			c.BootID = func() string { return now }
		}
	})
	r.pf.rules = f.pf.loaded()
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatalf("not recovering: %+v", r.m.State())
	}
	return old, r
}

func TestTakeoverAfterARebootResumesForTheNewSession(t *testing.T) {
	_, r := bootRig(t, "boot-1", "boot-2")
	n := len(r.ev.list())
	info, err := r.m.Start(scope, "bbbbbbbbbbbb", spec("proxy", "respect-rules"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Phase != privileged.PhaseActive {
		t.Fatalf("phase %+v", info)
	}
	rec := r.record()
	if rec.Session != "bbbbbbbbbbbb" || rec.Boot != "boot-2" {
		t.Fatalf("journal %q %q", rec.Session, rec.Boot)
	}
	if !strings.Contains(r.reports(), "took over") {
		t.Fatalf("reports %q", r.reports())
	}
	for _, e := range r.ev.since(n) {
		if e == "pf.flush" || strings.HasPrefix(e, "pf.release") {
			t.Fatalf("the filter was lifted during the takeover: %v", r.ev.since(n))
		}
	}
}

func TestNoTakeoverWithoutAReboot(t *testing.T) {
	_, r := bootRig(t, "boot-1", "boot-1")
	_, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules"))
	if err == nil || !strings.Contains(err.Error(), "held for another session") || !strings.Contains(err.Error(), "given back in") {
		t.Fatalf("err %v", err)
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatalf("the original session cannot resume: %v", err)
	}
}

func TestNoTakeoverWhenTheBootIsUnknown(t *testing.T) {
	for name, c := range map[string][2]string{"old journal": {"", "boot-2"}, "no reader": {"boot-1", "-"}} {
		t.Run(name, func(t *testing.T) {
			_, r := bootRig(t, c[0], c[1])
			_, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules"))
			if err == nil || !strings.Contains(err.Error(), "held for another session") || !strings.Contains(err.Error(), "given back in") {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func TestFreshRecordsTheBoot(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) { c.BootID = func() string { return "boot-9" } })
	r.start()
	if got := r.record().Boot; got != "boot-9" {
		t.Fatalf("boot %q", got)
	}
}

func TestAnotherSessionWhileActiveIsRefusedPlainly(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	_, err := r.m.Start(scope, "sess-2", spec("proxy", "respect-rules"))
	if err == nil || err.Error() != "mode 3 is in use by another session" {
		t.Fatalf("err %v", err)
	}
}
