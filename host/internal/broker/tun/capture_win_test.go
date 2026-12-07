package tun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// The Windows capture's logic, tested on any OS over the fakes its seams take.

func TestCaptureConfigWindowsGolden(t *testing.T) {
	for _, c := range [][2]string{{"proxy", "respect-rules"}, {"proxy", "bypass"}, {"block", "respect-rules"}} {
		t.Run(c[0]+"-"+c[1], func(t *testing.T) {
			got, err := CaptureConfigFor("windows", specFor("windows", c[0], c[1]), gw, 18081, nil)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "capture-"+c[0]+"-"+c[1]+"-windows.json")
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
		})
	}
}

// Windows takes linux's form: the named interface, gvisor, no resolver routes.
func TestCaptureConfigWindowsIsLinux(t *testing.T) {
	for _, v6 := range []string{"proxy", "block"} {
		for _, lan := range []string{"respect-rules", "bypass"} {
			lin, err := CaptureConfigFor("linux", specFor("linux", v6, lan), gw, 18081, nil)
			if err != nil {
				t.Fatal(err)
			}
			win, err := CaptureConfigFor("windows", specFor("windows", v6, lan), gw, 18081, nil)
			if err != nil {
				t.Fatal(err)
			}
			if string(lin) != string(win) {
				t.Fatalf("%s-%s: windows differs from linux:\n%s", v6, lan, win)
			}
		}
	}
}

func TestCaptureConfigWindowsRefuses(t *testing.T) {
	_, err := CaptureConfigFor("windows", specFor("windows", "proxy", "respect-rules"), gw, 18081, []netip.Addr{netip.MustParseAddr("10.0.0.1")})
	if err == nil || !strings.Contains(err.Error(), "routes every resolver itself") {
		t.Fatalf("resolvers: err = %v", err)
	}
	s := specFor("windows", "proxy", "respect-rules")
	s.Stack = "system"
	if _, err := CaptureConfigFor("windows", s, gw, 18081, nil); err == nil || !strings.Contains(err.Error(), "stack system") {
		t.Fatalf("system stack: err = %v", err)
	}
}

func TestNamedCapture(t *testing.T) {
	for name, want := range map[string]bool{"noctis0": true, "noctis1": false, "Noctis0": false, "utun3": false, "": false} {
		if got := namedCapture(name); got != want {
			t.Errorf("namedCapture(%q) = %v", name, got)
		}
	}
}

// winAdapters is a machine with an Ethernet adapter, the capture's and a
// look-alike carrying the same /30 under another name.
func winAdapters() []netAdapter {
	return []netAdapter{
		{Alias: "Ethernet", Index: 7, MTU: 1500, Up: true, Gateway: true,
			Addrs: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{Alias: "noctis0", Index: 23, Index6: 23, MTU: 9000, Up: true,
			Addrs: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30"), netip.MustParsePrefix("fdfe:dcba:9876::1/126")}},
		{Alias: "tun0", Index: 30, MTU: 9000, Up: true,
			Addrs: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30")}},
	}
}

func TestWinProbeDefaultVia(t *testing.T) {
	var asked []netip.Addr
	p := winProbe{
		adapters:  func() ([]netAdapter, error) { return winAdapters(), nil },
		bestIndex: func(a netip.Addr) (uint32, error) { asked = append(asked, a); return 23, nil },
	}
	via, err := p.DefaultVia()
	if err != nil || via != "noctis0" {
		t.Fatalf("via %q err %v", via, err)
	}
	if fmt.Sprint(asked) != "[8.8.8.8]" {
		t.Fatalf("asked %v", asked)
	}
	p.bestIndex = func(netip.Addr) (uint32, error) { return 99, nil }
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "99") {
		t.Fatalf("unknown index: err = %v", err)
	}
	p.bestIndex = func(netip.Addr) (uint32, error) { return 0, errors.New("no route") }
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "no route") {
		t.Fatalf("no route: err = %v", err)
	}
	p.bestIndex = func(netip.Addr) (uint32, error) { return 7, nil }
	p.adapters = func() ([]netAdapter, error) { return nil, errors.New("gaa failed") }
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "gaa failed") {
		t.Fatalf("adapters: err = %v", err)
	}
}

func TestWinProbeInterfacesAndExists(t *testing.T) {
	p := winProbe{adapters: func() ([]netAdapter, error) { return winAdapters(), nil }}
	names, err := p.Interfaces()
	if err != nil || fmt.Sprint(names) != "[Ethernet noctis0 tun0]" {
		t.Fatalf("names %v err %v", names, err)
	}
	if !p.Exists("noctis0") || p.Exists("noctis1") {
		t.Fatal("exists")
	}
	p.adapters = func() ([]netAdapter, error) { return nil, errors.New("x") }
	if p.Exists("noctis0") {
		t.Fatal("an unreadable list reads as present")
	}
}

func TestWinProbeIsCapture(t *testing.T) {
	ads := winAdapters()
	p := winProbe{adapters: func() ([]netAdapter, error) { return ads, nil }}
	if !p.IsCapture("noctis0", false) || !p.IsCapture("noctis0", true) {
		t.Fatal("the capture was not recognised")
	}
	if p.IsCapture("tun0", false) || p.IsCapture("Ethernet", false) {
		t.Fatal("another adapter passed")
	}
	// Without its IPv6 address it is the capture only when no v6 is wanted.
	ads[1].Addrs = ads[1].Addrs[:1]
	if !p.IsCapture("noctis0", false) || p.IsCapture("noctis0", true) {
		t.Fatal("v6")
	}
	// Another /30 address is not the capture's.
	ads[1].Addrs = []netip.Prefix{netip.MustParsePrefix("172.19.0.2/30")}
	if p.IsCapture("noctis0", false) {
		t.Fatal("the wrong address passed")
	}
	// The MTU is not required until it is measured.
	ads[1].Addrs = []netip.Prefix{netip.MustParsePrefix("172.19.0.1/30")}
	ads[1].MTU = 65535
	if !p.IsCapture("noctis0", false) {
		t.Fatal("the MTU was required")
	}
	old := requireCaptureMTU
	t.Cleanup(func() { requireCaptureMTU = old })
	requireCaptureMTU = true
	if p.IsCapture("noctis0", false) {
		t.Fatal("a required MTU was not checked")
	}
	ads[1].MTU = 9000
	if !p.IsCapture("noctis0", false) {
		t.Fatal("MTU 9000 failed")
	}
	p.adapters = func() ([]netAdapter, error) { return nil, errors.New("x") }
	if p.IsCapture("noctis0", false) {
		t.Fatal("an unreadable adapter passed")
	}
}

// fakeRoutes is a route table: rows by LUID, deletions recorded.
type fakeRoutes struct {
	rows    []winRoute
	luid    uint64
	luidErr error
	deleted []string
	// sticky routes survive their deletion; gone ones are already gone when deleted.
	sticky, gone map[string]bool
	delErr       error
	listErr      error
	// foreign makes the adapter named noctis0 another program's; oursErr
	// fails the check.
	foreign bool
	oursErr error
}

func (f *fakeRoutes) api() winRouteAPI {
	return winRouteAPI{
		luid: func(alias string) (uint64, error) {
			if alias != "noctis0" {
				return 0, fmt.Errorf("asked for %q", alias)
			}
			return f.luid, f.luidErr
		},
		ours: func(luid uint64) (bool, error) {
			if luid != f.luid {
				return false, fmt.Errorf("asked about LUID %d", luid)
			}
			return !f.foreign, f.oursErr
		},
		list: func() ([]winRoute, error) { return append([]winRoute(nil), f.rows...), f.listErr },
		del: func(r winRoute) error {
			f.deleted = append(f.deleted, r.Dest)
			if f.delErr != nil {
				return f.delErr
			}
			if f.gone[r.Dest] {
				return errRouteGone
			}
			if !f.sticky[r.Dest] {
				for i, x := range f.rows {
					if x.Dest == r.Dest && x.LUID == r.LUID {
						f.rows = append(f.rows[:i], f.rows[i+1:]...)
						break
					}
				}
			}
			return nil
		},
	}
}

func coreRoutes() []winRoute {
	return []winRoute{
		{LUID: 1, Dest: "0.0.0.0/0"},
		{LUID: 77, Dest: "0.0.0.0/0"},
		{LUID: 77, Dest: "::/0"},
		{LUID: 1, Dest: "192.168.1.0/24"},
	}
}

func TestWinRouteCleanerDeletesOnlyTheCaptures(t *testing.T) {
	f := &fakeRoutes{rows: coreRoutes(), luid: 77}
	if err := cleanWinRoutes(f.api())(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.deleted) != "[0.0.0.0/0 ::/0]" {
		t.Fatalf("deleted %v", f.deleted)
	}
	if len(f.rows) != 2 || f.rows[0].LUID != 1 || f.rows[1].LUID != 1 {
		t.Fatalf("left %v", f.rows)
	}
}

// Another program's adapter that holds the name noctis0 is not the capture's
// (review C5): none of its routes is touched, its default route included.
func TestWinRouteCleanerLeavesAForeignAdapter(t *testing.T) {
	f := &fakeRoutes{rows: coreRoutes(), luid: 77, foreign: true}
	if err := cleanWinRoutes(f.api())(); err != nil || len(f.deleted) != 0 {
		t.Fatalf("err %v deleted %v", err, f.deleted)
	}
	// An adapter that cannot be identified is not cleaned either: the
	// teardown stops with the filter up and is retried.
	f = &fakeRoutes{rows: coreRoutes(), luid: 77, oursErr: errors.New("GetAdaptersAddresses: busy")}
	if err := cleanWinRoutes(f.api())(); err == nil || !strings.Contains(err.Error(), "busy") || len(f.deleted) != 0 {
		t.Fatalf("err %v deleted %v", err, f.deleted)
	}
}

// The capture's adapter is the Wintun adapter sing-tun creates for noctis0,
// recognised by the GUID it derives from the name; the alias alone is not
// enough.
func TestCaptureWintunAdapter(t *testing.T) {
	ours := netAdapter{Alias: "noctis0", Name: "{A8A7794D-DE81-86D7-B27E-8A475009199B}"}
	lower := ours
	lower.Name = strings.ToLower(ours.Name)
	other := ours
	other.Name = "{0B5D6E04-1F3E-4C1A-9B57-3E0F1D2A6C11}"
	renamed := ours
	renamed.Alias = "Ethernet 3"
	for _, tc := range []struct {
		a    netAdapter
		want bool
	}{{ours, true}, {lower, true}, {other, false}, {renamed, false}} {
		if got := isCaptureAdapter(tc.a); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.a, got, tc.want)
		}
	}
	luidOurs := captureAdapterLUID(func() ([]netAdapter, error) {
		return []netAdapter{{Alias: "Ethernet", LUID: 1}, {Alias: "noctis0", Name: ours.Name, LUID: 77}}, nil
	})
	if ok, err := luidOurs(77); !ok || err != nil {
		t.Errorf("ours: %v %v", ok, err)
	}
	if ok, err := luidOurs(1); ok || err != nil {
		t.Errorf("Ethernet: %v %v", ok, err)
	}
	if ok, err := luidOurs(5); ok || err != nil {
		t.Errorf("an absent LUID: %v %v", ok, err)
	}
	failing := captureAdapterLUID(func() ([]netAdapter, error) { return nil, errors.New("busy") })
	if _, err := failing(77); err == nil {
		t.Error("a failed listing identified the adapter")
	}
}

func TestWinRouteCleanerAbsentAdapterIsDone(t *testing.T) {
	f := &fakeRoutes{rows: coreRoutes(), luidErr: fmt.Errorf("interface: %w", errNoInterface)}
	if err := cleanWinRoutes(f.api())(); err != nil || len(f.deleted) != 0 {
		t.Fatalf("err %v deleted %v", err, f.deleted)
	}
}

func TestWinRouteCleanerFailures(t *testing.T) {
	f := &fakeRoutes{rows: coreRoutes(), luidErr: errors.New("access denied")}
	if err := cleanWinRoutes(f.api())(); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("luid: %v", err)
	}
	f = &fakeRoutes{rows: coreRoutes(), luid: 77, listErr: errors.New("table gone")}
	if err := cleanWinRoutes(f.api())(); err == nil || !strings.Contains(err.Error(), "table gone") {
		t.Fatalf("list: %v", err)
	}
	f = &fakeRoutes{rows: coreRoutes(), luid: 77, sticky: map[string]bool{"::/0": true}}
	if err := cleanWinRoutes(f.api())(); err == nil || !strings.Contains(err.Error(), "1 route(s)") {
		t.Fatalf("sticky: %v", err)
	}
	f = &fakeRoutes{rows: coreRoutes(), luid: 77, delErr: errors.New("denied")}
	if err := cleanWinRoutes(f.api())(); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("delete: %v", err)
	}
	// A route that went between the listing and its deletion is what was wanted,
	// as long as the second listing agrees.
	// The fake removes nothing for a gone route, so the second listing drops it.
	f = &fakeRoutes{rows: coreRoutes(), luid: 77, gone: map[string]bool{"::/0": true}}
	api := f.api()
	list := api.list
	calls := 0
	api.list = func() ([]winRoute, error) {
		calls++
		rows, err := list()
		if calls > 1 {
			var kept []winRoute
			for _, r := range rows {
				if r.Dest != "::/0" {
					kept = append(kept, r)
				}
			}
			rows = kept
		}
		return rows, err
	}
	if err := cleanWinRoutes(api)(); err != nil {
		t.Fatalf("gone: %v", err)
	}
}

func TestBootIDFrom(t *testing.T) {
	if got := bootIDFrom(42, true, time.Time{}, 0); got != "42" {
		t.Fatalf("id: %q", got)
	}
	now := time.Date(2026, 12, 6, 10, 30, 40, 0, time.FixedZone("x", 3*3600))
	got := bootIDFrom(0, false, now, 2*time.Hour+10*time.Second)
	if got != "2026-12-06T05:31:00Z" {
		t.Fatalf("boot time: %q", got)
	}
	// Two reads seconds apart still name the same boot.
	if again := bootIDFrom(0, false, now.Add(3*time.Second), 2*time.Hour+13*time.Second); again != got {
		t.Fatalf("unstable: %q vs %q", again, got)
	}
}

func TestSplitCommandLine(t *testing.T) {
	for in, want := range map[string][]string{
		`a b  c`:                       {"a", "b", "c"},
		`"C:\Program Files\x.exe" run`: {`C:\Program Files\x.exe`, "run"},
		`x -D "C:\Program Data\cap"`:   {"x", "-D", `C:\Program Data\cap`},
		`x a\\b "a\"b" "c\\"`:          {"x", `a\\b`, `a"b`, `c\`},
		`x ""`:                         {"x", ""},
		"x\t-D\tdir":                   {"x", "-D", "dir"},
		``:                             nil,
	} {
		if got := splitCommandLine(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitCommandLine(%q) = %q, want %q", in, got, want)
		}
	}
}

const (
	winCore = `C:\Program Files\Noctis\1.7.0-abc\sing-box.exe`
	winDir  = `C:\ProgramData\Noctis\capture`
)

func winRows() []procRow {
	cmd := `"` + winCore + `" run -c ` + winDir + `\capture.json -D ` + winDir
	return []procRow{
		{PID: 4, Image: winCore, Cmdline: cmd},                                   // System's pid: never
		{PID: 412, Image: winCore, Cmdline: cmd},                                 // the orphan
		{PID: 413, Image: strings.ToLower(winCore), Cmdline: cmd},                // the same path in another case
		{PID: 414, Image: `C:\Users\u\sing-box.exe`, Cmdline: cmd},               // a user's copy
		{PID: 415, Image: winCore, Cmdline: `"` + winCore + `" run -D C:\tmp\x`}, // another -D
		{PID: 416, Image: winCore, Cmdline: `"` + winCore + `" run -D ` + winDir + `2`},
		{PID: 417, Image: `C:\Windows\notepad.exe`, Cmdline: `notepad -D ` + winDir}, // names the dir, is not the core
		{PID: 418, Image: winCore, Cmdline: `"` + winCore + `" run -D "` + winDir + `" -c x`},
		{PID: 419, Image: winCore, Cmdline: `"` + winCore + `" run -c ` + winDir}, // no -D
		{PID: 420, Image: winCore, Cmdline: `-D ` + winDir},                       // -D as the program name
	}
}

func TestWindowsOrphans(t *testing.T) {
	got := windowsOrphans(winRows(), winCore, winDir)
	if fmt.Sprint(got) != "[412 413 418]" {
		t.Fatalf("matched %v, want [412 413 418]", got)
	}
	if got := windowsOrphans(winRows(), `C:\other\sing-box.exe`, winDir); len(got) != 0 {
		t.Fatalf("another core: %v", got)
	}
}

func TestOrphansFromJSON(t *testing.T) {
	b, err := json.Marshal(winRows())
	if err != nil {
		t.Fatal(err)
	}
	got, err := orphansFromJSON(string(b), winCore, winDir, 0)
	if err != nil || fmt.Sprint(got) != "[412 413 418]" {
		t.Fatalf("got %v err %v", got, err)
	}
	// A command line cannot forge a row: it is a JSON string, newlines and all.
	evil := []procRow{{PID: 500, Image: `C:\evil.exe`, Cmdline: "x\n{\"pid\":1,\"image\":\"" + strings.ReplaceAll(winCore, `\`, `\\`) + "\"}"}}
	b, _ = json.Marshal(evil)
	if got, err := orphansFromJSON(string(b), winCore, winDir, 0); err != nil || len(got) != 0 {
		t.Fatalf("forged: %v %v", got, err)
	}
	if _, err := orphansFromJSON("not json", winCore, winDir, 0); err == nil {
		t.Fatal("garbage was read as no orphans")
	}
}

func TestFlushDNSWith(t *testing.T) {
	var calls []string
	api := func(err error) func() error {
		return func() error { calls = append(calls, "api"); return err }
	}
	ipconfig := func(err error) func() error {
		return func() error { calls = append(calls, "ipconfig"); return err }
	}
	if err := flushDNSWith(api(nil), ipconfig(nil)); err != nil || fmt.Sprint(calls) != "[api]" {
		t.Fatalf("api works: %v %v", err, calls)
	}
	calls = nil
	if err := flushDNSWith(api(errors.New("missing")), ipconfig(nil)); err != nil || fmt.Sprint(calls) != "[api ipconfig]" {
		t.Fatalf("fallback: %v %v", err, calls)
	}
	calls = nil
	err := flushDNSWith(api(errors.New("missing")), ipconfig(errors.New("exit 1")))
	if err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "exit 1") {
		t.Fatalf("both fail: %v", err)
	}
}

// sidInfo describes a Windows file or directory as VerifyCore's rule reads it.
func sidInfo(dir bool, owner string, acl ...privileged.DACLEntry) CoreInfo {
	info := CoreInfo{Regular: !dir, OwnerUID: -1, SIDs: true, OwnerSID: owner, ACL: acl}
	if dir {
		info.Mode = fs.ModeDir
	}
	return info
}

const (
	sidSystem = "S-1-5-18"
	sidAdmins = "S-1-5-32-544"
	sidUsers  = "S-1-5-32-545"
	sidAuth   = "S-1-5-11"
	sidTI     = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	sidUser   = "S-1-5-21-1-2-3-1001"
)

func TestRootOnlyWindowsFile(t *testing.T) {
	// The installed core's descriptor is D:P(A;;GA;;;SY)(A;;GA;;;BA): its path
	// is a firewall exemption, so nobody else may even run it (H2).
	ok := []CoreInfo{
		sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidSystem, Mask: 0x1f01ff}, privileged.DACLEntry{SID: sidAdmins, Mask: 0x1f01ff}),
		sidInfo(false, sidSystem),
		sidInfo(false, sidTI, privileged.DACLEntry{SID: sidSystem, Mask: 0x1f01ff}),
		// Reading it is not running it: doctor may hash it.
		sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidSystem, Mask: 0x1f01ff}, privileged.DACLEntry{SID: sidUsers, Mask: 0x120089}),
	}
	for i, info := range ok {
		if err := rootOnly(`C:\x\sing-box.exe`, info); err != nil {
			t.Errorf("ok %d: %v", i, err)
		}
	}
	bad := map[string]CoreInfo{
		"owned by":                  sidInfo(false, sidUser),
		"owned by \"\"":             sidInfo(false, ""),
		"S-1-5-32-545":              sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidUsers, Mask: 0x2}),    // write data
		"S-1-5-11":                  sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidAuth, Mask: 0x10000}), // delete
		"S-1-5-21-1-2-3-1001":       sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidUser, Mask: 0x40000}), // write DAC
		"lets \"\"":                 sidInfo(false, sidAdmins, privileged.DACLEntry{SID: "", Mask: 0xffffffff}),   // unreadable entry
		"S-1-5-21-1-2-3-1001 (inh)": sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidUser, Mask: 0x2, InheritOnly: true}),
		"S-1-3-0":                   sidInfo(false, sidAdmins, privileged.DACLEntry{SID: "S-1-3-0", Mask: 0x10000000}), // creator owner on a file
		"\"S-1-5-32-545\" execute":  sidInfo(false, sidAdmins, privileged.DACLEntry{SID: sidUsers, Mask: 0x1200a9}),    // the old install's read+execute
		"\"" + sidTI + "\" execute": sidInfo(false, sidTI, privileged.DACLEntry{SID: sidTI, Mask: 0x1f01ff}),
	}
	for want, info := range bad {
		err := rootOnly(`C:\x\sing-box.exe`, info)
		if err == nil || !strings.Contains(err.Error(), strings.TrimSuffix(want, " (inh)")) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestRootOnlyWindowsDirectory(t *testing.T) {
	// C:\ as Windows 11 ships it: Authenticated Users may add a folder there and
	// hand Modify down to what is made inside, neither of which touches a path
	// that already exists.
	root := sidInfo(true, sidTI,
		privileged.DACLEntry{SID: sidAdmins, Mask: 0x1f01ff}, privileged.DACLEntry{SID: sidSystem, Mask: 0x1f01ff},
		privileged.DACLEntry{SID: sidUsers, Mask: 0x1200a9},
		privileged.DACLEntry{SID: sidAuth, Mask: 0x1301bf, InheritOnly: true},
		privileged.DACLEntry{SID: sidAuth, Mask: 0x4})
	if err := rootOnly(`C:\`, root); err != nil {
		t.Fatalf("C:\\: %v", err)
	}
	// ProgramData lets Users create files in it: refused, so a core is never
	// trusted beside a file anyone could have put there.
	pd := sidInfo(true, sidSystem, privileged.DACLEntry{SID: sidUsers, Mask: 0x116})
	if err := rootOnly(`C:\ProgramData`, pd); err == nil || !strings.Contains(err.Error(), sidUsers) {
		t.Fatalf("ProgramData: %v", err)
	}
	for _, mask := range []uint32{0x2, 0x40, 0x10000, 0x40000, 0x80000, 0x10000000, 0x40000000, 0x02000000} {
		d := sidInfo(true, sidAdmins, privileged.DACLEntry{SID: sidUser, Mask: mask})
		if err := rootOnly(`C:\d`, d); err == nil {
			t.Errorf("mask %#x on a directory passed", mask)
		}
	}
	if err := rootOnly(`C:\d`, sidInfo(true, sidUser)); err == nil {
		t.Fatal("a user's directory passed")
	}
	// The directory rule still goes through checkParent: a reparse point is refused first.
	old := statPath
	t.Cleanup(func() { statPath = old })
	link := sidInfo(true, sidAdmins)
	link.Symlink = true
	statPath = func(string) (CoreInfo, error) { return link, nil }
	if err := checkParent(`C:\d`); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("reparse point: %v", err)
	}
}

func TestWindowsCoreRefusesForeignExecute(t *testing.T) {
	for _, mask := range []uint32{0x20, 0x20000000, 0x10000000, 0x02000000} {
		info := CoreInfo{Regular: true, SIDs: true, OwnerSID: privileged.AdminsSID,
			ACL: []privileged.DACLEntry{{SID: "S-1-5-32-545", Mask: mask}}}
		if err := rootOnly("sing-box.exe", info); err == nil {
			t.Errorf("accepted execute-capable mask %#x", mask)
		}
	}
	info := CoreInfo{Regular: true, SIDs: true, OwnerSID: privileged.AdminsSID,
		ACL: []privileged.DACLEntry{{SID: privileged.TrustedInstallerSID, Mask: 0x20}}}
	if err := rootOnly("sing-box.exe", info); err == nil {
		t.Error("accepted execute permission for TrustedInstaller")
	}
}
