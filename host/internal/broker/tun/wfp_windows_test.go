package tun

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"noctis/internal/wf"
)

// These run on a Windows machine, elevated. The WFP round trip uses the test
// provider and sublayer and the test binary as the app to let out, never the
// production objects. Its block of everything takes the machine off the
// network while it runs (an established session such as an RDP or SSH one
// survives: ALE authorises flows when they start), and its forward block stops
// what the machine routes. A run killed half way leaves the test filter
// persistent, and its boot-time blocks, across reboots too; running the test
// again removes them first.

func elevated(t *testing.T) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated (administrator) process")
	}
}

func newLiveTestWFP(t *testing.T) *wfpPF {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	api := newWFAPI(wfpTestProviderID, wfpTestSublayerID, "Noctis test")
	p := newWFPWith(api, winNet{}, exe, wfpTestProviderID, wfpTestSublayerID)
	t.Cleanup(func() {
		if err := p.Flush(Anchor); err != nil {
			t.Errorf("flushing the test filter: %v", err)
		}
		if api.s != nil {
			_ = api.s.Close()
		}
	})
	return p
}

func TestWFPLiveRoundTrip(t *testing.T) {
	elevated(t)
	p := newLiveTestWFP(t)
	if err := p.Flush(Anchor); err != nil {
		t.Fatalf("removing a leftover test filter: %v", err)
	}
	if _, err := p.Enable(); err != nil {
		t.Fatal(err)
	}
	if on, err := p.Enabled(); !on || err != nil {
		t.Fatalf("BFE: %v %v", on, err)
	}
	rendered, err := p.Render("", 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rendered:\n%s", rendered)
	if err := p.Load(Anchor, rendered); err != nil {
		t.Fatal(err)
	}
	if err := p.Hooked(); err != nil {
		t.Fatal(err)
	}
	back, err := p.Rules(Anchor)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(rendered, back); err != nil {
		t.Fatalf("%v\nread back:\n%s", err, back)
	}
	// Loading the same filter again changes nothing and still verifies.
	if err := p.Load(Anchor, rendered); err != nil {
		t.Fatal(err)
	}

	// The engine's own view. RulesFor sees the test provider's filters only:
	// every one in the test sublayer, persistent or boot-time (the boot-time
	// ones are listed at all only with FWP_FILTER_ENUM_FLAG_INCLUDE_BOOTTIME),
	// keyed by its line, one per rendered line.
	s, err := wf.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mine, err := s.RulesFor(wf.ProviderID(wfpTestProviderID), wfpLayers...)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[wf.RuleID]bool{}
	boot := 0
	for _, r := range mine {
		ids[r.ID] = true
		f := fromRule(r, wf.SublayerID(wfpTestSublayerID))
		if r.Provider != wf.ProviderID(wfpTestProviderID) || r.Sublayer != wf.SublayerID(wfpTestSublayerID) {
			t.Errorf("filter %s: provider %s, sublayer %s", r.Description, r.Provider, r.Sublayer)
		}
		if r.Persistent == r.BootTime {
			t.Errorf("filter %s: persistent %v, boot-time %v", r.Description, r.Persistent, r.BootTime)
		}
		if r.BootTime {
			boot++
		}
		if f.Key != deriveWFPKey(wfpTestSublayerID, r.Description) {
			t.Errorf("filter %s is not keyed by its line", r.Description)
		}
	}
	if want := len(wfpLines(rendered)) - 1; len(mine) != want {
		t.Fatalf("%d filters of the test provider, %d rendered", len(mine), want)
	}
	if boot != strings.Count(rendered, " boot\n") {
		t.Fatalf("%d boot-time filters read back:\n%s", boot, rendered)
	}
	// Listing every filter of the system no longer fails on a foreign one it
	// cannot parse, and finds none of the test provider's that RulesFor
	// missed (the full listing leaves boot-time filters out).
	all, err := s.Rules()
	if err != nil {
		t.Fatalf("listing every filter: %v", err)
	}
	for _, r := range all {
		if r.Provider == wf.ProviderID(wfpTestProviderID) && !ids[r.ID] {
			t.Errorf("RulesFor missed %s", r.Description)
		}
	}

	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	prov, sub, err := p.api.Objects()
	if err != nil || prov || sub {
		t.Fatalf("after flush: provider %v, sublayer %v, %v", prov, sub, err)
	}
	if back, err := p.Rules(Anchor); err != nil || back != "" {
		t.Fatalf("after flush: %q %v", back, err)
	}
	// A second flush finds nothing and is fine.
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
}

func TestWinNetLoopbackAlias(t *testing.T) {
	as, err := listAdapters()
	if err != nil {
		t.Fatal(err)
	}
	const softwareLoopback = 24 // IF_TYPE_SOFTWARE_LOOPBACK
	var lo *netAdapter
	for i, a := range as {
		if a.Type == softwareLoopback {
			lo = &as[i]
		}
	}
	if lo == nil {
		t.Fatalf("no software loopback adapter among %d", len(as))
	}
	luid, err := aliasToLUID(lo.Alias)
	if err != nil || luid != lo.LUID {
		t.Fatalf("alias %q -> %d %v, want %d", lo.Alias, luid, err, lo.LUID)
	}
	alias, err := luidToAlias(lo.LUID)
	if err != nil || alias != lo.Alias {
		t.Fatalf("luid %d -> %q %v, want %q", lo.LUID, alias, err, lo.Alias)
	}
	if _, err := aliasToLUID("noctis-no-such-interface"); !errors.Is(err, errNoInterface) {
		t.Fatalf("an unknown alias: %v", err)
	}
	if _, err := luidToAlias(1<<63 | 12345); !errors.Is(err, errNoInterface) {
		t.Fatalf("an unknown luid: %v", err)
	}
}

// The adapters' MACs (review C4's external-switch test) are the ones the
// system reports for each interface.
func TestWinNetAdapterMACs(t *testing.T) {
	as, err := listAdapters()
	if err != nil {
		t.Fatal(err)
	}
	ifs, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	byIndex := map[int]string{}
	for _, i := range ifs {
		byIndex[i.Index] = i.HardwareAddr.String()
	}
	seen := 0
	for _, a := range as {
		if a.NotPresent || a.Index == 0 {
			continue
		}
		want, ok := byIndex[int(a.Index)]
		if !ok {
			continue
		}
		if a.MAC != want {
			t.Errorf("%s: MAC %q, want %q", a.Alias, a.MAC, want)
		}
		if a.MAC != "" {
			seen++
		}
	}
	if seen == 0 {
		t.Fatal("no adapter reported a MAC")
	}
}

// While a capture runs (NOCTIS_TEST_CAPTURE=1 says one does), the adapter
// named noctis0 is recognised as the capture's own Wintun adapter, so the
// route cleaner acts on it (review C5), and no other adapter is.
func TestLiveCaptureAdapterIdentity(t *testing.T) {
	if os.Getenv("NOCTIS_TEST_CAPTURE") == "" {
		t.Skip("set NOCTIS_TEST_CAPTURE=1 while a mode 3 capture runs")
	}
	luid, err := aliasToLUID(CaptureIface)
	if err != nil {
		t.Fatal(err)
	}
	ours := captureAdapterLUID(listAdapters)
	if ok, err := ours(luid); !ok || err != nil {
		as, _ := listAdapters()
		t.Fatalf("noctis0 (LUID %d) is not recognised: %v %v; adapters %+v", luid, ok, err, as)
	}
	as, err := listAdapters()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.LUID == luid {
			t.Logf("noctis0: name %s description %q", a.Name, a.Description)
			continue
		}
		if ok, _ := ours(a.LUID); ok {
			t.Errorf("%s (%s) taken for the capture's adapter", a.Alias, a.Name)
		}
	}
}

func TestWinNetTCPTable(t *testing.T) {
	rows, err := tcp4Table()
	if err != nil {
		t.Fatal(err)
	}
	// Some service listens on every Windows machine (RPC on 135).
	listening := 0
	for _, r := range rows {
		if r.State == tcpListen {
			listening++
		}
	}
	if listening == 0 {
		t.Fatalf("no listener among %d rows", len(rows))
	}
}

// A transaction that fails or panics leaves the engine as it found it: no
// provider, no sublayer, no filter.
func TestWFPLiveTransactionAbort(t *testing.T) {
	elevated(t)
	p := newLiveTestWFP(t)
	if err := p.Flush(Anchor); err != nil {
		t.Fatalf("removing a leftover test filter: %v", err)
	}
	permit := wfpFilter{Weight: 9, Action: wfpPermit, Persistent: true, Matches: []wfpMatch{{Field: wfpLoopback}}}
	permit.Key = deriveWFPKey(wfpTestSublayerID, formatWFPFilter(permit))
	fill := func(tx wfpTxn) {
		for _, err := range []error{tx.AddProvider(), tx.AddSublayer(), tx.AddFilter(permit)} {
			if err != nil {
				t.Fatal(err)
			}
		}
		if fs, err := tx.Filters(); err != nil || len(fs) != 1 {
			t.Fatalf("inside the transaction: %d filters, %v", len(fs), err)
		}
	}
	nothingLeft := func(when string) {
		t.Helper()
		prov, sub, err := p.api.Objects()
		if err != nil || prov || sub {
			t.Fatalf("%s: provider %v, sublayer %v, %v", when, prov, sub, err)
		}
		if fs, err := p.api.Filters(); err != nil || len(fs) != 0 {
			t.Fatalf("%s: %d filters, %v", when, len(fs), err)
		}
	}

	stop := errors.New("stop here")
	err := p.api.Transaction(func(tx wfpTxn) error {
		fill(tx)
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("transaction: %v", err)
	}
	nothingLeft("after an error")

	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recovered %v", r)
			}
		}()
		_ = p.api.Transaction(func(tx wfpTxn) error {
			fill(tx)
			panic("boom")
		})
	}()
	nothingLeft("after a panic")
}

// wfpDialHelper is the argument after "--" that makes this test binary dial
// once and write the outcome to a file (the next argument), for a run as
// LocalSystem through the task scheduler, which passes no environment.
const wfpDialHelper = "wfp-dial-helper"

// TestWFPLiveExemptsOnlyTheSystemCore checks what the filter's hard permit
// matches, not only that it reads back: under the test guard, the core's path
// leaves only as LocalSystem (review H2), and LocalSystem leaves only as the
// core's path. Opt-in: NOCTIS_TEST_DIAL names a host:port this machine reaches
// over TCP (on the QEMU VM, 10.0.2.2 and a port the Mac serves). The guard
// takes the machine off the network for the run; established sessions stay.
func TestWFPLiveExemptsOnlyTheSystemCore(t *testing.T) {
	if args := flag.Args(); len(args) == 3 && args[0] == wfpDialHelper {
		out := "ok"
		if c, err := net.DialTimeout("tcp", args[2], 3*time.Second); err != nil {
			out = err.Error()
		} else {
			c.Close()
		}
		_ = os.WriteFile(args[1], []byte(out), 0o644)
		return
	}
	target := os.Getenv("NOCTIS_TEST_DIAL")
	if target == "" {
		t.Skip("set NOCTIS_TEST_DIAL to a host:port this machine reaches")
	}
	elevated(t)
	exe := testExe(t)
	dir, err := os.MkdirTemp(os.Getenv("SystemRoot")+`\Temp`, "noctis-wfp-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	other := filepath.Join(dir, "other.exe")
	copyFile(t, exe, other)
	asSystem := func(prog string) string {
		t.Helper()
		const task = "noctis-wfp-test"
		out := filepath.Join(dir, fmt.Sprintf("out-%d", time.Now().UnixNano()))
		tr := fmt.Sprintf(`"%s" -test.run=^TestWFPLiveExemptsOnlyTheSystemCore$ -- %s "%s" %s`, prog, wfpDialHelper, out, target)
		for _, args := range [][]string{
			{"/create", "/tn", task, "/tr", tr, "/sc", "once", "/st", "00:00", "/ru", "SYSTEM", "/f"},
			{"/run", "/tn", task},
		} {
			if b, err := exec.Command("schtasks", args...).CombinedOutput(); err != nil {
				t.Fatalf("schtasks %v: %v\n%s", args, err, b)
			}
		}
		defer exec.Command("schtasks", "/delete", "/tn", task, "/f").Run()
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if b, err := os.ReadFile(out); err == nil && len(b) > 0 {
				return string(b)
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s as LocalSystem wrote no outcome", prog)
			}
		}
	}
	dial := func() error {
		c, err := net.DialTimeout("tcp", target, 3*time.Second)
		if err == nil {
			c.Close()
		}
		return err
	}
	if err := dial(); err != nil {
		t.Skipf("%s is not reachable without the guard: %v", target, err)
	}
	if got := asSystem(exe); got != "ok" {
		t.Skipf("the core's path as LocalSystem cannot reach %s without the guard: %s", target, got)
	}

	p := newLiveTestWFP(t)
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	rendered, err := p.Render("", 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(Anchor, rendered); err != nil {
		t.Fatal(err)
	}
	if err := dial(); err == nil {
		t.Error("the core's path as an administrator, not LocalSystem, got out")
	} else {
		t.Logf("the core's path as an administrator: %v", err)
	}
	if got := asSystem(exe); got != "ok" {
		t.Errorf("the core's path as LocalSystem was blocked: %s", got)
	}
	if got := asSystem(other); got == "ok" {
		t.Error("another program as LocalSystem got out")
	} else {
		t.Logf("another program as LocalSystem: %s", got)
	}
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	if err := dial(); err != nil {
		t.Errorf("no way out after the flush: %v", err)
	}
}
