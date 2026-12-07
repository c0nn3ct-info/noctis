package tun

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

func addrs(t *testing.T, in ...string) []netip.Addr {
	t.Helper()
	var out []netip.Addr
	for _, s := range in {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func str(rs []netip.Addr) string {
	var p []string
	for _, a := range rs {
		p = append(p, a.String())
	}
	return strings.Join(p, ",")
}

// testdata/scutil-dns-darwin.txt is `scutil --dns` as macOS 27.0.1 printed it
// (Task 13): the same four nameservers in the main and the scoped section, and
// mDNS resolvers with none.
func TestParseResolversOnRealScutilOutput(t *testing.T) {
	out, err := os.ReadFile(filepath.Join("testdata", "scutil-dns-darwin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := str(ParseResolvers(string(out))); got != "8.8.8.8,192.168.1.1,1.1.1.1,10.1.10.1" {
		t.Fatalf("resolvers %s", got)
	}
}

func TestParseResolversTakesOnlyAddressLiterals(t *testing.T) {
	out := "resolver #1\n  nameserver[0] : fe80::1%en0\n  nameserver[1] : evil.example\n" +
		"  nameserver[2] : 2001:4860:4860::8888\n  nameserver[3] : ::ffff:10.0.0.1\n  nameserver[4] : 10.0.0.1\n" +
		"  search domain[0] : 9.9.9.9\n  nameserver : 9.9.9.9\n  nameserver[5] : 1.1.1.1; rm -rf /\n"
	if got := str(ParseResolvers(out)); got != "2001:4860:4860::8888,10.0.0.1" {
		t.Fatalf("resolvers %s", got)
	}
}

func TestFilterResolvers(t *testing.T) {
	spec := privileged.TUNSpec{IPv6Policy: "proxy"}
	in := addrs(t, "127.0.0.1", "127.0.0.53", "0.0.0.0", "224.0.0.251", "fe80::1", "172.19.0.2", "fdfe:dcba:9876::2",
		"::1", "10.50.0.1", "8.8.8.8", "2001:4860:4860::8888")
	if got := str(FilterResolvers(in, spec)); got != "10.50.0.1,8.8.8.8,2001:4860:4860::8888" {
		t.Fatalf("kept %s", got)
	}
	spec.IPv6Policy = "block"
	if got := str(FilterResolvers(in, spec)); got != "10.50.0.1,8.8.8.8" {
		t.Fatalf("with IPv6 blocked kept %s", got)
	}
	var many []netip.Addr
	for i := 1; i <= 12; i++ {
		many = append(many, netip.AddrFrom4([4]byte{10, 0, 0, byte(i)}))
	}
	if got := FilterResolvers(many, privileged.TUNSpec{}); len(got) != 8 || got[7].String() != "10.0.0.8" {
		t.Fatalf("not capped at 8: %v", got)
	}
}

func TestCaptureConfigRefusesBadResolvers(t *testing.T) {
	for name, rs := range map[string][]netip.Addr{
		"loopback":   addrs(t, "127.0.0.1"),
		"multicast":  addrs(t, "224.0.0.251"),
		"link-local": addrs(t, "fe80::1"),
		"tun subnet": addrs(t, "172.19.0.2"),
		"tun v6":     addrs(t, "fdfe:dcba:9876::2"),
		"zero":       {{}},
	} {
		if _, err := CaptureConfig(spec("proxy", "respect-rules"), gw, 18081, rs); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := CaptureConfig(spec("block", "respect-rules"), gw, 18081, addrs(t, "2001:4860:4860::8888")); err == nil {
		t.Error("a v6 resolver with IPv6 blocked accepted")
	}
	var nine []netip.Addr
	for i := 1; i <= 9; i++ {
		nine = append(nine, netip.AddrFrom4([4]byte{10, 0, 0, byte(i)}))
	}
	if _, err := CaptureConfig(spec("proxy", "respect-rules"), gw, 18081, nine); err == nil {
		t.Error("nine resolvers accepted")
	}
}

// With resolvers the tun inbound names its routes: the address space again, in
// sing-box's own split form and never as two default-like halves (an explicit
// route_address replaces auto_route's default; with the halves the gateway's
// direct dials failed "network is unreachable"), and a host route per resolver.
func TestCaptureConfigNeverNamesTheTwoHalves(t *testing.T) {
	got, err := CaptureConfig(spec("proxy", "respect-rules"), gw, 18081, addrs(t, "10.50.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"0.0.0.0/1"`, `"::/1"`, `"0.0.0.0/0"`, `"::/0"`} {
		if strings.Contains(string(got), bad) {
			t.Fatalf("the config names %s, which sing-box's default-interface monitor takes for a default route:\n%s", bad, got)
		}
	}
	for _, want := range []string{`"1.0.0.0/8"`, `"128.0.0.0/1"`, `"100::/8"`, `"8000::/1"`, `"10.50.0.1/32"`} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("missing %s:\n%s", want, got)
		}
	}
}

func TestCaptureConfigResolverGolden(t *testing.T) {
	for _, v6 := range []string{"proxy", "block"} {
		got, err := CaptureConfig(spec(v6, "respect-rules"), gw, 18081, addrs(t, "10.50.0.1", "8.8.8.8", "2001:4860:4860::8888")[:2+boolInt(v6 == "proxy")])
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("testdata", "capture-resolvers-"+v6+".json")
		if *update {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("config differs from %s:\n%s", path, got)
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestResolverReaderUsesFixedArgv(t *testing.T) {
	var seen []string
	run := func(_ context.Context, _ string, args ...string) (string, string, error) {
		seen = append(seen, strings.Join(args, " "))
		return "  nameserver[0] : 10.50.0.1\n", "", nil
	}
	rs, err := ResolverReader(run)()
	if err != nil || str(rs) != "10.50.0.1" || strings.Join(seen, "|") != "--dns" {
		t.Fatalf("%v %v %q", rs, err, seen)
	}
	bad := func(context.Context, string, ...string) (string, string, error) {
		return "", "no", errors.New("exit 1")
	}
	if _, err := ResolverReader(bad)(); err == nil || !strings.Contains(err.Error(), "scutil --dns") {
		t.Fatal(err)
	}
}

// The Manager asks for the resolvers every time a capture is configured, hands
// the filtered list to the config, and goes on without them when the read fails.
func TestManagerRoutesTheSystemResolvers(t *testing.T) {
	reads := 0
	r := newRig(t, "", func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) {
			reads++
			return addrs(t, "10.50.0.1", "127.0.0.53"), nil
		}
	})
	r.start()
	cfg := r.lastConfig()
	if !strings.Contains(cfg, `"10.50.0.1/32"`) || strings.Contains(cfg, "127.0.0.53") {
		t.Fatalf("the capture config does not route exactly the usable resolver:\n%s", cfg)
	}
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	if reads != 2 || !strings.Contains(r.lastConfig(), `"10.50.0.1/32"`) {
		t.Fatalf("reads %d; a retry must read them again", reads)
	}

	r2 := newRig(t, "", func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) { return nil, errors.New("scutil: gone") }
	})
	r2.start()
	if strings.Contains(r2.lastConfig(), "route_address") || !strings.Contains(r2.reports(), "scutil: gone") {
		t.Fatalf("a failed read must leave the config as it was and be reported: %q", r2.reports())
	}
}

// A resolver that is the default gateway (the default home network: the router is
// both) gets a host route into the capture, and that route replaced the
// interface route its own next-hop lookup needs: the gateway's direct dial to
// anything went "no route" while protected (Task 13 fix round 2, measured on the
// real network: the gateway's SOCKS dial to 1.1.1.1 answered 000, and 302 once a
// scoped cloning route for the gateway was added). The broker adds that scoped
// route, bound to the physical interface, and removes it when the capture goes.
func TestManagerPinsTheGatewayAfterTheCaptureStartsAndUnpinsAtTeardown(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) { return addrs(t, "10.50.0.1"), nil }
		c.UnpinGateway = func(ScopedRoute) error { r.ev.add("unpin"); return nil }
		c.PinGateway = func(rs []netip.Addr) (*ScopedRoute, error) {
			r.ev.add("pin:" + str(rs))
			return &ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true}, nil
		}
	})
	r.start()
	l := r.ev.list()
	pin, start := -1, -1
	for i, e := range l {
		if e == "capture.start" && start < 0 {
			start = i
		}
		if e == "pin:10.50.0.1" {
			pin = i
		}
	}
	if pin < 0 || pin < start {
		t.Fatalf("the pin must follow the capture's start: %v", l)
	}
	// A retry pins again (the old pin is undone first), a stop undoes it.
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.ev.since(n), ","); !strings.Contains(got, "unpin") || !strings.Contains(got, "pin:10.50.0.1") {
		t.Fatalf("a retry did not re-pin: %s", got)
	}
	n = len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.ev.since(n), ","), "unpin") {
		t.Fatalf("a stop left the scoped route: %v", r.ev.since(n))
	}
	// A pin that fails is reported and does not fail the capture.
	r2 := newRig(t, "", func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) { return addrs(t, "10.50.0.1"), nil }
		c.PinGateway = func([]netip.Addr) (*ScopedRoute, error) { return nil, errors.New("route: boom") }
	})
	if info := r2.start(); info.Phase != privileged.PhaseActive || !strings.Contains(r2.reports(), "route: boom") {
		t.Fatalf("%+v %q", info, r2.reports())
	}
}
