package tun

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// fakeRoute is route(8) as it behaves on macOS, measured as root in fix round 3:
// it exits 0 whether or not the routing socket accepted the change, and says what
// happened only in its output. An add of a route that exists prints "File
// exists", a delete of one that does not prints "not in table", a failure prints
// its reason, and the exit status is 0 each time. `get -ifscope` for an address
// with no scoped host route answers with the covering route (the subnet's), whose
// destination is not the address, except the gateway's own, which answers with its
// ARP entry: destination and interface as a pin has them, flags of a cloned
// neighbour entry (review I1).
type fakeRoute struct {
	mu    sync.Mutex
	ev    *events
	table map[string]bool // "iface address" of a scoped host route
	calls []string
	gw    string
	iface string
	// failAdd and failDelete make the change fail the way route(8) reports it:
	// an error in the output, the table unchanged, exit status 0.
	failAdd, failDelete bool
	// raceExists makes an add find the route already there, though the lookup
	// before it did not: another actor installed it in between.
	raceExists bool
	// shadow makes a lookup of a route that is in the table answer with the
	// neighbour entry cloned from it.
	shadow bool
}

func newFakeRoute(ev *events) *fakeRoute {
	return &fakeRoute{ev: ev, table: map[string]bool{}, gw: "10.50.0.1", iface: "en0"}
}

func (f *fakeRoute) has(addr, iface string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.table[iface+" "+addr]
}

func (f *fakeRoute) put(addr, iface string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.table[iface+" "+addr] = true
}

func (f *fakeRoute) setGateway(gw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gw = gw
}

func (f *fakeRoute) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeRoute) run(_ context.Context, _ string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := strings.Join(args, " ")
	f.calls = append(f.calls, a)
	switch {
	case a == "-n get default":
		return fmt.Sprintf("   route to: default\ndestination: default\n       mask: default\n    gateway: %s\n  interface: %s\n      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING,GLOBAL>\n", f.gw, f.iface), "", nil
	case strings.HasPrefix(a, "-n get -ifscope "):
		iface, addr := args[3], args[4]
		// The answers are real captures (testdata/route-get-scoped-*-darwin.txt, as
		// root on en0, gateway 10.50.0.1): our static route, the gateway's own ARP
		// entry (LLINFO, WASCLONED) which is there whenever the gateway has been
		// talked to, and the covering route for an address with neither.
		name := "covering"
		switch {
		case f.table[iface+" "+addr] && f.shadow:
			// Once traffic has used the pin the kernel's neighbour entry is cloned
			// from it, and the lookup answers with that entry, as it did in the first
			// real session of the final fix wave.
			name = "arp"
		case f.table[iface+" "+addr]:
			name = "pin"
		case addr == f.gw:
			name = "arp"
		}
		b, err := os.ReadFile("testdata/route-get-scoped-" + name + "-darwin.txt")
		if err != nil {
			panic(err)
		}
		return strings.ReplaceAll(string(b), "10.50.0.1", addr), "", nil
	case strings.HasPrefix(a, "-n add -net "):
		// -n add -net ADDR/32 -interface IF -ifscope IF -cloning
		addr, iface := strings.TrimSuffix(args[3], "/32"), args[5]
		switch {
		case f.failAdd:
			return "", fmt.Sprintf("route: writing to routing socket: Network is unreachable\nadd net %s: gateway %s: Network is unreachable\n", addr, iface), nil
		case f.table[iface+" "+addr] || f.raceExists:
			f.table[iface+" "+addr] = true
			return "", fmt.Sprintf("route: writing to routing socket: File exists\nadd net %s: gateway %s: File exists\n", addr, iface), nil
		}
		f.table[iface+" "+addr] = true
		f.ev.add("route.add:" + addr)
		return fmt.Sprintf("add net %s: gateway %s\n", addr, iface), "", nil
	case strings.HasPrefix(a, "-n delete -net "):
		// -n delete -net ADDR/32 -ifscope IF
		addr, iface := strings.TrimSuffix(args[3], "/32"), args[5]
		switch {
		case f.failDelete:
			return "", fmt.Sprintf("route: writing to routing socket: Operation not permitted\ndelete net %s: Operation not permitted\n", addr), nil
		case !f.table[iface+" "+addr]:
			return "", fmt.Sprintf("route: writing to routing socket: not in table\ndelete net %s: not in table\n", addr), nil
		}
		delete(f.table, iface+" "+addr)
		f.ev.add("route.del:" + addr)
		return fmt.Sprintf("delete net %s\n", addr), "", nil
	}
	return "", "unexpected route call: " + a, fmt.Errorf("exit 64")
}

func pinFuncs(f *fakeRoute) (PinFunc, UnpinFunc) { return GatewayPin(f.run) }

func TestGatewayPinAddsAndVerifiesTheScopedRoute(t *testing.T) {
	f := newFakeRoute(&events{})
	pin, unpin := pinFuncs(f)
	got, err := pin(addrs(t, "8.8.8.8", "10.50.0.1"))
	if err != nil || got == nil {
		t.Fatalf("pin %+v err %v", got, err)
	}
	if *got != (ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true}) {
		t.Fatalf("pin %+v", *got)
	}
	// The default route, a look for an existing route, the add, the read-back.
	want := "-n get default|-n get -ifscope en0 10.50.0.1|-n add -net 10.50.0.1/32 -interface en0 -ifscope en0 -cloning|-n get -ifscope en0 10.50.0.1"
	if strings.Join(f.callList(), "|") != want {
		t.Fatalf("calls %q, want %q", f.callList(), want)
	}
	if !f.has("10.50.0.1", "en0") {
		t.Fatal("the route is not in the table")
	}
	f.calls = nil
	if err := unpin(*got); err != nil {
		t.Fatal(err)
	}
	// The delete, and a second one that route answers with "not in table".
	want = "-n delete -net 10.50.0.1/32 -ifscope en0|-n delete -net 10.50.0.1/32 -ifscope en0"
	if strings.Join(f.callList(), "|") != want {
		t.Fatalf("undo calls %q, want %q", f.callList(), want)
	}
	if f.has("10.50.0.1", "en0") {
		t.Fatal("the route is still in the table")
	}
	// A route already gone is gone: the one delete says "not in table" and is fine.
	f.calls = nil
	if err := unpin(*got); err != nil {
		t.Fatal(err)
	}
	if len(f.callList()) != 1 {
		t.Fatalf("calls for a route that was not there: %q", f.callList())
	}
}

func TestGatewayPinLeavesOtherCasesAlone(t *testing.T) {
	type tc struct {
		resolvers []netip.Addr
		mutate    func(*fakeRoute)
		def       string
	}
	for name, c := range map[string]tc{
		"gateway is not a resolver": {addrs(t, "8.8.8.8"), nil, ""},
		"no resolvers":              {nil, nil, ""},
		"default is a utun":         {addrs(t, "10.50.0.1"), func(f *fakeRoute) { f.iface = "utun4" }, ""},
		"bad interface name":        {addrs(t, "10.50.0.1"), func(f *fakeRoute) { f.iface = "en0; rm" }, ""},
		"gateway is a zone":         {addrs(t, "10.50.0.1"), func(f *fakeRoute) { f.gw = "fe80::1%en0" }, ""},
		"gateway is not an address": {addrs(t, "10.50.0.1"), func(f *fakeRoute) { f.gw = "link#14" }, ""},
	} {
		f := newFakeRoute(&events{})
		if c.mutate != nil {
			c.mutate(f)
		}
		pin, _ := pinFuncs(f)
		got, err := pin(c.resolvers)
		if got != nil || err != nil {
			t.Errorf("%s: pin %+v err %v", name, got, err)
		}
		for _, call := range f.callList() {
			if strings.Contains(call, " add ") {
				t.Errorf("%s: %q", name, call)
			}
		}
	}
	// A default route that cannot be read is an error, not a silent skip.
	bad := func(context.Context, string, ...string) (string, string, error) {
		return "", "no", fmt.Errorf("exit 1")
	}
	pin, _ := GatewayPin(bad)
	if got, err := pin(addrs(t, "10.50.0.1")); got != nil || err == nil {
		t.Fatalf("an unreadable default route: %+v %v", got, err)
	}
	// A route output with no gateway or interface line pins nothing.
	none := func(context.Context, string, ...string) (string, string, error) { return "  interface: en0\n", "", nil }
	pin, _ = GatewayPin(none)
	if got, err := pin(addrs(t, "10.50.0.1")); got != nil || err != nil {
		t.Fatalf("no gateway line: %+v %v", got, err)
	}
}

// route(8) exits 0 when the routing socket refuses an add, so the exit status
// proves nothing (review R3). The pin reads the route back, and a route that is
// not there is an error and is not journalled.
func TestGatewayPinNeedsTheRouteToBeThere(t *testing.T) {
	f := newFakeRoute(&events{})
	f.failAdd = true
	pin, _ := pinFuncs(f)
	got, err := pin(addrs(t, "10.50.0.1"))
	if got != nil || err == nil || !strings.Contains(err.Error(), "Network is unreachable") {
		t.Fatalf("a refused add: %+v %v", got, err)
	}
	// An exec failure of the add itself is an error too.
	run := func(_ context.Context, _ string, args ...string) (string, string, error) {
		if len(args) > 1 && args[1] == "add" {
			return "", "bad", fmt.Errorf("exit 1")
		}
		return f.run(context.Background(), "", args...)
	}
	pin, _ = GatewayPin(run)
	if got, err := pin(addrs(t, "10.50.0.1")); got != nil || err == nil {
		t.Fatalf("a failed add: %+v %v", got, err)
	}
	// And an error reading the route back.
	run = func(_ context.Context, _ string, args ...string) (string, string, error) {
		if len(args) > 2 && args[1] == "get" && args[2] == "-ifscope" {
			return "", "weird", fmt.Errorf("exit 1")
		}
		return f.run(context.Background(), "", args...)
	}
	f.failAdd = false
	pin, _ = GatewayPin(run)
	if got, err := pin(addrs(t, "10.50.0.1")); got != nil || err == nil {
		t.Fatalf("an unreadable lookup: %+v %v", got, err)
	}
}

// unreadableAfterAdd is f with a route that cannot be read back once an add was
// made: the lookup before the add works, the one after it does not run.
func unreadableAfterAdd(f *fakeRoute) Runner {
	added := false
	return func(ctx context.Context, in string, args ...string) (string, string, error) {
		if len(args) > 1 && args[1] == "add" {
			added = true
		}
		if added && len(args) > 2 && args[1] == "get" && args[2] == "-ifscope" {
			return "", "", fmt.Errorf("fork/exec /sbin/route: resource temporarily unavailable")
		}
		return f.run(ctx, in, args...)
	}
}

// An add that route(8) accepted and that could not be read back is a route of
// ours all the same: it comes back with the error, so that it is journalled and
// taken away. One that route(8) refused is not, and neither is one that was there.
func TestGatewayPinReturnsARouteItCouldNotCheck(t *testing.T) {
	f := newFakeRoute(&events{})
	pin, unpin := GatewayPin(unreadableAfterAdd(f))
	got, err := pin(addrs(t, "10.50.0.1"))
	if err == nil || !strings.Contains(err.Error(), "could not be checked") {
		t.Fatalf("err = %v", err)
	}
	if got == nil || *got != (ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true}) {
		t.Fatalf("the added route was not returned: %+v", got)
	}
	if err := unpin(*got); err != nil || f.has("10.50.0.1", "en0") {
		t.Fatalf("unpin: %v, still there %v", err, f.has("10.50.0.1", "en0"))
	}
	for name, edit := range map[string]func(*fakeRoute){
		"refused": func(f *fakeRoute) { f.failAdd = true },
		"exists":  func(f *fakeRoute) { f.raceExists = true },
	} {
		f := newFakeRoute(&events{})
		edit(f)
		pin, _ := GatewayPin(unreadableAfterAdd(f))
		if got, err := pin(addrs(t, "10.50.0.1")); got != nil || err == nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

// A route for the gateway scoped to its interface that is already there is not
// ours, whoever made it (macOS's own IPMonitor installs one on some networks):
// it is not journalled as added and not deleted, ever.
func TestGatewayPinNeverClaimsARouteItDidNotAdd(t *testing.T) {
	t.Run("there before", func(t *testing.T) {
		f := newFakeRoute(&events{})
		f.put("10.50.0.1", "en0")
		pin, _ := pinFuncs(f)
		got, err := pin(addrs(t, "10.50.0.1"))
		if got != nil || err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("pin %+v err %v", got, err)
		}
		for _, c := range f.callList() {
			if strings.Contains(c, " add ") || strings.Contains(c, "delete") {
				t.Fatalf("touched a route that was not ours: %q", c)
			}
		}
		if !f.has("10.50.0.1", "en0") {
			t.Fatal("the route went")
		}
	})
	t.Run("appears between the lookup and the add", func(t *testing.T) {
		f := newFakeRoute(&events{})
		f.raceExists = true
		pin, _ := pinFuncs(f)
		got, err := pin(addrs(t, "10.50.0.1"))
		if got != nil || err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("pin %+v err %v", got, err)
		}
		for _, c := range f.callList() {
			if strings.Contains(c, "delete") {
				t.Fatalf("deleted a route that was not ours: %q", c)
			}
		}
	})
	t.Run("unpin of a route not marked added", func(t *testing.T) {
		f := newFakeRoute(&events{})
		f.put("10.50.0.1", "en0")
		_, unpin := pinFuncs(f)
		if err := unpin(ScopedRoute{Address: "10.50.0.1", Interface: "en0"}); err != nil {
			t.Fatal(err)
		}
		if len(f.callList()) != 0 || !f.has("10.50.0.1", "en0") {
			t.Fatalf("a route not marked added was touched: %q", f.callList())
		}
	})
}

func TestGatewayUnpinChecksTheResult(t *testing.T) {
	f := newFakeRoute(&events{})
	pin, unpin := pinFuncs(f)
	got, err := pin(addrs(t, "10.50.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	f.failDelete = true
	if err := unpin(*got); err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("a refused delete passed as done: %v", err)
	}
	f.failDelete = false
	// An exec failure, and an unreadable lookup.
	run := func(_ context.Context, _ string, args ...string) (string, string, error) {
		if len(args) > 1 && args[1] == "delete" {
			return "", "bad", fmt.Errorf("exit 1")
		}
		return f.run(context.Background(), "", args...)
	}
	_, unpin2 := GatewayPin(run)
	if err := unpin2(*got); err == nil {
		t.Fatal("a failed delete passed as done")
	}
	run = func(context.Context, string, ...string) (string, string, error) {
		return "", "weird", fmt.Errorf("exit 1")
	}
	_, unpin3 := GatewayPin(run)
	if err := unpin3(*got); err == nil {
		t.Fatal("an unreadable lookup passed as done")
	}
	// A route absent from the table reads as such even when route says so by
	// failing: "not in table".
	run = func(context.Context, string, ...string) (string, string, error) {
		return "", "route: writing to routing socket: not in table", fmt.Errorf("exit 1")
	}
	_, unpin4 := GatewayPin(run)
	if err := unpin4(*got); err != nil {
		t.Fatalf("a route that is not in the table: %v", err)
	}
	// What a journal names is checked before it reaches argv.
	for name, r := range map[string]ScopedRoute{
		"not an address": {Address: "10.50.0.1; rm", Interface: "en0", Added: true},
		"a zone":         {Address: "fe80::1%en0", Interface: "en0", Added: true},
		"a utun":         {Address: "10.50.0.1", Interface: "utun4", Added: true},
		"a bad name":     {Address: "10.50.0.1", Interface: "en0 -x", Added: true},
	} {
		f.calls = nil
		if err := unpin(r); err == nil || len(f.callList()) != 0 {
			t.Errorf("%s: err %v, calls %q", name, err, f.callList())
		}
	}
}

// ---- the Manager keeps the pin in its journal and removes it on every path ----

// pinning wires a fakeRoute into a rig's Manager: the resolver list names the
// gateway, as it does on a home network.
func pinning(f *fakeRoute) func(*ManagerConfig) {
	return func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) {
			f.mu.Lock()
			gw := f.gw
			f.mu.Unlock()
			return []netip.Addr{netip.MustParseAddr(gw)}, nil
		}
		c.PinGateway, c.UnpinGateway = GatewayPin(f.run)
	}
}

func journalledPin(t *testing.T, r *rig) *ScopedRoute {
	t.Helper()
	rec := r.record()
	if rec == nil {
		t.Fatal("no record")
	}
	return rec.Pin
}

var gwPin = ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true}

// crashedPinned leaves what a broker that died while active would: an active
// record with the pin in it, the route in the table, and a fresh broker's rig
// over the same state.
func crashedPinned(t *testing.T, f *fakeRoute, edit func(*ManagerConfig)) *rig {
	t.Helper()
	first := newRig(t, "", pinning(f))
	first.start()
	if p := journalledPin(t, first); p == nil || *p != gwPin {
		t.Fatalf("the active record carries pin %+v", p)
	}
	r := newRig(t, first.dir, func(c *ManagerConfig) {
		pinning(f)(c)
		if edit != nil {
			edit(c)
		}
	})
	r.pf.rules = first.pf.loaded()
	if !f.has("10.50.0.1", "en0") {
		t.Fatal("the crashed broker's route is gone already")
	}
	return r
}

type loadSpy struct {
	*fakePF
	onLoad func(rules string)
}

func (s *loadSpy) Load(anchor, rules string) error {
	if s.onLoad != nil {
		s.onLoad(rules)
	}
	return s.fakePF.Load(anchor, rules)
}

// The pin is in the record as soon as it exists, before the anchor is reloaded
// and before capture-up is journalled: a crash anywhere after that finds it.
func TestManagerJournalsThePinRightAway(t *testing.T) {
	f := newFakeRoute(&events{})
	var r *rig
	var seen *ScopedRoute
	var phase Step
	r = newRig(t, "", pinning(f))
	// The spy wraps the rig's PF, which exists only now.
	spy := &loadSpy{fakePF: r.pf, onLoad: func(rules string) {
		if utunOf(rules) != "none" && seen == nil {
			rec, err := Load(r.dir)
			if err != nil || rec == nil {
				t.Errorf("the record at the utun load: %v %v", rec, err)
				return
			}
			seen, phase = rec.Pin, rec.Phase
		}
	}}
	r.m.cfg.PF = spy
	r.start()
	if seen == nil || *seen != gwPin || phase != FilterUp {
		t.Fatalf("at the load that follows the pin the record had pin %+v at %s", seen, phase)
	}
}

func TestManagerRemovesThePinOnEveryTeardownPath(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		r.start()
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") || r.record() != nil {
			t.Fatal("a stop left the route or the record")
		}
	})
	t.Run("start fails after the pin", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		// The first load (no utun) must pass for the capture to start at all; the
		// second, which follows the pin, is refused.
		r.pf.set("load2", fmt.Errorf("pf refused"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("started")
		}
		if f.has("10.50.0.1", "en0") {
			t.Fatal("a rolled-back start left the route")
		}
	})
	t.Run("grace expiry", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		r.waitPhase(privileged.PhaseOff)
		if f.has("10.50.0.1", "en0") {
			t.Fatal("the grace end left the crashed broker's route")
		}
	})
	t.Run("recover with the owner gone", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, nil)
		if err := r.m.Recover(func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") || r.m.State().Phase != privileged.PhaseOff {
			t.Fatalf("recover left the route: %v", r.m.State())
		}
	})
	t.Run("recover finds a teardown in progress", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, nil)
		// The crash came after "stopping" was journalled and before the route went.
		rec := r.record()
		rec.Phase = Stopping
		j, err := Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Advance(*rec); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") {
			t.Fatal("a recovered teardown left the route")
		}
	})
	t.Run("crash before capture-up", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		// A record as the broker leaves it when it dies after the pin: filter-up,
		// the pin and the utun journalled, capture-up not.
		j, err := Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		rec := Record{Session: sess, OwnerUID: -1, Phase: Preparing, Spec: spec("proxy", "respect-rules")}
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
		rec.Phase, rec.PFToken, rec.Interface, rec.Pin = FilterUp, "1234", "utun4", &gwPin
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
		f.put("10.50.0.1", "en0")
		r.pf.rules = "pass out quick on lo0 all no state\nblock return out quick inet all\nblock return out quick inet6 all\n"
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") || r.record() != nil {
			t.Fatal("recovery of a filter-up record left the route")
		}
	})
	t.Run("orphan sweep then retry", func(t *testing.T) {
		f := newFakeRoute(&events{})
		first := newRig(t, "", pinning(f))
		first.start()
		// The crash came with a teardown under way: the retry after the sweep
		// finishes it, route included.
		rec := first.record()
		rec.Phase = Stopping
		j, err := Open(first.dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Advance(*rec); err != nil {
			t.Fatal(err)
		}
		unixPS(t)
		r := newRig(t, first.dir, func(c *ManagerConfig) {
			pinning(f)(c)
			c.CaptureCore, c.CaptureDir, c.PS = testCore, testDir, psSays(psOutput, nil)
		})
		s := &sweepSeams{alive: map[int]bool{412: true, 418: true}}
		s.install(t, r.ev)
		r.pf.rules = first.pf.loaded()
		s.setStubborn(true)
		if err := r.m.Recover(nil); err == nil {
			t.Fatal("recovered with a core alive")
		}
		if !f.has("10.50.0.1", "en0") {
			t.Fatal("the route went while the filter is all that guards the machine")
		}
		s.setStubborn(false)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
		if f.has("10.50.0.1", "en0") || r.record() != nil {
			t.Fatal("the retried restore left the route")
		}
	})
	t.Run("restore retried after a failed teardown", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		r.start()
		r.pf.set("flush", fmt.Errorf("pf wedged"))
		if err := r.m.Stop(scope); err == nil {
			t.Fatal("stopped")
		}
		// The route went with the capture, before the flush failed, and the record
		// no longer names it: a retry has nothing to remove and does not err.
		if f.has("10.50.0.1", "en0") {
			t.Fatal("route left after the capture stopped")
		}
		if p := journalledPin(t, r); p != nil {
			t.Fatalf("a removed route is still journalled: %+v", p)
		}
		r.pf.set("flush", nil)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
	})
}

// A resume replaces the pin: the old one is removed (it may be another
// network's, left by a crashed broker), the new one added and journalled.
func TestManagerResumeReplacesThePin(t *testing.T) {
	t.Run("same network", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, nil)
		f.ev = r.ev
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if !f.has("10.50.0.1", "en0") {
			t.Fatal("the resumed capture has no pin")
		}
		if p := journalledPin(t, r); p == nil || *p != gwPin {
			t.Fatalf("journalled %+v", p)
		}
		l := strings.Join(r.ev.list(), ",")
		if !strings.Contains(l, "route.del:10.50.0.1,") || !strings.Contains(l, "route.add:10.50.0.1") ||
			strings.Index(l, "route.del") > strings.Index(l, "route.add") {
			t.Fatalf("the old pin must go before the new one is added: %s", l)
		}
	})
	t.Run("new gateway", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, nil)
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		f.setGateway("192.168.1.1")
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") || !f.has("192.168.1.1", "en0") {
			t.Fatalf("table after a resume on a new gateway: %v", f.table)
		}
		if p := journalledPin(t, r); p == nil || p.Address != "192.168.1.1" {
			t.Fatalf("journalled %+v", p)
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 {
			t.Fatalf("a stop left %v", f.table)
		}
	})
	t.Run("new network that needs no pin", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, func(c *ManagerConfig) {
			c.Resolvers = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil }
		})
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 || journalledPin(t, r) != nil {
			t.Fatalf("the old network's pin survived: %v %+v", f.table, journalledPin(t, r))
		}
	})
	t.Run("retry after a crash of the core", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		r.start()
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 1 || !f.has("10.50.0.1", "en0") {
			t.Fatalf("table %v", f.table)
		}
		if p := journalledPin(t, r); p == nil || *p != gwPin {
			t.Fatalf("journalled %+v", p)
		}
	})
}

// A route that was already there is not ours: not journalled as added, not
// deleted by the stop. A refused add is reported, journals nothing and does not
// fail the capture.
func TestManagerOnlyJournalsWhatItAdded(t *testing.T) {
	t.Run("already there", func(t *testing.T) {
		f := newFakeRoute(&events{})
		f.put("10.50.0.1", "en0")
		r := newRig(t, "", pinning(f))
		if info := r.start(); info.Phase != privileged.PhaseActive {
			t.Fatalf("%+v", info)
		}
		if journalledPin(t, r) != nil || !strings.Contains(r.reports(), "already exists") {
			t.Fatalf("pin %+v, reports %q", journalledPin(t, r), r.reports())
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if !f.has("10.50.0.1", "en0") {
			t.Fatal("the stop deleted a route it had not added")
		}
	})
	t.Run("refused", func(t *testing.T) {
		f := newFakeRoute(&events{})
		f.failAdd = true
		r := newRig(t, "", pinning(f))
		if info := r.start(); info.Phase != privileged.PhaseActive {
			t.Fatalf("%+v", info)
		}
		if journalledPin(t, r) != nil || !strings.Contains(r.reports(), "Network is unreachable") {
			t.Fatalf("pin %+v, reports %q", journalledPin(t, r), r.reports())
		}
	})
	// One that was added and could not be read back is reported and journalled, so
	// the stop takes it away.
	t.Run("added and not checked", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", func(c *ManagerConfig) {
			pinning(f)(c)
			c.PinGateway, c.UnpinGateway = GatewayPin(unreadableAfterAdd(f))
		})
		if info := r.start(); info.Phase != privileged.PhaseActive {
			t.Fatalf("%+v", info)
		}
		if p := journalledPin(t, r); p == nil || *p != gwPin || !strings.Contains(r.reports(), "is not confirmed") {
			t.Fatalf("pin %+v, reports %q", p, r.reports())
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if f.has("10.50.0.1", "en0") {
			t.Fatal("the stop left the route")
		}
	})
	t.Run("delete refused at the stop", func(t *testing.T) {
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		r.start()
		f.failDelete = true
		if err := r.m.Stop(scope); err != nil {
			t.Fatalf("a route left behind failed the restore: %v", err)
		}
		if r.m.State().Phase != privileged.PhaseOff || !strings.Contains(r.reports(), "10.50.0.1") ||
			!strings.Contains(r.reports(), "not removed") {
			t.Fatalf("phase %v, reports %q", r.m.State().Phase, r.reports())
		}
	})
}

// A broker that goes away on purpose leaves the route in the record for the next
// one, as it leaves the filter.
func TestShutdownLeavesThePinForTheNextBroker(t *testing.T) {
	f := newFakeRoute(&events{})
	r := newRig(t, "", pinning(f))
	r.start()
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if !f.has("10.50.0.1", "en0") {
		t.Fatal("shutdown removed the route")
	}
	if p := journalledPin(t, r); p == nil || *p != gwPin {
		t.Fatalf("journalled %+v", p)
	}
}
