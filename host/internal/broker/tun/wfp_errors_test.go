package tun

import (
	"errors"
	"net/netip"
	"runtime"
	"strings"
	"testing"
)

// flakyWFP is the fake engine with single reads and changes made to fail, inside
// a transaction as well: the fake hands itself to a transaction's function, so
// the wrapper hands itself instead.
type flakyWFP struct {
	*fakeWFP
	objectsErr, filtersErr         error
	addProviderErr, addSublayerErr error
	delSublayerErr, delProviderErr error
	appIDErr                       error
}

func (f *flakyWFP) Transaction(fn func(wfpTxn) error) error {
	return f.fakeWFP.Transaction(func(wfpTxn) error { return fn(f) })
}

func (f *flakyWFP) Objects() (bool, bool, error) {
	if f.objectsErr != nil {
		return false, false, f.objectsErr
	}
	return f.fakeWFP.Objects()
}

func (f *flakyWFP) Filters() ([]wfpFilter, error) {
	if f.filtersErr != nil {
		return nil, f.filtersErr
	}
	return f.fakeWFP.Filters()
}

func (f *flakyWFP) AddProvider() error {
	if f.addProviderErr != nil {
		return f.addProviderErr
	}
	return f.fakeWFP.AddProvider()
}

func (f *flakyWFP) AddSublayer() error {
	if f.addSublayerErr != nil {
		return f.addSublayerErr
	}
	return f.fakeWFP.AddSublayer()
}

func (f *flakyWFP) DeleteSublayer() error {
	if f.delSublayerErr != nil {
		return f.delSublayerErr
	}
	return f.fakeWFP.DeleteSublayer()
}

func (f *flakyWFP) DeleteProvider() error {
	if f.delProviderErr != nil {
		return f.delProviderErr
	}
	return f.fakeWFP.DeleteProvider()
}

func (f *flakyWFP) AppID(path string) (string, error) {
	if f.appIDErr != nil {
		return "", f.appIDErr
	}
	return f.fakeWFP.AppID(path)
}

func newFlakyWFP() (*wfpPF, *flakyWFP, *fakeNet) {
	api := &flakyWFP{fakeWFP: newFakeWFP()}
	n := &fakeNet{ifaces: map[string]uint64{CaptureIface: 77}}
	return newWFPWith(api, n, wfpTestCore, wfpProviderID, wfpSublayerID), api, n
}

// errNet fails the stack calls named in it.
type errNet struct {
	*fakeNet
	aliasErr, luidErr, adaptersErr, tcpErr error
}

func (n *errNet) AliasToLUID(alias string) (uint64, error) {
	if n.aliasErr != nil {
		return 0, n.aliasErr
	}
	return n.fakeNet.AliasToLUID(alias)
}

func (n *errNet) LUIDToAlias(luid uint64) (string, error) {
	if n.luidErr != nil {
		return "", n.luidErr
	}
	return n.fakeNet.LUIDToAlias(luid)
}

func (n *errNet) Adapters() ([]netAdapter, error) {
	if n.adaptersErr != nil {
		return nil, n.adaptersErr
	}
	return n.fakeNet.Adapters()
}

func (n *errNet) TCP4() ([]tcpRow, error) {
	if n.tcpErr != nil {
		return nil, n.tcpErr
	}
	return n.fakeNet.TCP4()
}

func TestWFPGUIDLiteralsAreChecked(t *testing.T) {
	for _, s := range []string{"1234", "zzzzzzzz-8FB2-4EC5-A6CF-AD9EFC3F8254"} {
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(r.(string), "bad GUID") {
					t.Errorf("mustGUID(%q) did not panic on a bad GUID: %v", s, r)
				}
			}()
			mustGUID(s)
		}()
	}
}

// A filter that the engine holds in a shape Render never makes is still shown,
// not hidden: an operator reading Rules sees what is there.
func TestWFPRulesNamesWhatItDoesNotKnow(t *testing.T) {
	p, api, _ := newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	odd := wfpFilter{
		Key: deriveWFPKey(wfpSublayerID, "odd"), Weight: 3, Persistent: true,
		Action: wfpAction(99), Odd: "a callout\nwith a newline",
	}
	odd2 := wfpFilter{
		Key: deriveWFPKey(wfpSublayerID, "odd2"), Weight: 2, Persistent: true,
		Action:  wfpAction(99),
		Matches: []wfpMatch{{Field: wfpProto, Lo: 41, Hi: 41}, {Field: wfpApp, Str: "C:\\a `b`"}},
	}
	api.filters[odd.Key] = odd
	api.filters[odd2.Key] = odd2
	got, err := p.Rules(Anchor)
	if err != nil {
		t.Fatal(err)
	}
	// A string that cannot sit in backquotes is written in double quotes; an
	// unnamed protocol is its number; an action of no known kind is "other".
	for _, want := range []string{
		"v4 3 unknown \"a callout\\nwith a newline\"\n",
		"v4 2 other app \"C:\\\\a `b`\" proto 41\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestWFPLoadParseErrors(t *testing.T) {
	p, api, _ := newTestWFP()
	r, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ line, want string }{
		"unterminated":       {"v4 9 permit app `abc\n", "unterminated string"},
		"too short":          {"v4 9 permit\n", "too short"},
		"fwd too short":      {"v4 fwd 9 block\n", "too short"},
		"boot too short":     {"v4 9 block boot\n", "too short"},
		"weight":             {"v4 x block all\n", "not a number"},
		"action":             {"v4 9 allow loopback\n", "unknown action"},
		"app value missing":  {"v4 9 permit app\n", "without its value"},
		"user value missing": {"v4 9 permit user\n", "without its value"},
		"user empty":         {"v4 9 permit-hard user ``\n", "not a quoted security descriptor"},
		"iface value":        {"v4 9 permit iface\n", "without its value"},
		"iface not luid":     {"v4 9 permit iface noctis0 `x`\n", "is not luid"},
		"iface luid":         {"v4 9 permit iface luid:x `x`\n", "not a number"},
		"iface no alias":     {"v4 9 permit iface luid:5\n", "without its value"},
		"proto value":        {"v4 9 permit proto\n", "without its value"},
		"proto unknown":      {"v4 9 permit proto gre\n", "not a number"},
		"port value":         {"v4 9 permit lport\n", "without its value"},
		"port range lo":      {"v4 9 permit lport x-5\n", "not a number"},
		"port range hi":      {"v4 9 permit lport 5-x\n", "not a number"},
		"port range empty":   {"v4 9 permit lport 9-5\n", "empty port range"},
		"remote value":       {"v4 9 permit remote\n", "without its value"},
		"remote unmasked":    {"v4 9 permit remote 10.0.0.1/8\n", "not a masked v4 prefix"},
		"remote wrong fam":   {"v4 9 permit remote fe80::/10\n", "not a masked v4 prefix"},
		"unknown condition":  {"v4 9 permit colour red\n", "unknown word"},
	} {
		err := p.Load(Anchor, r+tc.line)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if len(api.ops) != 0 || len(api.txns) != 0 {
		t.Fatalf("a refused load changed the engine: %q %q", api.ops, api.txns)
	}
}

// What Load accepts besides Render's own lines: a narrow block, with a protocol
// given by number, ports as a list and a range.
func TestWFPLoadAcceptsANarrowBlock(t *testing.T) {
	p, _, _ := newTestWFP()
	r := loadRendered(t, p, CaptureIface, "respect-rules")
	const line = "v4 9 block-hard proto 41 lport 5-6,9\n"
	if err := p.Load(Anchor, r+line); err != nil {
		t.Fatal(err)
	}
	back, err := p.Rules(Anchor)
	if err != nil || !strings.Contains(back, line) {
		t.Fatalf("rules: %v\n%s", err, back)
	}
}

func TestWFPVerifyReportsExtraAndMissingLines(t *testing.T) {
	p, _, _ := newTestWFP()
	r, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	extra := r + "v4 9 permit loopback\n"
	if err := p.Verify(r, extra); err == nil || !strings.Contains(err.Error(), "was read back but not rendered") {
		t.Errorf("an extra filter: %v", err)
	}
	short := strings.TrimSuffix(r, "v6 fwd 0 block all\n")
	if err := p.Verify(r, short); err == nil || !strings.Contains(err.Error(), "was not read back: v6 fwd 0 block all") {
		t.Errorf("a missing filter: %v", err)
	}
	if err := p.Verify("garbage\n", r); err == nil || !strings.Contains(err.Error(), "unrecognized rendered filter") {
		t.Errorf("garbage: %v", err)
	}
}

func TestWFPRenderStackFailures(t *testing.T) {
	boom := errors.New("stack says no")
	for name, tc := range map[string]struct {
		set  func(*flakyWFP, *errNet)
		want string
	}{
		"app id":   {func(a *flakyWFP, _ *errNet) { a.appIDErr = boom }, "the app id of"},
		"alias":    {func(_ *flakyWFP, n *errNet) { n.aliasErr = boom }, "looking up noctis0"},
		"adapters": {func(_ *flakyWFP, n *errNet) { n.adaptersErr = boom }, "listing the adapters"},
	} {
		api := &flakyWFP{fakeWFP: newFakeWFP()}
		n := &errNet{fakeNet: &fakeNet{ifaces: map[string]uint64{CaptureIface: 77}}}
		p := newWFPWith(api, n, wfpTestCore, wfpProviderID, wfpSublayerID)
		tc.set(api, n)
		_, err := p.Render(CaptureIface, 0, "respect-rules")
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q wrapping the cause", name, err, tc.want)
		}
	}
}

func TestWFPRulesStackFailure(t *testing.T) {
	p, _, _ := newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	boom := errors.New("stack says no")
	p.net = &errNet{fakeNet: &fakeNet{ifaces: map[string]uint64{CaptureIface: 77}}, luidErr: boom}
	if _, err := p.Rules(Anchor); !errors.Is(err, boom) || !strings.Contains(err.Error(), "naming interface 77") {
		t.Fatalf("rules: %v", err)
	}
}

func TestWFPKillStatesTableFailure(t *testing.T) {
	p, _, n := newTestWFP()
	boom := errors.New("table says no")
	p.net = &errNet{fakeNet: n, tcpErr: boom}
	if err := p.KillStates("foreign"); !errors.Is(err, boom) || !strings.Contains(err.Error(), "reading the TCP table") {
		t.Fatalf("kill: %v", err)
	}
}

func TestWFPEnableAndHookedFailures(t *testing.T) {
	boom := errors.New("engine says no")
	p, api, _ := newFlakyWFP()
	api.openErr = boom
	if _, err := p.Enable(); !errors.Is(err, boom) || !strings.Contains(err.Error(), "opening the filter engine") {
		t.Fatalf("enable: %v", err)
	}
	api.objectsErr = boom
	if err := p.Hooked(); !errors.Is(err, boom) {
		t.Fatalf("hooked: %v", err)
	}
}

// A load that cannot read the engine or add an object fails whole: nothing it
// did stays, as with any other failure inside the transaction.
func TestWFPLoadFailsOnTheEnginesAnswer(t *testing.T) {
	boom := errors.New("engine says no")
	for name, tc := range map[string]struct {
		set  func(*flakyWFP)
		want string
	}{
		"objects":  {func(a *flakyWFP) { a.objectsErr = boom }, "engine says no"},
		"provider": {func(a *flakyWFP) { a.addProviderErr = boom }, "adding the provider"},
		"sublayer": {func(a *flakyWFP) { a.addSublayerErr = boom }, "adding the sublayer"},
		"filters":  {func(a *flakyWFP) { a.filtersErr = boom }, "engine says no"},
	} {
		p, api, _ := newFlakyWFP()
		r, err := p.Render(CaptureIface, 0, "respect-rules")
		if err != nil {
			t.Fatal(err)
		}
		tc.set(api)
		err = p.Load(Anchor, r)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if len(api.filters) != 0 || api.provider || api.sublayer {
			t.Errorf("%s: a failed load left %d filters, provider %v, sublayer %v", name, len(api.filters), api.provider, api.sublayer)
		}
	}
}

// A teardown that fails at the sublayer or the provider, or cannot list the
// filters, keeps the whole guard: the filters it deleted before come back.
func TestWFPFlushFailsAtTheEnd(t *testing.T) {
	boom := errors.New("engine says no")
	for name, tc := range map[string]struct {
		set  func(*flakyWFP)
		want string
	}{
		"list":     {func(a *flakyWFP) { a.filtersErr = boom }, "engine says no"},
		"sublayer": {func(a *flakyWFP) { a.delSublayerErr = boom }, "deleting the sublayer"},
		"provider": {func(a *flakyWFP) { a.delProviderErr = boom }, "deleting the provider"},
	} {
		p, api, _ := newFlakyWFP()
		loadRendered(t, p, CaptureIface, "respect-rules")
		before := snapshot(t, p, api.fakeWFP)
		tc.set(api)
		err := p.Flush(Anchor)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		api.filtersErr = nil
		if after := snapshot(t, p, api.fakeWFP); after != before {
			t.Errorf("%s: a failed flush changed the filter:\nbefore\n%s\nafter\n%s", name, before, after)
		}
	}
}

// Equal conditions are told apart by each field in turn, so the canonical
// text, and with it a filter's key, does not depend on the engine's order.
func TestLessMatchOrder(t *testing.T) {
	p := func(s string) wfpMatch { return wfpMatch{Field: wfpRemote, Prefix: netip.MustParsePrefix(s)} }
	for name, tc := range map[string]struct{ a, b wfpMatch }{
		"field":        {wfpMatch{Field: wfpApp}, wfpMatch{Field: wfpUser}},
		"string":       {wfpMatch{Field: wfpApp, Str: "a"}, wfpMatch{Field: wfpApp, Str: "b"}},
		"low":          {wfpMatch{Field: wfpLocalPort, Lo: 1}, wfpMatch{Field: wfpLocalPort, Lo: 2}},
		"high":         {wfpMatch{Field: wfpLocalPort, Lo: 1, Hi: 2}, wfpMatch{Field: wfpLocalPort, Lo: 1, Hi: 3}},
		"range":        {wfpMatch{Field: wfpLocalPort, Lo: 1, Hi: 1}, wfpMatch{Field: wfpLocalPort, Lo: 1, Hi: 1, Range: true}},
		"address":      {p("10.0.0.0/8"), p("11.0.0.0/8")},
		"prefix width": {p("10.0.0.0/8"), p("10.0.0.0/9")},
	} {
		if !lessMatch(tc.a, tc.b) || lessMatch(tc.b, tc.a) {
			t.Errorf("%s: want a before b only", name)
		}
	}
	if lessMatch(p("10.0.0.0/8"), p("10.0.0.0/8")) {
		t.Error("equal matches are ordered")
	}
}

func TestCountWFPFiltersOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the real count")
	}
	n, err := CountWFPFilters()
	if err == nil || n != 0 || !strings.Contains(err.Error(), "no Windows Filtering Platform") {
		t.Fatalf("count = %d, %v", n, err)
	}
}

// A watcher stopped before it ever subscribed never opens a session on the
// engine.
func TestWFPWatcherStoppedBeforeSubscribing(t *testing.T) {
	sub := newFakeSub()
	stop := make(chan struct{})
	close(stop)
	ch := NewWFPWatcher(sub.subscribe)(stop)
	for range ch {
		t.Fatal("a report after the stop")
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.subs != 0 {
		t.Fatalf("subscribed %d times after the stop", sub.subs)
	}
}
