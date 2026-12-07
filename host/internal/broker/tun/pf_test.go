package tun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

type call struct {
	stdin string
	args  string
}

// fakeRun answers by joined arguments: out is stdout, errOut is stderr.
type fakeRun struct {
	calls  []call
	out    map[string]string
	errOut map[string]string
	err    map[string]error
}

func (f *fakeRun) run(_ context.Context, stdin string, args ...string) (string, string, error) {
	a := strings.Join(args, " ")
	f.calls = append(f.calls, call{stdin, a})
	return f.out[a], f.errOut[a], f.err[a]
}

func render(t *testing.T, iface string, gid int, lan string) string {
	t.Helper()
	r, err := RenderAnchor(iface, gid, lan)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRenderAnchorGolden(t *testing.T) {
	for _, lan := range []string{"respect-rules", "bypass"} {
		t.Run(lan, func(t *testing.T) {
			got := render(t, "utun7", 4242, lan)
			path := filepath.Join("testdata", "anchor-"+lan+".conf")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("differs from %s:\n%s", path, got)
			}
			if strings.ContainsAny(got, "{}") {
				t.Fatal("rules carry braces")
			}
		})
	}
}

func TestRenderAnchorRefuses(t *testing.T) {
	for _, c := range []struct {
		iface string
		gid   int
		lan   string
	}{
		{"en0", 4242, "bypass"}, {"utun", 4242, "bypass"}, {"utun1; pass all", 4242, "bypass"},
		{"utun1", 0, "bypass"}, {"utun1", 65536, "bypass"}, {"utun1", 4242, "all"}, {"utun1", 4242, ""},
	} {
		if got, err := RenderAnchor(c.iface, c.gid, c.lan); err == nil || got != "" {
			t.Errorf("%+v rendered %q", c, got)
		}
	}
}

func TestRenderAnchorOrder(t *testing.T) {
	r := render(t, "utun3", 7, "respect-rules")
	if strings.Contains(r, "192.168.0.0/16") {
		t.Fatal("lan rule rendered without bypass")
	}
	lines := ruleLines(r)
	n := len(lines)
	if !strings.HasPrefix(lines[0], "pass out quick on lo0") || !strings.Contains(lines[1], "on utun3 all") ||
		lines[n-2] != blockInet || lines[n-1] != blockInet6 {
		t.Fatalf("order: %v", lines)
	}
	for _, l := range lines {
		if l == inboundRule {
			continue
		}
		if !strings.HasPrefix(l, "pass out quick") && !strings.HasPrefix(l, "block return out quick") {
			t.Errorf("not out quick: %s", l)
		}
	}
	// The link-local protocols never allow an arbitrary destination.
	for _, l := range lines {
		if strings.Contains(l, "port 68") && !strings.Contains(l, "to 255.255.255.255") ||
			strings.Contains(l, "port 546") && !strings.Contains(l, "to ff02::1:2") ||
			strings.Contains(l, "icmp6") && !strings.Contains(l, "to fe80::/10") && !strings.Contains(l, "to ff02::") {
			t.Errorf("open destination: %s", l)
		}
	}
	for _, want := range []string{"icmp6-type 143", "to ff02::16", "proto igmp from any to 224.0.0.22 allow-opts"} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q", want)
		}
	}
}

var dnsBlockRule = regexp.MustCompile(`^block return out quick proto (tcp|udp) to any port (53|853)$`)

func readBack(rules string) string {
	var b strings.Builder
	for _, l := range ruleLines(rules) {
		// pf prints the stateless loopback rule as rendered; every other rule
		// gets the state pf adds by default.
		if strings.HasSuffix(l, " no state") || l == inboundRule {
			b.WriteString(l + "\n")
			continue
		}
		// The DNS blocks print as pf prints them: from and to spelled out, the
		// port with its operator, and no state on a block.
		if m := dnsBlockRule.FindStringSubmatch(l); m != nil {
			b.WriteString("block return out quick proto " + m[1] + " from any to any port = " + m[2] + "\n")
			continue
		}
		b.WriteString(l + " flags S/SA keep state\n")
	}
	return b.String()
}

func TestPFLoadReadsBack(t *testing.T) {
	rules := render(t, "utun5", 4242, "bypass")
	f := &fakeRun{out: map[string]string{"-a com.apple/noctis -s rules": readBack(rules)},
		errOut: map[string]string{"-a com.apple/noctis -s rules": "noise on stderr"}}
	pf := NewPF(f.run)
	if err := pf.Load(Anchor, rules); err != nil {
		t.Fatal(err)
	}
	if f.calls[0] != (call{rules, "-a com.apple/noctis -f -"}) {
		t.Fatalf("load call: %+v", f.calls[0])
	}
	got, err := pf.Rules(Anchor)
	if err != nil || strings.Contains(got, "noise") {
		t.Fatalf("rules: %v %q", err, got)
	}
	if err := VerifyLoaded(rules, got); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyLoadedRefuses(t *testing.T) {
	rules := render(t, "utun5", 4242, "bypass")
	good := readBack(rules)
	lines := ruleLines(good)
	n := len(lines)
	join := func(l ...string) string { return strings.Join(l, "\n") }
	tail := lines[n-2:]
	cases := map[string]string{
		"empty":       "",
		"blocks only": join(tail...),
		"not quick":   strings.Replace(good, "pass out quick on lo0", "pass out on lo0", 1),
		"not out":     strings.Replace(good, "pass out quick on utun5", "pass in quick on utun5", 1),
		// The utun rule read back with the state pf adds by default would block
		// the system stack's SYN-ACK.
		"utun stateful": strings.Replace(good, "pass out quick on utun5 all no state", "pass out quick on utun5 all flags S/SA keep state", 1),
		"first":         join(append([]string{lines[1], lines[0]}, lines[2:]...)...),
		"short first":   join(append([]string{"pass out quick"}, lines[1:]...)...),
		"no inet blk":   strings.Replace(good, "block return out quick inet all", "pass out quick inet all", 1),
		"no inet6 blk":  strings.Replace(good, "block return out quick inet6 all", "pass out quick inet6 all", 1),
		"pass after":    join(append(append([]string(nil), lines[:n-1]...), lines[1], lines[n-1])...),
		// A block early, a pass after it, and the right tail.
		"early block": join(append(append([]string(nil), lines[0], "block drop out quick all", lines[1]), tail...)...),
		// More passes than were rendered.
		"too many": join(append(append([]string(nil), lines[:n-2]...), lines[1], tail[0], tail[1])...),
	}
	for name, rb := range cases {
		if err := VerifyLoaded(rules, rb); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestLoadRefusesUnsafeRulesets(t *testing.T) {
	good := render(t, "utun5", 4242, "bypass")
	lines := ruleLines(good)
	for name, rules := range map[string]string{
		"empty":       "",
		"comment":     "# nothing\n",
		"no blocks":   strings.Join(lines[:len(lines)-2], "\n"),
		"one block":   strings.Join(lines[:len(lines)-1], "\n"),
		"swapped":     strings.Join(append(append([]string(nil), lines[:len(lines)-2]...), blockInet6, blockInet), "\n"),
		"pass last":   good + "pass out quick all\n",
		"only blocks": blockInet + "\n" + blockInet6,
	} {
		f := &fakeRun{}
		if err := NewPF(f.run).Load(Anchor, rules); err == nil {
			t.Errorf("%s accepted", name)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s reached pfctl: %+v", name, f.calls)
		}
	}
}

func TestPFLoadErrors(t *testing.T) {
	rules := render(t, "utun5", 4242, "bypass")
	boom := errors.New("boom")
	f := &fakeRun{err: map[string]error{"-a com.apple/noctis -f -": boom}, errOut: map[string]string{"-a com.apple/noctis -f -": "syntax error"}}
	err := NewPF(f.run).Load(Anchor, rules)
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "syntax error") {
		t.Fatal(err)
	}
	pf := NewPF((&fakeRun{}).run)
	if err := pf.Load("other", rules); err == nil {
		t.Fatal("foreign anchor accepted")
	}
	if _, err := pf.Rules("other"); err == nil {
		t.Fatal("foreign anchor accepted")
	}
	if err := pf.Flush("other"); err == nil {
		t.Fatal("foreign anchor accepted")
	}
	f = &fakeRun{err: map[string]error{"-a com.apple/noctis -s rules": boom, "-a com.apple/noctis -F all": boom, "-X 1": boom}}
	if _, err := NewPF(f.run).Rules(Anchor); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if err := NewPF(f.run).Flush(Anchor); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	err = NewPF(f.run).Release("1")
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "-X <token>") {
		t.Fatal(err)
	}
}

func TestReleaseErrorHidesToken(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeRun{err: map[string]error{"-X 98765432109876543210": boom}}
	err := NewPF(f.run).Release("98765432109876543210")
	if err == nil || strings.Contains(err.Error(), "98765432109876543210") {
		t.Fatal(err)
	}
}

func TestPFFlushAndRelease(t *testing.T) {
	f := &fakeRun{}
	pf := NewPF(f.run)
	if err := pf.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	if err := pf.Release("12345678901234567890"); err != nil {
		t.Fatal(err)
	}
	if f.calls[0].args != "-a com.apple/noctis -F all" || f.calls[1].args != "-X 12345678901234567890" {
		t.Fatalf("%+v", f.calls)
	}
	for _, bad := range []string{"", "12 34", "-F all", "abc"} {
		if err := pf.Release(bad); err == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
	if len(f.calls) != 2 {
		t.Fatal("bad token reached pfctl")
	}
}

func TestPFEnableParsesToken(t *testing.T) {
	// The wording is what macOS prints; Task 3 confirms it against the real tool.
	out := "No ALTQ support in kernel\nALTQ related functions disabled\npf enabled\n\nToken : 12345678901234567890\n"
	f := &fakeRun{errOut: map[string]string{"-E": out}}
	tok, err := NewPF(f.run).Enable()
	if err != nil || tok != "12345678901234567890" {
		t.Fatalf("%q %v", tok, err)
	}
	// stdout is the fallback when stderr carries no token.
	f = &fakeRun{out: map[string]string{"-E": "Token : 42\n"}, errOut: map[string]string{"-E": "pf enabled\n"}}
	if tok, err := NewPF(f.run).Enable(); err != nil || tok != "42" {
		t.Fatalf("%q %v", tok, err)
	}
	f = &fakeRun{errOut: map[string]string{"-E": "pf enabled\nsecret-looking text\n"}}
	_, err = NewPF(f.run).Enable()
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	f = &fakeRun{err: map[string]error{"-E": boom}}
	if _, err := NewPF(f.run).Enable(); !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

func TestAnchorReloadIsOneLoad(t *testing.T) {
	f := &fakeRun{}
	pf := NewPF(f.run)
	for _, iface := range []string{"utun3", "utun7"} {
		if err := pf.Load(Anchor, render(t, iface, 4242, "bypass")); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.calls) != 2 {
		t.Fatalf("%+v", f.calls)
	}
	for _, c := range f.calls {
		if c.args != "-a com.apple/noctis -f -" || strings.Contains(c.args, "-F") {
			t.Fatalf("%+v", f.calls)
		}
	}
	if !strings.Contains(f.calls[1].stdin, "on utun7 all") || strings.Contains(f.calls[1].stdin, "utun3") {
		t.Fatal("second load does not name utun7")
	}
}

func TestHooked(t *testing.T) {
	main := "scrub-anchor \"com.apple/*\" all fragment reassemble\nanchor \"com.apple/*\" all\n"
	f := &fakeRun{out: map[string]string{"-s rules": main}}
	if err := NewPF(f.run).Hooked(); err != nil || f.calls[0].args != "-s rules" {
		t.Fatal(err, f.calls)
	}
	f = &fakeRun{out: map[string]string{"-s rules": "pass all\n"}}
	if err := NewPF(f.run).Hooked(); err == nil {
		t.Fatal("unhooked accepted")
	}
	f = &fakeRun{out: map[string]string{"-s rules": main}, err: map[string]error{"-s rules": errors.New("boom")}}
	if err := NewPF(f.run).Hooked(); err == nil {
		t.Fatal("error swallowed")
	}
}

// Only a filter anchor hooks the noctis rules into evaluation. A scrub, nat,
// rdr or dummynet anchor of the same name normalises or rewrites packets and
// never filters them, so a main ruleset that has only those is unhooked; so is
// a comment or a label that merely mentions the name.
func TestHookedNeedsAFilterAnchor(t *testing.T) {
	for _, main := range []string{
		"scrub-anchor \"com.apple/*\" all fragment reassemble\n",
		"scrub-anchor \"com.apple/*\" all fragment reassemble\nnat-anchor \"com.apple/*\" all\nrdr-anchor \"com.apple/*\" all\ndummynet-anchor \"com.apple/*\" all\n",
		"pass out all label \"anchor \\\"com.apple/*\\\"\"\n",
		"anchor \"com.apple/noctis\" all\n",
	} {
		f := &fakeRun{out: map[string]string{"-s rules": main}}
		if err := NewPF(f.run).Hooked(); err == nil {
			t.Errorf("accepted as hooked:\n%s", main)
		}
	}
	// pfctl may print the anchor with nothing after its name.
	f := &fakeRun{out: map[string]string{"-s rules": "  anchor \"com.apple/*\"\n"}}
	if err := NewPF(f.run).Hooked(); err != nil {
		t.Errorf("a bare anchor line: %v", err)
	}
}

func TestKillStates(t *testing.T) {
	f := &fakeRun{}
	pf := NewPF(f.run)
	if err := pf.KillStates("none"); err != nil || len(f.calls) != 0 {
		t.Fatal(err, f.calls)
	}
	if err := pf.KillStates("foreign"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || f.calls[0].args != "-k 0.0.0.0/0" || f.calls[1].args != "-k ::/0" {
		t.Fatalf("%+v", f.calls)
	}
	if err := pf.KillStates("some"); err == nil || len(f.calls) != 2 {
		t.Fatal("unknown policy accepted")
	}
	boom := errors.New("boom")
	f = &fakeRun{err: map[string]error{"-k 0.0.0.0/0": boom}}
	if err := NewPF(f.run).KillStates("foreign"); !errors.Is(err, boom) || len(f.calls) != 1 {
		t.Fatal(err)
	}
	f = &fakeRun{err: map[string]error{"-k ::/0": boom}}
	if err := NewPF(f.run).KillStates("foreign"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

func TestUnsupportedPF(t *testing.T) {
	pf := unsupportedPF{}
	if _, err := pf.Enable(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	for _, err := range []error{pf.Load("", ""), pf.Flush(""), pf.Release(""), pf.KillStates(""), pf.Hooked()} {
		if !errors.Is(err, privileged.ErrUnsupported) {
			t.Fatal(err)
		}
	}
	if _, err := pf.Rules(""); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
}

// The anchor loaded while the capture starts names no utun: until the kernel
// numbers the capture's interface, only loopback, the gateway's gid and the
// link-local protocols leave. It is still a ruleset Load accepts, and the
// read-back check passes it.
func TestRenderAnchorWithoutUtun(t *testing.T) {
	r := render(t, "", 4242, "respect-rules")
	if strings.Contains(r, "utun") {
		t.Fatalf("a utun rule without a utun:\n%s", r)
	}
	full := render(t, "utun7", 4242, "respect-rules")
	if len(ruleLines(full))-len(ruleLines(r)) != 1 {
		t.Fatalf("not the full anchor less one rule:\n%s", r)
	}
	if err := checkRuleset(r); err != nil {
		t.Fatal(err)
	}
	if err := VerifyLoaded(r, readBack(r)); err != nil {
		t.Fatal(err)
	}
}

// The utun rule is stateless too, and for the reverse reason. sing-box's system
// stack terminates the app's connection on the tun's own subnet (the app's SYN
// leaves toward the world, the stack rewrites it to 172.19.0.2 and the kernel
// answers from 172.19.0.1), so the SYN-ACK goes out on the utun with no state
// behind it, and a stateful `flags S/SA` pass does not match a SYN-ACK. It fell
// through to `block return` and every connection of the first root run (Task
// 13) hung in SYN_RCVD. Stateless passes every packet on its own merits.
func TestRenderAnchorUtunIsStateless(t *testing.T) {
	r := render(t, "utun3", 7, "respect-rules")
	if !strings.Contains(r, "\npass out quick on utun3 all no state\n") || strings.Contains(r, "on utun3 all\n") {
		t.Fatalf("utun rule is not stateless:\n%s", r)
	}
}

// The loopback rule is stateless on purpose: a connection open on 127.0.0.1
// before the anchor loads has no state, and a stateful tcp pass would reset it.
func TestRenderAnchorLoopbackIsStateless(t *testing.T) {
	for _, iface := range []string{"", "utun3"} {
		lines := ruleLines(render(t, iface, 7, "respect-rules"))
		if lines[0] != "pass out quick on lo0 all no state" {
			t.Errorf("iface %q: first rule %q", iface, lines[0])
		}
		if iface != "" && lines[1] != "pass out quick on utun3 all no state" {
			t.Errorf("utun rule: %q", lines[1])
		}
	}
}

// testdata/readback-darwin.txt is `pfctl -a com.apple/noctis -s rules` captured as
// root on macOS 27.0.1 (26A434) after loading RenderAnchor("", 380,
// "respect-rules"), by the spike (host/docs/validation/2026-11-03-...), and again
// on macOS 27.2.1 (26B131) with the inbound rule (2026-12-07).
func TestVerifyLoadedRealReadBack(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("testdata", "readback-darwin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyLoaded(render(t, "", 380, "respect-rules"), string(real)); err != nil {
		t.Fatal(err)
	}
	if first := ruleLines(string(real))[0]; first != "pass out quick on lo0 all no state" {
		t.Fatalf("real lo0 read-back: %q", first)
	}
}

func TestVerifyLoadedRefusesStatefulLoopback(t *testing.T) {
	rules := render(t, "", 380, "respect-rules")
	good := readBack(rules)
	for name, lo0 := range map[string]string{
		"keep state": "pass out quick on lo0 all flags S/SA keep state",
		"flags only": "pass out quick on lo0 all flags S/SA",
		"plain":      "pass out quick on lo0 all",
	} {
		bad := strings.Replace(good, "pass out quick on lo0 all no state", lo0, 1)
		if err := VerifyLoaded(rules, bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// testdata/readback-utun-darwin.txt is the read-back of the anchor with the utun
// rule (utun6), captured as root by the baseline scenario of the first root run
// (Task 13), and again on macOS 27.2.1 (26B131) with the inbound rule
// (2026-12-07). It ties the read-back to the rendered utun.
func TestVerifyLoadedRealReadBackWithUTUN(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("testdata", "readback-utun-darwin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyLoaded(render(t, "utun6", 380, "respect-rules"), string(real)); err != nil {
		t.Fatal(err)
	}
	if err := VerifyLoaded(render(t, "utun9", 380, "respect-rules"), string(real)); err == nil {
		t.Fatal("a read-back of utun6 verified a render for utun9")
	}
	// A rendered utun rule missing from the read-back, or another interface passed.
	noUTUN := strings.Replace(string(real), "pass out quick on utun6 all no state\n", "", 1)
	if err := VerifyLoaded(render(t, "utun6", 380, "respect-rules"), noUTUN); err == nil {
		t.Fatal("a read-back with no utun rule verified a render that has one")
	}
	en0 := strings.Replace(string(real), "on utun6 all no state", "on en0 all no state", 1)
	if err := VerifyLoaded(render(t, "utun6", 380, "respect-rules"), en0); err == nil {
		t.Fatal("a pass on en0 verified")
	}
	// The anchor loaded before the utun is named has no utun rule, and a utun
	// rule in its read-back is refused.
	if err := VerifyLoaded(render(t, "", 380, "respect-rules"), string(real)); err == nil {
		t.Fatal("a utun rule verified against a render with none")
	}
}

func TestPFEnabledReadsStatus(t *testing.T) {
	for _, c := range []struct {
		out  string
		want bool
		bad  bool
	}{
		{"Status: Enabled for 0 days 00:01:02           Debug: Urgent\n", true, false},
		{"Status: Disabled                              Debug: Urgent\n", false, false},
		{"ALTQ related functions disabled\n", false, true},
	} {
		f := &fakeRun{out: map[string]string{"-s info": c.out}}
		got, err := NewPF(f.run).Enabled()
		if got != c.want || (err != nil) != c.bad {
			t.Errorf("%q: got %v, %v", c.out, got, err)
		}
	}
	f := &fakeRun{errOut: map[string]string{"-s info": "No ALTQ support in kernel\nStatus: Enabled for 0 days 00:00:09\n"}}
	if on, err := NewPF(f.run).Enabled(); !on || err != nil {
		t.Errorf("status on stderr: %v, %v", on, err)
	}
	f = &fakeRun{err: map[string]error{"-s info": errors.New("boom")}}
	if on, err := NewPF(f.run).Enabled(); on || err == nil {
		t.Errorf("run error: %v, %v", on, err)
	}
}

// Inbound connections keep working under mode 3. pf keeps state only for a
// packet a rule passed with `keep state`, and the stock pf.conf passes nothing,
// so before this rule the reply to an inbound SYN left with no state and met
// the final blocks: in a macOS 27.2.1 guest an SSH session that started mode 3
// was cut and no new one, nor a LAN client of a local server, got an answer,
// under either LAN policy (2026-12-07). `flags any` lets a flow already open
// pick its state up again from its next inbound packet.
func TestRenderAnchorPassesInboundReplies(t *testing.T) {
	for _, lan := range []string{"respect-rules", "bypass"} {
		for _, iface := range []string{"", "utun3"} {
			lines := ruleLines(render(t, iface, 7, lan))
			at := -1
			for i, l := range lines {
				if hasField(l, "in") {
					if at >= 0 || l != inboundRule {
						t.Fatalf("%s %q: inbound rule %q", lan, iface, l)
					}
					at = i
				}
			}
			want := 1
			if iface != "" {
				want = 2
			}
			if at != want {
				t.Errorf("%s %q: inbound rule at %d, want right after the stateless passes:\n%s", lan, iface, at, strings.Join(lines, "\n"))
			}
		}
	}
}

func TestVerifyLoadedNeedsTheInboundRule(t *testing.T) {
	for _, lan := range []string{"respect-rules", "bypass"} {
		rules := render(t, "utun5", 4242, lan)
		good := readBack(rules)
		if err := VerifyLoaded(rules, good); err != nil {
			t.Fatalf("%s: %v", lan, err)
		}
		for name, in := range map[string]string{
			"missing":   "",
			"quick":     "pass in quick all flags any keep state\n",
			"syn only":  "pass in all flags S/SA keep state\n",
			"stateless": "pass in all no state\n",
			"one iface": "pass in on en0 all flags any keep state\n",
		} {
			bad := strings.Replace(good, inboundRule+"\n", in, 1)
			if err := VerifyLoaded(rules, bad); err == nil {
				t.Errorf("%s: %s accepted", lan, name)
			}
		}
		twice := strings.Replace(good, inboundRule+"\n", inboundRule+"\n"+inboundRule+"\n", 1)
		if err := VerifyLoaded(rules, twice); err == nil {
			t.Errorf("%s: the inbound rule twice accepted", lan)
		}
		// In the wrong place: after the blocks, or before the loopback rule.
		without := strings.Replace(good, inboundRule+"\n", "", 1)
		if err := VerifyLoaded(rules, without+inboundRule+"\n"); err == nil {
			t.Errorf("%s: the inbound rule after the blocks accepted", lan)
		}
		if err := VerifyLoaded(rules, inboundRule+"\n"+without); err == nil {
			t.Errorf("%s: the inbound rule before the loopback rule accepted", lan)
		}
	}
}
