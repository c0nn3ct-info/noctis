package tun

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

const enoent = "RTNETLINK answers: No such file or directory"

type seqReply struct {
	out, errOut string
	err         error
}

// seqRun answers the same argv differently on successive calls: each key holds a
// queue of replies, and the last one repeats once the queue is spent.
type seqRun struct {
	calls []string
	reply map[string][]seqReply
	n     map[string]int
}

func (s *seqRun) run(_ context.Context, _ string, args ...string) (string, string, error) {
	a := strings.Join(args, " ")
	s.calls = append(s.calls, a)
	if s.n == nil {
		s.n = map[string]int{}
	}
	q := s.reply[a]
	if len(q) == 0 {
		return "", "", errors.New("unexpected call: " + a)
	}
	i := s.n[a]
	if i >= len(q) {
		i = len(q) - 1
	}
	s.n[a]++
	r := q[i]
	return r.out, r.errOut, r.err
}

var (
	delOK   = seqReply{}
	delGone = seqReply{errOut: enoent, err: errors.New("exit status 2")}
)

func TestRouteCleanerRemovesUntilGone(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delOK, delOK, delOK, delOK, delOK, delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: fixture(t, "ip-rule-clean-linux.json")}},
		"-j -6 rule show":        {{out: "[]"}},
	}}
	if err := NewRouteCleaner(s.run)(); err != nil {
		t.Fatal(err)
	}
	var dels []string
	for _, c := range s.calls {
		if strings.Contains(c, " del ") {
			dels = append(dels, c)
		}
	}
	want := strings.Repeat("-4 rule del table 2022,", 6) + "-6 rule del table 2022"
	if strings.Join(dels, ",") != want {
		t.Fatalf("dels %v", dels)
	}
	if n := len(s.calls); n != 9 || !strings.HasPrefix(s.calls[7], "-j") {
		t.Fatalf("calls %v", s.calls)
	}
}

func TestRouteCleanerReportsLeftovers(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: fixture(t, "ip-rule-capture-linux.json")}},
		"-j -6 rule show":        {{out: "[]"}},
		// The fixture also holds the core's goto/nop/dns rules: their deletes
		// "succeed" and the table 2022 rules still stand.
		"-4 rule del pref 9002 not dport 53 lookup main suppress_prefixlength 0": {delOK},
		"-4 rule del pref 9002 iif noctis0 goto 9010":                            {delOK},
		"-4 rule del pref 9010 nop":                                              {delOK},
	}}
	err := NewRouteCleaner(s.run)()
	if err == nil || !strings.Contains(err.Error(), "still in place") {
		t.Fatalf("err %v", err)
	}
}

func TestRouteCleanerLeftoversV6(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: "[]"}},
		"-j -6 rule show":        {{out: fixture(t, "ip6-rule-capture-linux.json")}},
		"-6 rule del pref 9001 not dport 53 lookup main suppress_prefixlength 0": {delOK},
		"-6 rule del pref 9001 iif noctis0 goto 9010":                            {delOK},
		"-6 rule del pref 9001 from ::/1 iif lo goto 9010":                       {delOK},
		"-6 rule del pref 9001 from 8000::/1 iif lo goto 9010":                   {delOK},
		"-6 rule del pref 9010 nop":                                              {delOK},
	}}
	if err := NewRouteCleaner(s.run)(); err == nil || !strings.Contains(err.Error(), "still in place") {
		t.Fatalf("err %v", err)
	}
}

func TestRouteCleanerOtherFailure(t *testing.T) {
	denied := "RTNETLINK answers: Operation not permitted"
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {{errOut: denied, err: errors.New("exit status 2")}},
	}}
	err := NewRouteCleaner(s.run)()
	if err == nil || !strings.Contains(err.Error(), denied) {
		t.Fatalf("err %v", err)
	}
	for _, c := range s.calls {
		if strings.HasPrefix(c, "-j") {
			t.Fatalf("show after a failure: %v", s.calls)
		}
	}
}

func TestRouteCleanerStopsRunaway(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{"-4 rule del table 2022": {delOK}}}
	err := NewRouteCleaner(s.run)()
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("err %v", err)
	}
}

// A capture whose start was refused because another adapter already holds the
// capture's name rolls back without touching routes: the name resolves to
// that adapter, not to anything the capture made (review C5).
func TestRollbackAfterTakenNameCleansNoRoutes(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { r.ev.add("routes.clean"); return nil }
	})
	r.next(&fakeCap{startErr: fmt.Errorf("capture: %w", ErrCaptureIfaceTaken)})
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, ErrCaptureIfaceTaken) {
		t.Fatalf("err %v", err)
	}
	for _, e := range r.ev.list() {
		if e == "routes.clean" {
			t.Fatalf("routes were cleaned: %v", r.ev.list())
		}
	}
	if p := r.m.State().Phase; p != privileged.PhaseOff {
		t.Fatalf("phase %s", p)
	}
	// Any other failed start still cleans up after its core.
	r.next(&fakeCap{startErr: errors.New("not ready")})
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("a failed start succeeded")
	}
	if !slices.Contains(r.ev.list(), "routes.clean") {
		t.Fatalf("a failed start cleaned no routes: %v", r.ev.list())
	}
}

func TestTeardownCleansRoutesAfterTheCapture(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { r.ev.add("routes.clean"); return nil }
	})
	r.start()
	n := len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	stop := index(t, ev, "capture.stop", n)
	clean := index(t, ev, "routes.clean", n)
	flush := index(t, ev, "pf.flush", n)
	if !(stop < clean && clean < flush) {
		t.Fatalf("events %v", ev)
	}
}

func TestTeardownKeepsTheFilterWhenRoutesStay(t *testing.T) {
	left := true
	calls := 0
	r := newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error {
			calls++
			if left {
				return errors.New("2 routing rule(s) of the capture are still in place")
			}
			return nil
		}
	})
	r.start()
	err := r.m.Stop(scope)
	if err == nil || !strings.Contains(err.Error(), "removing the capture's routing rules") {
		t.Fatalf("err %v", err)
	}
	if r.ev.has("pf.flush") {
		t.Fatalf("flushed: %v", r.ev.list())
	}
	left = false
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if !r.ev.has("pf.flush") {
		t.Fatalf("events %v", r.ev.list())
	}
	// The record stood at "stopping" (the capture was already down and released),
	// so the retry takes the first branch again: it cleans, never stops the
	// capture a second time.
	stops := 0
	for _, e := range r.ev.list() {
		if e == "capture.stop" {
			stops++
		}
	}
	if calls != 2 || stops != 1 {
		t.Fatalf("clean ran %d times, capture stopped %d times, events %v", calls, stops, r.ev.list())
	}
}

// A teardown that starts past the capture's end (the record says capture-down)
// still cleans the routes, before the DNS comes back and before the filter goes.
func TestTeardownPastTheCaptureCleansRoutes(t *testing.T) {
	d := &fakeDNS{on: true}
	var r *rig
	r = d.wire(newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { r.ev.add("routes.clean"); return nil }
	}))
	j, err := Open(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	want := WantedDNSOverride()
	rec := Record{Session: sess, OwnerUID: -1, PFToken: "1234", DNS: &want, Spec: spec("proxy", "respect-rules")}
	for _, p := range []Step{Preparing, FilterUp, Stopping, CaptureDown} {
		rec.Phase = p
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	clean := index(t, ev, "routes.clean", 0)
	dns := index(t, ev, "dns.remove", 0)
	flush := index(t, ev, "pf.flush", 0)
	if !(clean < dns && dns < flush) || r.ev.has("capture.stop") {
		t.Fatalf("events %v", ev)
	}
}

func TestRouteCleanerRulesWithoutATable(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: `[{"priority":0,"src":"all"}]`}},
		"-j -6 rule show":        {{out: `[{"priority":0,"src":"all"},{"table":"main"}]`}},
	}}
	if err := NewRouteCleaner(s.run)(); err != nil {
		t.Fatal(err)
	}
}

// With IPv6 off in the kernel there is nothing to clean in that family, and a
// teardown must not be wedged by it.
func TestRouteCleanerSkipsAKernelWithoutIPv6(t *testing.T) {
	nov6 := seqReply{errOut: "RTNETLINK answers: Address family not supported by protocol", err: errors.New("exit status 2")}
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {nov6},
		"-j -4 rule show":        {{out: "[]"}},
	}}
	if err := NewRouteCleaner(s.run)(); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.calls {
		if c == "-j -6 rule show" {
			t.Fatalf("read the rules of a family the kernel lacks: %v", s.calls)
		}
	}
	// Any other IPv6 failure is still one.
	s = &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {{errOut: "RTNETLINK answers: Operation not permitted", err: errors.New("exit status 2")}},
	}}
	if err := NewRouteCleaner(s.run)(); err == nil {
		t.Fatal("swallowed another IPv6 failure")
	}
}

func TestReplyRuleAddsTheRuleAheadOfTheCore(t *testing.T) {
	const add = "-6 rule add pref 8990 from fdfe:dcba:9876::/126 iif lo lookup 2022"
	s := &seqRun{reply: map[string][]seqReply{add: {{}}}}
	if err := NewReplyRule(s.run)(); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 1 || s.calls[0] != add {
		t.Fatalf("calls %v", s.calls)
	}
}

func TestReplyRuleToleratesAnExistingRuleAndNoIPv6(t *testing.T) {
	const add = "-6 rule add pref 8990 from fdfe:dcba:9876::/126 iif lo lookup 2022"
	for _, stderr := range []string{
		"RTNETLINK answers: File exists",
		"RTNETLINK answers: Address family not supported by protocol",
	} {
		s := &seqRun{reply: map[string][]seqReply{add: {{errOut: stderr, err: errors.New("exit status 2")}}}}
		if err := NewReplyRule(s.run)(); err != nil {
			t.Fatalf("%q: %v", stderr, err)
		}
	}
}

func TestReplyRuleReportsOtherFailures(t *testing.T) {
	const add = "-6 rule add pref 8990 from fdfe:dcba:9876::/126 iif lo lookup 2022"
	s := &seqRun{reply: map[string][]seqReply{add: {{errOut: "RTNETLINK answers: Operation not permitted\n", err: errors.New("exit status 2")}}}}
	err := NewReplyRule(s.run)()
	if err == nil || !strings.Contains(err.Error(), "pref 8990") || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("%v", err)
	}
}

const (
	coreLeftV4 = `[{"priority":0,"src":"all","table":"local"},
 {"priority":9002,"not":null,"src":"all","dport":53,"table":"main","suppress_prefixlen":0},
 {"priority":9002,"src":"all","iif":"noctis0","iif_detached":null,"goto":9010},
 {"priority":9010,"src":"all","nop":null},
 {"priority":32766,"src":"all","table":"main"},
 {"priority":32767,"src":"all","table":"default"}]`
	coreLeftV6 = `[{"priority":0,"src":"all","table":"local"},
 {"priority":9001,"not":null,"src":"all","dport":53,"table":"main","suppress_prefixlen":0},
 {"priority":9001,"src":"all","iif":"noctis0","iif_detached":null,"goto":9010},
 {"priority":9001,"src":"::","srclen":1,"iif":"lo","goto":9010},
 {"priority":9001,"src":"8000::","srclen":1,"iif":"lo","goto":9010},
 {"priority":9010,"src":"all","nop":null},
 {"priority":32766,"src":"all","table":"main"}]`
	coreCleanV4 = `[{"priority":0,"src":"all","table":"local"},{"priority":32766,"src":"all","table":"main"},{"priority":32767,"src":"all","table":"default"}]`
	coreCleanV6 = `[{"priority":0,"src":"all","table":"local"},{"priority":32766,"src":"all","table":"main"}]`
)

func TestRouteCleanerRemovesTheCoresOtherRules(t *testing.T) {
	dels4 := []string{
		"-4 rule del pref 9002 not dport 53 lookup main suppress_prefixlength 0",
		"-4 rule del pref 9002 iif noctis0 goto 9010",
		"-4 rule del pref 9010 nop",
	}
	dels6 := []string{
		"-6 rule del pref 9001 not dport 53 lookup main suppress_prefixlength 0",
		"-6 rule del pref 9001 iif noctis0 goto 9010",
		"-6 rule del pref 9001 from ::/1 iif lo goto 9010",
		"-6 rule del pref 9001 from 8000::/1 iif lo goto 9010",
		"-6 rule del pref 9010 nop",
	}
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: coreLeftV4}, {out: coreCleanV4}},
		"-j -6 rule show":        {{out: coreLeftV6}, {out: coreCleanV6}},
	}}
	for _, d := range append(slices.Clone(dels4), dels6...) {
		s.reply[d] = []seqReply{delOK}
	}
	if err := NewRouteCleaner(s.run)(); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range s.calls {
		if strings.Contains(c, "pref") {
			got = append(got, c)
		}
	}
	want := append(slices.Clone(dels4), dels6...)
	if !slices.Equal(got, want) {
		t.Fatalf("deletes %v, want %v", got, want)
	}
}

func TestRouteCleanerLeavesOtherProgramsRules(t *testing.T) {
	other := `[{"priority":9005,"src":"all","table":"100"},{"priority":9004,"src":"all","goto":32766},{"priority":8000,"src":"all","nop":null}]`
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: other}},
		"-j -6 rule show":        {{out: other}},
	}}
	if err := NewRouteCleaner(s.run)(); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.calls {
		if strings.Contains(c, "pref") {
			t.Fatalf("touched another program's rule: %v", s.calls)
		}
	}
}

func TestRouteCleanerFailsWhileACoreRuleRemains(t *testing.T) {
	s := &seqRun{reply: map[string][]seqReply{
		"-4 rule del table 2022": {delGone},
		"-6 rule del table 2022": {delGone},
		"-j -4 rule show":        {{out: coreLeftV4}},
		"-j -6 rule show":        {{out: coreCleanV6}},
		"-4 rule del pref 9002 not dport 53 lookup main suppress_prefixlength 0": {delOK},
		"-4 rule del pref 9002 iif noctis0 goto 9010":                            {delOK},
		"-4 rule del pref 9010 nop":                                              {delOK},
	}}
	err := NewRouteCleaner(s.run)()
	if err == nil || !strings.Contains(err.Error(), "still in place") {
		t.Fatalf("err %v", err)
	}
}
