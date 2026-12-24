package tun

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// fakeTable is the part of macOS's routing table that decides whether the
// default gateway can be reached: the default route, and the exact /32 net route
// for the gateway. The answers are captures from a macOS 27.3.1 guest
// (testdata/route-get-net-*-darwin.txt); as in fakeRoute, a refusal is only
// printed and the exit status stays 0.
type fakeTable struct {
	mu    sync.Mutex
	gw    string
	iface string
	// exact is what holds the gateway's /32: "" nothing, "system" the route macOS
	// keeps, "capture" the capture core's own, "pin" only the scoped one.
	exact string
	calls []string
	// leaves counts down the lookups the capture's own route outlives its core by.
	leaves int
	// refuse makes an add fail as route(8) reports it; race makes it find the
	// route there, put back by the system in between.
	refuse, race bool
	// broken makes every call whose arguments contain it fail to run.
	broken string
}

func newFakeTable() *fakeTable {
	return &fakeTable{gw: "192.168.64.1", iface: "en0", exact: "system"}
}

func (f *fakeTable) set(edit func(*fakeTable)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f)
}

func (f *fakeTable) held() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exact
}

func (f *fakeTable) adds() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.HasPrefix(c, "-n add") {
			n++
		}
	}
	return n
}

func (f *fakeTable) run(_ context.Context, _ string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := strings.Join(args, " ")
	f.calls = append(f.calls, a)
	if f.broken != "" && strings.Contains(a, f.broken) {
		return "", "route: no", errors.New("exit status 71")
	}
	answer := func(name string) string {
		b, err := os.ReadFile("testdata/route-get-net-" + name + "-darwin.txt")
		if err != nil {
			panic(err)
		}
		return strings.ReplaceAll(strings.ReplaceAll(string(b), "192.168.64.1", f.gw), "en0", f.iface)
	}
	switch a {
	case "-n get default":
		if f.gw == "" {
			return "", "route: writing to routing socket: not in table\n", nil
		}
		return "   route to: default\ndestination: default\n       mask: default\n    gateway: " + f.gw + "\n  interface: " + f.iface +
			"\n      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING,GLOBAL>\n", "", nil
	case "-n get -net " + f.gw + "/32":
		switch f.exact {
		case "system":
			return answer("system"), "", nil
		case "pin":
			return strings.Replace(answer("system"), "STATIC>", "STATIC,IFSCOPE>", 1), "", nil
		case "capture":
			if f.leaves--; f.leaves == 0 {
				f.exact = ""
			}
			return "   route to: " + f.gw + "\ndestination: " + f.gw + "\n       mask: 255.255.255.255\n    gateway: 172.19.0.1\n  interface: utun4\n      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING>\n", "", nil
		}
		return answer("absent"), "", nil
	case "-n add -net " + f.gw + "/32 -interface " + f.iface + " -cloning":
		switch {
		case f.refuse:
			return "", "route: writing to routing socket: Network is unreachable\n", nil
		case f.race:
			f.exact = "system"
			return "add net " + f.gw + ": gateway " + f.iface + ": File exists\n", "route: writing to routing socket: File exists\n", nil
		}
		f.exact = "system"
		return "add net " + f.gw + ": gateway " + f.iface + "\n", "", nil
	}
	return "", "unexpected route call: " + a, errors.New("exit 64")
}

func quickGatewayRoute(t *testing.T) {
	t.Helper()
	old := gatewayRouteWait
	gatewayRouteWait = time.Millisecond
	t.Cleanup(func() { gatewayRouteWait = old })
}

var sysGW = GatewayRoute{Address: "192.168.64.1", Interface: "en0"}

func TestFindGatewayRoute(t *testing.T) {
	rs := func(a ...string) (out []netip.Addr) {
		for _, s := range a {
			out = append(out, netip.MustParseAddr(s))
		}
		return out
	}
	for _, c := range []struct {
		name string
		edit func(*fakeTable)
		rs   []netip.Addr
		want *GatewayRoute
		err  string
	}{
		{name: "macOS keeps one and the capture will replace it", rs: rs("8.8.8.8", "192.168.64.1"), want: &sysGW},
		{name: "the router is no resolver, so nothing replaces it", rs: rs("8.8.8.8")},
		{name: "no resolver is routed"},
		{name: "macOS keeps none", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.exact = "" }},
		{name: "only the pin is there", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.exact = "pin" }},
		{name: "a capture's own is there", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.exact, f.leaves = "capture", 9 }},
		{name: "no network", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.gw = "" }},
		{name: "the default route goes through a tunnel", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.iface = "utun3" }},
		{name: "an IPv6 router", rs: rs("fd00::1"), edit: func(f *fakeTable) { f.gw = "fd00::1" }},
		{name: "the default route cannot be read", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.broken = "default" }, err: "default"},
		{name: "the route cannot be read", rs: rs("192.168.64.1"), edit: func(f *fakeTable) { f.broken = "-net" }, err: "192.168.64.1/32"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeTable()
			if c.edit != nil {
				c.edit(f)
			}
			find, _ := SystemGatewayRoute(f.run)
			got, err := find(c.rs)
			if (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want %q", err, c.err)
			}
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			if f.adds() != 0 {
				t.Fatalf("a look changed the table: %v", f.calls)
			}
		})
	}
}

func TestRestoreGatewayRoute(t *testing.T) {
	quickGatewayRoute(t)
	for _, c := range []struct {
		name string
		edit func(*fakeTable)
		give *GatewayRoute
		held string // what holds the gateway's /32 afterwards
		adds int
		err  string
	}{
		{name: "it is gone", edit: func(f *fakeTable) { f.exact = "" }, held: "system", adds: 1},
		{name: "only the pin is there", edit: func(f *fakeTable) { f.exact = "pin" }, held: "system", adds: 1},
		{name: "macOS put it back itself", held: "system"},
		{name: "macOS puts it back at the same moment", edit: func(f *fakeTable) { f.exact, f.race = "", true }, held: "system", adds: 1},
		{name: "the capture's own is still on its way out", edit: func(f *fakeTable) { f.exact, f.leaves = "capture", 3 }, held: "system", adds: 1},
		{name: "the capture's own stays", edit: func(f *fakeTable) { f.exact, f.leaves = "capture", 1000 }, held: "capture", err: "utun4"},
		{name: "another network by now", edit: func(f *fakeTable) { f.gw, f.exact = "10.0.0.1", "" }},
		{name: "another interface by now", edit: func(f *fakeTable) { f.iface, f.exact = "en7", "" }},
		{name: "no network by now", edit: func(f *fakeTable) { f.gw, f.exact = "", "" }},
		{name: "refused", edit: func(f *fakeTable) { f.exact, f.refuse = "", true }, adds: gatewayRouteTries, err: "Network is unreachable"},
		{name: "the default route cannot be read", edit: func(f *fakeTable) { f.exact, f.broken = "", "default" }, err: "default"},
		{name: "the route cannot be read", edit: func(f *fakeTable) { f.exact, f.broken = "", "get -net" }, err: "get -net"},
		{name: "route does not run", edit: func(f *fakeTable) { f.exact, f.broken = "", "add" }, adds: 1, err: "route add"},
		{name: "not an address", give: &GatewayRoute{Address: "-host", Interface: "en0"}, held: "system", err: "not one"},
		{name: "not a physical interface", give: &GatewayRoute{Address: "192.168.64.1", Interface: "utun4"}, held: "system", err: "not one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeTable()
			if c.edit != nil {
				c.edit(f)
			}
			give := sysGW
			if c.give != nil {
				give = *c.give
			}
			_, restore := SystemGatewayRoute(f.run)
			err := restore(give)
			if (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want %q", err, c.err)
			}
			if f.held() != c.held || f.adds() != c.adds {
				t.Fatalf("held by %q after %d adds, want %q after %d: %v", f.held(), f.adds(), c.held, c.adds, f.calls)
			}
		})
	}
}

// clobbering wires a fakeTable into a rig's Manager, with a capture that does to
// it what sing-box does: its host route for the resolver takes the place of the
// one macOS keeps, and is gone with the core.
func clobbering(f *fakeTable) func(*ManagerConfig) {
	return func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.64.1")}, nil }
		c.FindGatewayRoute, c.RestoreGatewayRoute = SystemGatewayRoute(f.run)
		inner := c.NewCapture
		c.NewCapture = func() Capture { return &clobberCap{Capture: inner(), f: f} }
	}
}

type clobberCap struct {
	Capture
	f *fakeTable
}

func (c *clobberCap) Start(cfg []byte) (string, error) {
	iface, err := c.Capture.Start(cfg)
	c.f.set(func(f *fakeTable) { f.exact, f.leaves = "capture", 1000 })
	return iface, err
}

func (c *clobberCap) Stop() error {
	err := c.Capture.Stop()
	c.f.set(func(f *fakeTable) { f.exact = "" })
	return err
}

func TestManagerPutsTheGatewayRouteBack(t *testing.T) {
	quickGatewayRoute(t)
	started := func(t *testing.T) (*fakeTable, *rig) {
		t.Helper()
		f := newFakeTable()
		r := newRig(t, "", clobbering(f))
		r.start()
		if rec := r.record(); rec == nil || rec.GatewayRoute == nil || *rec.GatewayRoute != sysGW {
			t.Fatalf("the active record: %+v", rec)
		}
		if f.held() != "capture" {
			t.Fatalf("the capture did not take the route: %q", f.held())
		}
		return f, r
	}
	back := func(t *testing.T, f *fakeTable, r *rig) {
		t.Helper()
		if f.held() != "system" || r.reports() != "" {
			t.Fatalf("the gateway's route is held by %q; reports %q", f.held(), r.reports())
		}
	}
	t.Run("a stop", func(t *testing.T) {
		f, r := started(t)
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		back(t, f, r)
	})
	t.Run("the owner gone", func(t *testing.T) {
		f, r := started(t)
		r.m.OwnerGone(scope)
		back(t, f, r)
	})
	t.Run("a start that fails after the capture is up", func(t *testing.T) {
		f := newFakeTable()
		r := newRig(t, "", clobbering(f))
		r.m.cfg.PF = &loadSpy{fakePF: r.pf, onLoad: func(rules string) {
			if strings.Contains(rules, "utun4") {
				r.pf.set("load", errors.New("pf refused"))
			}
		}}
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("started")
		}
		back(t, f, r)
	})
	t.Run("the core killed, retried, then stopped", func(t *testing.T) {
		f, r := started(t)
		f.set(func(f *fakeTable) { f.exact = "" })
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if rec := r.record(); rec == nil || rec.GatewayRoute == nil || *rec.GatewayRoute != sysGW {
			t.Fatalf("a retry forgot the route: %+v", rec)
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if f.held() != "system" {
			t.Fatalf("held by %q", f.held())
		}
	})
	t.Run("a retry on another network takes that one's", func(t *testing.T) {
		f, r := started(t)
		f.set(func(f *fakeTable) { f.gw, f.exact = "10.0.0.1", "system" })
		r.m.cfg.Resolvers = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil }
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		want := GatewayRoute{Address: "10.0.0.1", Interface: "en0"}
		if rec := r.record(); rec == nil || rec.GatewayRoute == nil || *rec.GatewayRoute != want {
			t.Fatalf("the record after the retry: %+v", rec)
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if f.held() != "system" {
			t.Fatalf("held by %q", f.held())
		}
	})
	t.Run("a broker that died, and the session with it", func(t *testing.T) {
		f, r := started(t)
		f.set(func(f *fakeTable) { f.exact = "" })
		second := newRig(t, r.dir, clobbering(f))
		second.pf.rules = r.pf.loaded()
		if err := second.m.Recover(func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		back(t, f, second)
	})
	t.Run("a teardown retried past the capture's end", func(t *testing.T) {
		f, r := started(t)
		r.pf.set("flush", errors.New("pf wedged"))
		if err := r.m.Stop(scope); err == nil {
			t.Fatal("stopped")
		}
		f.set(func(f *fakeTable) { f.exact = "" })
		r.pf.set("flush", nil)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
		if f.held() != "system" {
			t.Fatalf("held by %q", f.held())
		}
	})
}

// The route is a convenience to the network after the capture, never a reason to
// refuse one or to keep the machine closed.
func TestManagerGoesOnWithoutTheGatewayRoute(t *testing.T) {
	quickGatewayRoute(t)
	t.Run("it cannot be read", func(t *testing.T) {
		f := newFakeTable()
		f.broken = "get -net"
		r := newRig(t, "", clobbering(f))
		r.start()
		if rec := r.record(); rec == nil || rec.GatewayRoute != nil || !strings.Contains(r.reports(), "will not be put back") {
			t.Fatalf("record %+v, reports %q", rec, r.reports())
		}
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("it cannot be put back", func(t *testing.T) {
		f := newFakeTable()
		r := newRig(t, "", clobbering(f))
		r.start()
		f.set(func(f *fakeTable) { f.refuse = true })
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if got := r.reports(); r.record() != nil || !strings.Contains(got, "route -n add -net 192.168.64.1/32 -interface en0 -cloning") {
			t.Fatalf("record %+v, reports %q", r.record(), got)
		}
	})
	t.Run("a retry whose record cannot be written stays blocked", func(t *testing.T) {
		if os.Getuid() == 0 || runtime.GOOS == "windows" {
			t.Skip("a directory's mode does not stop a write here")
		}
		f := newFakeTable()
		r := newRig(t, "", clobbering(f))
		r.start()
		f.set(func(f *fakeTable) { f.gw, f.exact = "10.0.0.1", "system" })
		r.m.cfg.Resolvers = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil }
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		if err := os.Chmod(r.dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || r.m.phase() != privileged.PhaseBlocked {
			t.Fatalf("err %v, phase %v", err, r.m.phase())
		}
		if f.held() != "system" {
			t.Fatalf("a capture was started over a route nothing recorded: %q", f.held())
		}
	})
}
