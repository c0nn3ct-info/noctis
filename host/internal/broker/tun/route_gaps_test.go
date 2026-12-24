package tun

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// A listing the kernel will not give, or gives in a shape that is not JSON,
// stops the cleanup with the reason: it cannot say the rules are gone, and the
// caller then keeps the filter.
func TestRouteCleanerListingFailures(t *testing.T) {
	boom := seqReply{errOut: "Cannot open netlink socket\n", err: errors.New("exit status 1")}
	for name, tc := range map[string]struct {
		show map[string][]seqReply
		want string
	}{
		"v4 listing fails": {
			map[string][]seqReply{"-j -4 rule show": {boom}},
			"ip -j -4 rule show: exit status 1: Cannot open netlink socket",
		},
		"v4 listing is not json": {
			map[string][]seqReply{"-j -4 rule show": {{out: "not json"}}},
			"ip -j -4 rule show: ",
		},
		"a rule of the wrong type": {
			map[string][]seqReply{"-j -4 rule show": {{out: `[{"priority":"high"}]`}}},
			"ip -j -4 rule show: ",
		},
		"v6 listing fails": {
			map[string][]seqReply{"-j -4 rule show": {{out: "[]"}}, "-j -6 rule show": {boom}},
			"ip -j -6 rule show: exit status 1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			reply := map[string][]seqReply{
				"-4 rule del table 2022": {delGone},
				"-6 rule del table 2022": {delGone},
			}
			for k, v := range tc.show {
				reply[k] = v
			}
			s := &seqRun{reply: reply}
			if err := NewRouteCleaner(s.run)(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// The core's other-shaped rules are deleted one by one; one that cannot be
// deleted (not merely already gone) is reported, and so is a listing that
// fails after the deletions.
func TestRouteCleanerShapeRuleFailures(t *testing.T) {
	const nop = `[{"priority":9010,"src":"all","nop":null}]`
	delArgs := "-4 rule del pref 9010 nop"
	denied := seqReply{errOut: "RTNETLINK answers: Operation not permitted\n", err: errors.New("exit status 2")}
	base := func() map[string][]seqReply {
		return map[string][]seqReply{
			"-4 rule del table 2022": {delGone},
			"-6 rule del table 2022": {delGone},
			"-j -6 rule show":        {{out: "[]"}},
		}
	}

	r := base()
	r["-j -4 rule show"] = []seqReply{{out: nop}}
	r[delArgs] = []seqReply{denied}
	err := NewRouteCleaner((&seqRun{reply: r}).run)()
	if err == nil || !strings.Contains(err.Error(), "ip -4 rule del pref 9010") || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("a refused delete: %v", err)
	}

	// A rule that went in between the listing and the delete is not a failure.
	r = base()
	r["-j -4 rule show"] = []seqReply{{out: nop}, {out: "[]"}}
	r[delArgs] = []seqReply{delGone}
	if err := NewRouteCleaner((&seqRun{reply: r}).run)(); err != nil {
		t.Fatalf("a rule gone already: %v", err)
	}

	// The second listing, which proves nothing is left, fails.
	r = base()
	r["-j -4 rule show"] = []seqReply{{out: nop}, {err: errors.New("exit status 1")}}
	r[delArgs] = []seqReply{delOK}
	err = NewRouteCleaner((&seqRun{reply: r}).run)()
	if err == nil || !strings.Contains(err.Error(), "ip -j -4 rule show") {
		t.Fatalf("a failed re-listing: %v", err)
	}
}

// A listing full of the core's shapes that does not shrink is not walked
// forever.
func TestRouteCleanerStopsRunawayShapes(t *testing.T) {
	var rules []string
	for i := 0; i <= maxRuleDels; i++ {
		rules = append(rules, `{"priority":9005,"src":"all","nop":null}`)
	}
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022":    {delGone},
		"-6 rule del table 2022":    {delGone},
		"-j -4 rule show":           {{out: "[" + strings.Join(rules, ",") + "]"}},
		"-4 rule del pref 9005 nop": {delOK},
	}}
	err := NewRouteCleaner(s.run)()
	if err == nil || !strings.Contains(err.Error(), "too many routing rules") {
		t.Fatalf("err = %v", err)
	}
	dels := 0
	for _, c := range s.calls {
		if strings.Contains(c, "pref 9005") {
			dels++
		}
	}
	if dels != maxRuleDels {
		t.Fatalf("%d deletes, want the bound %d", dels, maxRuleDels)
	}
}

func TestIPProbeUnreadableDestinations(t *testing.T) {
	for name, tc := range map[string]struct{ dst, want string }{
		"prefix":  {"1.2.3/8", `destination "1.2.3/8"`},
		"address": {"not-an-ip", `destination "not-an-ip"`},
	} {
		f := &fakeRun{out: map[string]string{fibArgs("8.8.8.8"): fmt.Sprintf(`[{"dst":%q,"dev":"eth0"}]`, tc.dst)}}
		_, _, err := ipProbe{ip: f.run}.lookup("8.8.8.8")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// With ip failing, the probe reports no interface and no capture: it never
// guesses that one is there.
func TestIPProbeWhenIPFails(t *testing.T) {
	f := &fakeRun{err: map[string]error{
		"-j link show":             errors.New("exit status 1"),
		"-j addr show dev noctis0": errors.New("exit status 1"),
	}}
	p := NewIPProbe(f.run)
	if _, err := p.Interfaces(); err == nil {
		t.Error("Interfaces did not fail")
	}
	if p.Exists(CaptureIface) {
		t.Error("an interface exists though the listing failed")
	}
	if p.IsCapture(CaptureIface, false) {
		t.Error("the capture is believed though ip failed")
	}
	f.err = nil
	f.out = map[string]string{"-j addr show dev noctis0": "[]"}
	if p.IsCapture(CaptureIface, false) {
		t.Error("the capture is believed from an empty answer")
	}
}

// What the pin does when route(8) fails outright, as opposed to its usual
// exit 0 with the reason in the output.
func TestGatewayPinRouteFailures(t *testing.T) {
	const gw = "10.50.0.1"
	def := seqReply{out: "   route to: default\ndestination: default\n    gateway: " + gw + "\n  interface: en0\n"}
	get := "-n get -ifscope en0 " + gw
	add := "-n add -net 10.50.0.1/32 -interface en0 -ifscope en0 -cloning"
	resolvers := addrs(t, gw)
	missing := seqReply{out: "route: writing to routing socket: not in table\n", err: errors.New("exit status 1")}

	t.Run("lookup says not in table by its exit status", func(t *testing.T) {
		okRoute := "destination: " + gw + "\n  interface: en0\n  flags: <UP,HOST,DONE,STATIC,IFSCOPE>\n"
		s := &seqRun{reply: map[string][]seqReply{"-n get default": {def}, get: {missing, {out: okRoute}}, add: {delOK}}}
		pin, _ := GatewayPin(s.run)
		r, err := pin(resolvers)
		if err != nil || r == nil || !r.Added || r.Address != gw {
			t.Fatalf("pin = %+v, %v", r, err)
		}
	})
	t.Run("lookup fails for another reason", func(t *testing.T) {
		s := &seqRun{reply: map[string][]seqReply{"-n get default": {def}, get: {{errOut: "route: bad address\n", err: errors.New("exit status 1")}}}}
		pin, _ := GatewayPin(s.run)
		r, err := pin(resolvers)
		if r != nil || err == nil || !strings.Contains(err.Error(), "route -n get -ifscope en0 "+gw) || !strings.Contains(err.Error(), "bad address") {
			t.Fatalf("pin = %+v, %v", r, err)
		}
		for _, c := range s.calls {
			if strings.HasPrefix(c, "-n add") {
				t.Fatalf("a route was added after a lookup that failed: %v", s.calls)
			}
		}
	})
	t.Run("check after the add fails", func(t *testing.T) {
		s := &seqRun{reply: map[string][]seqReply{"-n get default": {def}, get: {missing, {errOut: "route: bad address\n", err: errors.New("exit status 1")}}, add: {delOK}}}
		pin, _ := GatewayPin(s.run)
		r, err := pin(resolvers)
		if r != nil || err == nil || !strings.Contains(err.Error(), "bad address") {
			t.Fatalf("pin = %+v, %v", r, err)
		}
	})
	t.Run("the add itself fails", func(t *testing.T) {
		s := &seqRun{reply: map[string][]seqReply{"-n get default": {def}, get: {missing}, add: {{errOut: "route: permission denied\n", err: errors.New("exit status 1")}}}}
		pin, _ := GatewayPin(s.run)
		r, err := pin(resolvers)
		if r != nil || err == nil || !strings.Contains(err.Error(), "route add 10.50.0.1/32 scoped to en0") {
			t.Fatalf("pin = %+v, %v", r, err)
		}
	})
}

func TestUnsupportedPFReportsEveryCall(t *testing.T) {
	var f PF = unsupportedPF{}
	check := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, privileged.ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := f.Render("utun7", 4242, "respect-rules")
	check("Render", err)
	check("Verify", f.Verify("a", "a"))
	_, err = f.Enable()
	check("Enable", err)
	check("Load", f.Load(Anchor, ""))
	_, err = f.Rules(Anchor)
	check("Rules", err)
	check("Flush", f.Flush(Anchor))
	check("Release", f.Release("token"))
	check("KillStates", f.KillStates("foreign"))
	check("Hooked", f.Hooked())
	on, err := f.Enabled()
	check("Enabled", err)
	if on {
		t.Error("an unsupported filter reports itself on")
	}
}

// The pf wrapper renders and verifies with the package's own functions: what it
// renders verifies against itself, and a changed rule does not.
func TestPFRenderAndVerify(t *testing.T) {
	p := &pf{run: (&fakeRun{}).run}
	r, err := p.Render("utun7", 4242, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := RenderAnchor("utun7", 4242, "respect-rules"); r != want {
		t.Fatalf("rendered %q", r)
	}
	if err := p.Verify(r, r); err != nil {
		t.Fatalf("a rendered anchor does not verify against itself: %v", err)
	}
	if err := p.Verify(r, ""); err == nil {
		t.Fatal("an empty read-back verified")
	}
}
