package tun

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"sort"
	"strings"
	"testing"
)

// fakeWFP keeps filters the way the engine does: by key, with the interface
// conditions stored as a LUID only, so Rules has to name them again. Every
// change is recorded in ops (an aborted one too); reads are not. A change made
// outside a transaction fails, and a transaction that fails puts back what it
// found, as WFP aborts one: txns records "commit" or "abort" for each.
type fakeWFP struct {
	provider, sublayer bool
	filters            map[wfpGUID]wfpFilter
	lines              map[wfpGUID]string
	ops                []string
	txns               []string
	inTxn              bool
	running            bool
	openErr            error
	addErr             map[string]error
	deleteErr          map[string]error
	commitErr          error
}

func newFakeWFP() *fakeWFP {
	return &fakeWFP{filters: map[wfpGUID]wfpFilter{}, lines: map[wfpGUID]string{}, running: true}
}

func (f *fakeWFP) Open() error            { return f.openErr }
func (f *fakeWFP) Running() (bool, error) { return f.running, nil }
func (f *fakeWFP) Objects() (bool, bool, error) {
	return f.provider, f.sublayer, nil
}

func (f *fakeWFP) Transaction(fn func(wfpTxn) error) (err error) {
	if f.inTxn {
		return errors.New("fake: a transaction inside a transaction")
	}
	provider, sublayer := f.provider, f.sublayer
	filters, lines := maps.Clone(f.filters), maps.Clone(f.lines)
	f.inTxn = true
	defer func() {
		f.inTxn = false
		if err == nil {
			f.txns = append(f.txns, "commit")
			return
		}
		f.provider, f.sublayer, f.filters, f.lines = provider, sublayer, filters, lines
		f.txns = append(f.txns, "abort")
	}()
	if err := fn(f); err != nil {
		return err
	}
	return f.commitErr
}

func (f *fakeWFP) change() error {
	if !f.inTxn {
		return errors.New("fake: a change outside a transaction")
	}
	return nil
}

func (f *fakeWFP) AddProvider() error {
	if err := f.change(); err != nil {
		return err
	}
	f.ops = append(f.ops, "add provider")
	f.provider = true
	return nil
}

func (f *fakeWFP) AddSublayer() error {
	if err := f.change(); err != nil {
		return err
	}
	if !f.provider {
		return errors.New("fake: sublayer before provider")
	}
	f.ops = append(f.ops, "add sublayer")
	f.sublayer = true
	return nil
}

func (f *fakeWFP) Filters() ([]wfpFilter, error) {
	var out []wfpFilter
	for _, fl := range f.filters {
		out = append(out, fl)
	}
	// The engine's order is its own; Rules must not depend on it.
	sort.Slice(out, func(i, j int) bool { return out[i].Key.String() > out[j].Key.String() })
	return out, nil
}

func (f *fakeWFP) AddFilter(fl wfpFilter) error {
	if err := f.change(); err != nil {
		return err
	}
	line := formatWFPFilter(fl)
	if err := f.addErr[line]; err != nil {
		return err
	}
	if !f.sublayer {
		return errors.New("fake: filter before sublayer")
	}
	if _, ok := f.filters[fl.Key]; ok {
		return errors.New("fake: key already exists")
	}
	f.ops = append(f.ops, "add "+line)
	stored := fl
	stored.Matches = append([]wfpMatch(nil), fl.Matches...)
	for i := range stored.Matches {
		stored.Matches[i].Alias = ""
	}
	f.filters[fl.Key] = stored
	f.lines[fl.Key] = line
	return nil
}

func (f *fakeWFP) DeleteFilter(k wfpGUID) error {
	if err := f.change(); err != nil {
		return err
	}
	fl, ok := f.filters[k]
	if !ok {
		return nil
	}
	line, ok := f.lines[k]
	if !ok {
		line = formatWFPFilter(fl)
	}
	if err := f.deleteErr[line]; err != nil {
		return err
	}
	f.ops = append(f.ops, "delete "+line)
	delete(f.filters, k)
	return nil
}

func (f *fakeWFP) DeleteSublayer() error {
	if err := f.change(); err != nil {
		return err
	}
	if len(f.filters) > 0 {
		return errors.New("fake: sublayer in use")
	}
	if f.sublayer {
		f.ops = append(f.ops, "delete sublayer")
	}
	f.sublayer = false
	return nil
}

func (f *fakeWFP) DeleteProvider() error {
	if err := f.change(); err != nil {
		return err
	}
	if f.sublayer {
		return errors.New("fake: provider in use")
	}
	if f.provider {
		f.ops = append(f.ops, "delete provider")
	}
	f.provider = false
	return nil
}

// AppID mimics FwpmGetAppIdFromFileName0: the drive becomes its device and the
// whole path is lowercased.
func (f *fakeWFP) AppID(path string) (string, error) {
	if !strings.HasPrefix(path, `C:\`) {
		return "", fmt.Errorf("fake: no such file %s", path)
	}
	return strings.ToLower(`\device\harddiskvolume3\` + path[3:]), nil
}

type fakeNet struct {
	ifaces   map[string]uint64
	adapters []netAdapter
	tcp      []tcpRow
	reset    []tcpRow
	resetErr map[netip.AddrPort]error
}

func (n *fakeNet) AliasToLUID(alias string) (uint64, error) {
	if l, ok := n.ifaces[alias]; ok {
		return l, nil
	}
	return 0, errNoInterface
}

func (n *fakeNet) LUIDToAlias(luid uint64) (string, error) {
	for a, l := range n.ifaces {
		if l == luid {
			return a, nil
		}
	}
	return "", errNoInterface
}

func (n *fakeNet) Adapters() ([]netAdapter, error) { return n.adapters, nil }
func (n *fakeNet) TCP4() ([]tcpRow, error)         { return n.tcp, nil }
func (n *fakeNet) ResetTCP4(r tcpRow) error {
	if err := n.resetErr[r.Local]; err != nil {
		return err
	}
	n.reset = append(n.reset, r)
	return nil
}

const wfpTestCore = `C:\Program Files\Noctis\core\sing-box.exe`

func newTestWFP() (*wfpPF, *fakeWFP, *fakeNet) {
	api := newFakeWFP()
	n := &fakeNet{ifaces: map[string]uint64{CaptureIface: 77}}
	return newWFPWith(api, n, wfpTestCore, wfpProviderID, wfpSublayerID), api, n
}

// hyperV is a Hyper-V adapter with its unicast addresses, each with its on-link
// prefix length, as GetAdaptersAddresses reports them.
func hyperV(alias string, luid uint64, gateway bool, addrs ...string) netAdapter {
	a := netAdapter{Alias: alias, Description: "Hyper-V Virtual Ethernet Adapter", LUID: luid, Gateway: gateway}
	for _, s := range addrs {
		a.Addrs = append(a.Addrs, netip.MustParsePrefix(s))
	}
	return a
}

func withMAC(a netAdapter, mac string) netAdapter {
	a.MAC = mac
	return a
}

const wantRespect = "# noctis wfp filter, provider Noctis {100FAAAB-8FB2-4EC5-A6CF-AD9EFC3F8254}, sublayer {7ABF0BF3-9B41-4254-BDE2-4BF0A9F7E64A}\n" +
	"v4 15 permit-hard app `\\device\\harddiskvolume3\\program files\\noctis\\core\\sing-box.exe` user `O:SYG:SYD:(A;;CCRC;;;SY)`\n" +
	"v4 14 permit loopback\n" +
	"v4 13 permit iface luid:77 `noctis0`\n" +
	"v4 12 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto udp lport 68 rport 67\n" +
	"v4 0 block all\n" +
	"v4 0 block all boot\n" +
	"v4 fwd 13 permit oif luid:77 `noctis0`\n" +
	"v4 fwd 0 block all\n" +
	"v6 15 permit-hard app `\\device\\harddiskvolume3\\program files\\noctis\\core\\sing-box.exe` user `O:SYG:SYD:(A;;CCRC;;;SY)`\n" +
	"v6 14 permit loopback\n" +
	"v6 13 permit iface luid:77 `noctis0`\n" +
	"v6 12 permit proto icmpv6 lport 133-137 remote fe80::/10,ff02::/16\n" +
	"v6 12 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto udp lport 546 rport 547\n" +
	"v6 0 block all\n" +
	"v6 0 block all boot\n" +
	"v6 fwd 13 permit oif luid:77 `noctis0`\n" +
	"v6 fwd 0 block all\n"

func TestWFPRenderRespectRules(t *testing.T) {
	p, _, _ := newTestWFP()
	got, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	if got != wantRespect {
		t.Fatalf("rendered:\n%s\nwant:\n%s", got, wantRespect)
	}
	// The gid has no meaning on Windows: the core is let out by its path.
	again, err := p.Render(CaptureIface, 4242, "respect-rules")
	if err != nil || again != got {
		t.Fatalf("the gid changed the filter: %v\n%s", err, again)
	}
}

func TestWFPRenderBypass(t *testing.T) {
	p, _, _ := newTestWFP()
	got, err := p.Render(CaptureIface, 0, "bypass")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{
		"v4 10 permit rport 0-52,54-852,854-65535 remote 10.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16\n",
		"v6 10 permit rport 0-52,54-852,854-65535 remote fc00::/7,fe80::/10\n",
		// What the guests send to the LAN is forwarded there, as nft's forward
		// chain lets it; the forward layer has no ports to leave DNS out by.
		"v4 fwd 10 permit dst 10.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16\n",
		"v6 fwd 10 permit dst fc00::/7,fe80::/10\n",
	} {
		if !strings.Contains(got, l) {
			t.Fatalf("missing %q in\n%s", l, got)
		}
	}
	// Everything respect-rules has is still there, the blocks last per family.
	for _, l := range strings.Split(strings.TrimSpace(wantRespect), "\n")[1:] {
		if !strings.Contains(got, l+"\n") {
			t.Fatalf("bypass lost %q", l)
		}
	}
	if !strings.Contains(got, "v4 10 permit rport 0-52,54-852,854-65535 remote 10.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16\nv4 0 block all\n") {
		t.Fatalf("the v4 block is not last:\n%s", got)
	}
}

func TestWFPRenderForwardLoopback(t *testing.T) {
	p, _, n := newTestWFP()
	n.adapters = []netAdapter{{Alias: "Loopback Pseudo-Interface 1", Type: 24, LUID: 6755399441055744}}
	n.ifaces["Loopback Pseudo-Interface 1"] = 6755399441055744
	got, err := p.Render("", 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	// Forwarded traffic may stay on the machine: to the loopback interface.
	for _, l := range []string{
		"v4 fwd 14 permit oif luid:6755399441055744 `Loopback Pseudo-Interface 1`\nv4 fwd 0 block all\n",
		"v6 fwd 14 permit oif luid:6755399441055744 `Loopback Pseudo-Interface 1`\nv6 fwd 0 block all\n",
	} {
		if !strings.Contains(got, l) {
			t.Fatalf("missing %q in\n%s", l, got)
		}
	}
	// The loopback adapter is no reason for a connect-layer interface permit:
	// loopback traffic is let out by its flag.
	if strings.Contains(got, "permit iface luid:6755399441055744") {
		t.Fatalf("an interface permit for loopback:\n%s", got)
	}
}

func TestWFPRenderInterface(t *testing.T) {
	p, _, n := newTestWFP()
	none, err := p.Render("", 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(none, "iface") {
		t.Fatalf("no interface was asked for:\n%s", none)
	}
	// A capture interface that does not exist (gone, or not created yet) is no
	// permit: there is nothing to let out by it.
	delete(n.ifaces, CaptureIface)
	gone, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	if gone != none {
		t.Fatalf("a missing interface rendered:\n%s", gone)
	}
	if _, err := p.Render("Ethernet", 0, "respect-rules"); err == nil {
		t.Fatal("an interface other than the capture's was rendered")
	}
}

// A Hyper-V adapter that stays on the machine is let out only towards its own
// on-link prefixes: even a misclassified external switch then exposes its own
// subnet, never the internet (review M1). The same holds for what is forwarded
// to it.
func TestWFPRenderHyperV(t *testing.T) {
	ds := hyperV("vEthernet (Default Switch)", 92, false, "172.29.64.1/20")
	ds.Description = "Hyper-V Virtual Ethernet Adapter #2"
	for _, tc := range []struct {
		name     string
		adapters []netAdapter
		want     []string
	}{
		{"none", nil, nil},
		{"one internal", []netAdapter{hyperV("vEthernet (WSL)", 90, false, "172.20.16.1/20", "fe80::1234:5678:9abc:def0/64")}, []string{
			"v4 11 permit iface luid:90 `vEthernet (WSL)` remote 172.20.16.0/20",
			"v4 fwd 11 permit oif luid:90 `vEthernet (WSL)` dst 172.20.16.0/20",
			"v6 11 permit iface luid:90 `vEthernet (WSL)` remote fe80::/64",
			"v6 fwd 11 permit oif luid:90 `vEthernet (WSL)` dst fe80::/64",
		}},
		{"two prefixes of a family, one twice", []netAdapter{hyperV("vEthernet (WSL)", 90, false, "172.20.16.1/20", "172.20.16.9/20", "192.168.50.1/24")}, []string{
			"v4 11 permit iface luid:90 `vEthernet (WSL)` remote 172.20.16.0/20,192.168.50.0/24",
			"v4 fwd 11 permit oif luid:90 `vEthernet (WSL)` dst 172.20.16.0/20,192.168.50.0/24",
		}},
		// No address of its own (or only a /0, which scopes nothing): nothing
		// to let out.
		{"no prefix", []netAdapter{hyperV("vEthernet (WSL)", 90, false), hyperV("vEthernet (Odd)", 93, false, "10.1.2.3/0")}, nil},
		// An external switch's host vNIC with a static address and no gateway
		// reads as internal by its description; Hyper-V gives it the bound
		// physical NIC's MAC, which tells it apart (review C4).
		{"external switch without a gateway", []netAdapter{
			withMAC(hyperV("vEthernet (External)", 91, false, "192.168.1.20/24"), "00:1c:42:aa:bb:cc"),
			{Alias: "Ethernet", Description: "Intel(R) Ethernet Connection", LUID: 5, MAC: "00:1c:42:aa:bb:cc"},
		}, nil},
		// Internal switches share no MAC with a physical NIC; two Hyper-V
		// adapters with the same MAC, or adapters with none, prove nothing.
		{"internal, MACs of its own", []netAdapter{
			withMAC(hyperV("vEthernet (WSL)", 90, false, "172.20.16.1/20"), "00:15:5d:01:02:03"),
			withMAC(hyperV("vEthernet (Other)", 94, false, "172.30.0.1/24"), "00:15:5d:01:02:03"),
			hyperV("vEthernet (No MAC)", 95, false, "172.31.0.1/24"),
			{Alias: "noctis0", Description: "sing-tun Tunnel", LUID: 77},
			{Alias: "Ethernet", Description: "Intel(R) Ethernet Connection", LUID: 5, MAC: "00:1c:42:aa:bb:cc"},
		}, []string{
			"v4 11 permit iface luid:90 `vEthernet (WSL)` remote 172.20.16.0/20",
			"v4 11 permit iface luid:94 `vEthernet (Other)` remote 172.30.0.0/24",
			"v4 11 permit iface luid:95 `vEthernet (No MAC)` remote 172.31.0.0/24",
			"v4 fwd 11 permit oif luid:90 `vEthernet (WSL)` dst 172.20.16.0/20",
			"v4 fwd 11 permit oif luid:94 `vEthernet (Other)` dst 172.30.0.0/24",
			"v4 fwd 11 permit oif luid:95 `vEthernet (No MAC)` dst 172.31.0.0/24",
		}},
		{"two internal and an external", []netAdapter{
			hyperV("vEthernet (WSL)", 90, false, "172.20.16.1/20"),
			hyperV("vEthernet (External)", 91, true, "192.168.1.20/24"),
			ds,
			{Alias: "Ethernet", Description: "Intel(R) Ethernet Connection", LUID: 5, Addrs: []netip.Prefix{netip.MustParsePrefix("192.168.1.21/24")}},
		}, []string{
			"v4 11 permit iface luid:90 `vEthernet (WSL)` remote 172.20.16.0/20",
			"v4 11 permit iface luid:92 `vEthernet (Default Switch)` remote 172.29.64.0/20",
			"v4 fwd 11 permit oif luid:90 `vEthernet (WSL)` dst 172.20.16.0/20",
			"v4 fwd 11 permit oif luid:92 `vEthernet (Default Switch)` dst 172.29.64.0/20",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, n := newTestWFP()
			n.adapters = tc.adapters
			for _, a := range tc.adapters {
				n.ifaces[a.Alias] = a.LUID
			}
			got, err := p.Render("", 0, "respect-rules")
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, l := range strings.Split(got, "\n") {
				if strings.Contains(l, " 11 ") {
					lines = append(lines, l)
				}
			}
			if strings.Join(lines, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestWFPRenderRefuses(t *testing.T) {
	p, _, _ := newTestWFP()
	if _, err := p.Render("", 0, "open"); err == nil {
		t.Fatal("an unknown lan policy was rendered")
	}
	noCore := newWFPWith(newFakeWFP(), &fakeNet{}, "", wfpProviderID, wfpSublayerID)
	if _, err := noCore.Render("", 0, "respect-rules"); err == nil {
		t.Fatal("a filter with no core to let out was rendered")
	}
	badCore := newWFPWith(newFakeWFP(), &fakeNet{}, `D:\nowhere.exe`, wfpProviderID, wfpSublayerID)
	if _, err := badCore.Render("", 0, "respect-rules"); err == nil {
		t.Fatal("a core path with no app id was rendered")
	}
}

func loadRendered(t *testing.T, p *wfpPF, iface, lan string) string {
	t.Helper()
	r, err := p.Render(iface, 0, lan)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load(Anchor, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWFPRoundTrip(t *testing.T) {
	for _, lan := range []string{"respect-rules", "bypass"} {
		for _, iface := range []string{"", CaptureIface} {
			p, _, n := newTestWFP()
			n.adapters = []netAdapter{
				hyperV("vEthernet (WSL)", 90, false, "172.20.16.1/20", "fe80::1/64"),
				hyperV("vEthernet (Default Switch)", 92, false, "172.29.64.1/20"),
				{Alias: "Loopback Pseudo-Interface 1", Type: 24, LUID: 6755399441055744},
			}
			n.ifaces["vEthernet (WSL)"], n.ifaces["vEthernet (Default Switch)"] = 90, 92
			n.ifaces["Loopback Pseudo-Interface 1"] = 6755399441055744
			r := loadRendered(t, p, iface, lan)
			back, err := p.Rules(Anchor)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Verify(r, back); err != nil {
				t.Fatalf("%s %q: %v\nrendered\n%s\nread back\n%s", lan, iface, err, r, back)
			}
			// The boot-time blocks and the forward layer are part of what is
			// verified, as any other line.
			for _, l := range []string{"v4 0 block all boot\n", "v6 0 block all boot\n", "v4 fwd 0 block all\n", "v6 fwd 0 block all\n"} {
				if !strings.Contains(back, l) {
					t.Fatalf("%s %q: no %q read back:\n%s", lan, iface, l, back)
				}
			}
		}
	}
}

func TestWFPVerifyNamesTheFirstDifference(t *testing.T) {
	p, api, _ := newTestWFP()
	r := loadRendered(t, p, CaptureIface, "respect-rules")
	readBack := func() string {
		back, err := p.Rules(Anchor)
		if err != nil {
			t.Fatal(err)
		}
		return back
	}

	// A permit that is gone.
	for k, f := range api.filters {
		if formatWFPFilter(f) == "v4 14 permit loopback" {
			delete(api.filters, k)
		}
	}
	err := p.Verify(r, readBack())
	if err == nil || !strings.Contains(err.Error(), "v4 14 permit loopback") {
		t.Fatalf("a missing permit: %v", err)
	}

	// An extra filter.
	p, api, _ = newTestWFP()
	r = loadRendered(t, p, CaptureIface, "respect-rules")
	extra := wfpFilter{Weight: 9, Action: wfpPermit, Persistent: true, Matches: []wfpMatch{{Field: wfpRemote, Prefix: netip.MustParsePrefix("8.8.8.8/32")}}}
	extra.Key = deriveWFPKey(wfpSublayerID, formatWFPFilter(extra))
	api.filters[extra.Key] = extra
	err = p.Verify(r, readBack())
	if err == nil || !strings.Contains(err.Error(), "v4 9 permit remote 8.8.8.8/32") {
		t.Fatalf("an extra filter: %v", err)
	}

	// A core at another path.
	p, _, _ = newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	other := newWFPWith(p.api, p.net, `C:\Other\sing-box.exe`, wfpProviderID, wfpSublayerID)
	r2, err := other.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	err = p.Verify(r2, readBack())
	if err == nil || !strings.Contains(err.Error(), `\other\sing-box.exe`) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("a changed core path: %v", err)
	}

	// An empty read back (nothing loaded) never passes, nor does an empty
	// rendering.
	if err := p.Verify(r, ""); err == nil {
		t.Fatal("an empty read back passed")
	}
	if err := p.Verify("", ""); err == nil {
		t.Fatal("an empty rendering passed")
	}
}

func opsOf(api *fakeWFP) []string {
	o := api.ops
	api.ops = nil
	return o
}

func TestWFPLoadAddsBeforeDeleting(t *testing.T) {
	p, api, _ := newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	first := opsOf(api)
	want := []string{"add provider", "add sublayer",
		"add v4 0 block all", "add v4 0 block all boot", "add v4 fwd 0 block all",
		"add v6 0 block all", "add v6 0 block all boot", "add v6 fwd 0 block all"}
	if len(first) < len(want) || strings.Join(first[:len(want)], "|") != strings.Join(want, "|") {
		t.Fatalf("a first load must make the objects and every block first: %q", first)
	}
	for _, o := range first {
		if strings.HasPrefix(o, "delete") {
			t.Fatalf("a first load deleted: %q", first)
		}
	}
	if len(first) != len(want)+11 {
		t.Fatalf("%d operations: %q", len(first), first)
	}

	// The same filter again changes nothing.
	loadRendered(t, p, CaptureIface, "respect-rules")
	if o := opsOf(api); len(o) != 0 {
		t.Fatalf("a second load issued %q", o)
	}

	// respect-rules with the capture interface -> bypass without it: the LAN
	// permits go in before the interface permits go out.
	r := loadRendered(t, p, "", "bypass")
	o := opsOf(api)
	want = []string{
		"add v4 10 permit rport 0-52,54-852,854-65535 remote 10.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16",
		"add v4 fwd 10 permit dst 10.0.0.0/8,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16",
		"add v6 10 permit rport 0-52,54-852,854-65535 remote fc00::/7,fe80::/10",
		"add v6 fwd 10 permit dst fc00::/7,fe80::/10",
		"delete v4 13 permit iface luid:77 `noctis0`",
		"delete v4 fwd 13 permit oif luid:77 `noctis0`",
		"delete v6 13 permit iface luid:77 `noctis0`",
		"delete v6 fwd 13 permit oif luid:77 `noctis0`",
	}
	if strings.Join(o, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(o, "\n"), strings.Join(want, "\n"))
	}
	back, _ := p.Rules(Anchor)
	if err := p.Verify(r, back); err != nil {
		t.Fatal(err)
	}
}

// Load and Flush each change the engine in one transaction (review H7): the
// fake refuses any change outside one.
func TestWFPLoadAndFlushAreTransactions(t *testing.T) {
	p, api, _ := newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	loadRendered(t, p, "", "bypass")
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(api.txns, " "); got != "commit commit commit" {
		t.Fatalf("transactions: %s", got)
	}
}

// snapshot is what the engine holds, as Rules reads it, with the objects.
func snapshot(t *testing.T, p *wfpPF, api *fakeWFP) string {
	t.Helper()
	back, err := p.Rules(Anchor)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("provider %v sublayer %v\n%s", api.provider, api.sublayer, back)
}

func TestWFPLoadFailureKeepsTheOldSet(t *testing.T) {
	for name, fail := range map[string]func(*fakeWFP){
		"a late add": func(api *fakeWFP) {
			api.addErr = map[string]error{"v6 fwd 10 permit dst fc00::/7,fe80::/10": errors.New("engine says no")}
		},
		"a stale permit's delete": func(api *fakeWFP) {
			api.deleteErr = map[string]error{"v6 13 permit iface luid:77 `noctis0`": errors.New("engine says no")}
		},
		"the commit": func(api *fakeWFP) { api.commitErr = errors.New("engine says no") },
	} {
		t.Run(name, func(t *testing.T) {
			p, api, _ := newTestWFP()
			loadRendered(t, p, CaptureIface, "respect-rules")
			before := snapshot(t, p, api)
			r, err := p.Render("", 0, "bypass")
			if err != nil {
				t.Fatal(err)
			}
			fail(api)
			if err := p.Load(Anchor, r); err == nil || !strings.Contains(err.Error(), "engine says no") {
				t.Fatalf("load: %v", err)
			}
			if after := snapshot(t, p, api); after != before {
				t.Fatalf("a failed load changed the filter:\nbefore\n%s\nafter\n%s", before, after)
			}
			if api.txns[len(api.txns)-1] != "abort" {
				t.Fatalf("transactions: %q", api.txns)
			}
		})
	}
	// A first load that fails leaves nothing behind either: no provider, no
	// sublayer, no half of the blocks.
	p, api, _ := newTestWFP()
	r, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	api.addErr = map[string]error{"v6 0 block all": errors.New("engine says no")}
	if err := p.Load(Anchor, r); err == nil {
		t.Fatal("loaded")
	}
	if api.provider || api.sublayer || len(api.filters) != 0 {
		t.Fatalf("a failed first load left %d filters, provider %v, sublayer %v", len(api.filters), api.provider, api.sublayer)
	}
}

func TestWFPLoadNeverDeletesABlock(t *testing.T) {
	p, api, _ := newTestWFP()
	loadRendered(t, p, CaptureIface, "respect-rules")
	stale := wfpFilter{V6: true, Weight: 5, Action: wfpBlock, Persistent: true, Matches: []wfpMatch{{Field: wfpProto, Lo: 6, Hi: 6}}}
	stale.Key = deriveWFPKey(wfpSublayerID, formatWFPFilter(stale))
	api.filters[stale.Key] = stale
	opsOf(api)
	r := loadRendered(t, p, CaptureIface, "respect-rules")
	if o := opsOf(api); len(o) != 0 {
		t.Fatalf("load touched a block: %q", o)
	}
	if _, ok := api.filters[stale.Key]; !ok {
		t.Fatal("the stale block is gone")
	}
	// It is not what was rendered, so the guard sees it.
	back, _ := p.Rules(Anchor)
	if err := p.Verify(r, back); err == nil || !strings.Contains(err.Error(), "v6 5 block proto tcp") {
		t.Fatalf("a stale block verified: %v", err)
	}
	// Only Flush removes it.
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	if len(api.filters) != 0 {
		t.Fatal("flush left filters")
	}
}

func TestWFPLoadRefuses(t *testing.T) {
	p, api, _ := newTestWFP()
	r, err := p.Render(CaptureIface, 0, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	without := func(line string) string {
		if !strings.Contains(r, line+"\n") {
			t.Fatalf("no %q rendered", line)
		}
		return strings.Replace(r, line+"\n", "", 1)
	}
	const app = "app `\\device\\harddiskvolume3\\x.exe`"
	for name, tc := range map[string]struct{ anchor, rules string }{
		"another anchor":   {"com.apple/other", r},
		"empty":            {Anchor, ""},
		"no v6 block":      {Anchor, without("v6 0 block all")},
		"no v4 boot block": {Anchor, without("v4 0 block all boot")},
		"no v6 fwd block":  {Anchor, without("v6 fwd 0 block all")},
		"not canonical":    {Anchor, r + "v4  9 permit loopback\n"},
		"unknown word":     {Anchor, r + "v4 9 permit everything\n"},
		"transient":        {Anchor, r + "v4 9 permit loopback transient\n"},
		"duplicate":        {Anchor, r + "v4 14 permit loopback\n"},
		"unknown family":   {Anchor, r + "v5 9 permit loopback\n"},
		"unquoted app":     {Anchor, r + "v4 9 permit app C:\\x.exe user `O:SYG:SYD:(A;;CCRC;;;SY)`\n"},
		"app for any user": {Anchor, r + "v4 9 permit-hard " + app + "\n"},
		"user for any app": {Anchor, r + "v4 9 permit-hard user `O:SYG:SYD:(A;;CCRC;;;SY)`\n"},
		// The DHCP client's user alone is let out only on the DHCP ports
		// (review C3), and LocalSystem alone never.
		"dhcp user, all":      {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)`\n"},
		"dhcp user, any port": {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto udp lport 0-65535 rport 67\n"},
		"dhcp user, tcp":      {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto tcp lport 68 rport 67\n"},
		"dhcp user, v6 ports": {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto udp lport 546 rport 547\n"},
		"dhcp user, remote":   {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)` proto udp lport 68 rport 67 remote 0.0.0.0/1\n"},
		"dhcp ports, system":  {Anchor, r + "v4 9 permit user `O:SYG:SYD:(A;;CCRC;;;SY)` proto udp lport 68 rport 67\n"},
		"dhcp user, an app":   {Anchor, r + "v4 9 permit-hard " + app + " user `O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)`\n"},
		"no condition":        {Anchor, r + "v4 9 permit\n"},
		"permit with all":     {Anchor, r + "v4 9 permit all\n"},
		"fwd permit all":      {Anchor, r + "v4 fwd 9 permit all\n"},
		"gone interface":      {Anchor, r + "v4 9 permit iface luid:5 (gone)\n"},
		"unknown verdict":     {Anchor, r + "v4 9 unknown `x`\n"},
		"port out of range":   {Anchor, r + "v4 9 permit proto udp lport 70000\n"},
		"a boot-time permit":  {Anchor, r + "v4 9 permit loopback boot\n"},
		"a boot-time fwd":     {Anchor, r + "v4 fwd 1 block all boot\n"},
		"a narrow boot":       {Anchor, r + "v4 1 block proto tcp boot\n"},
		"fwd with an app":     {Anchor, r + "v4 fwd 9 permit-hard " + app + " user `O:SYG:SYD:(A;;CCRC;;;SY)`\n"},
		"fwd with iface":      {Anchor, r + "v4 fwd 9 permit iface luid:77 `noctis0`\n"},
		"connect with oif":    {Anchor, r + "v4 9 permit oif luid:77 `noctis0`\n"},
		"connect with dst":    {Anchor, r + "v4 9 permit dst 10.0.0.0/8\n"},
		"v6 dst on v4":        {Anchor, r + "v4 fwd 9 permit dst fc00::/7\n"},
	} {
		if err := p.Load(tc.anchor, tc.rules); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if len(api.ops) != 0 || len(api.txns) != 0 {
		t.Fatalf("a refused load changed the engine: %q %q", api.ops, api.txns)
	}
}

func TestWFPInterfaceRecreated(t *testing.T) {
	p, api, n := newTestWFP()
	r := loadRendered(t, p, CaptureIface, "respect-rules")
	opsOf(api)
	// The adapter goes: what is left names a LUID nothing has.
	delete(n.ifaces, CaptureIface)
	back, _ := p.Rules(Anchor)
	for _, l := range []string{"v4 13 permit iface luid:77 (gone)\n", "v4 fwd 13 permit oif luid:77 (gone)\n"} {
		if !strings.Contains(back, l) {
			t.Fatalf("no %q read back:\n%s", l, back)
		}
	}
	if err := p.Verify(r, back); err == nil {
		t.Fatal("a permit for a vanished interface verified")
	}
	// It comes back under the same name with another LUID: the old permit is
	// replaced, the new one added first.
	n.ifaces[CaptureIface] = 78
	r = loadRendered(t, p, CaptureIface, "respect-rules")
	o := opsOf(api)
	want := []string{
		"add v4 13 permit iface luid:78 `noctis0`",
		"add v4 fwd 13 permit oif luid:78 `noctis0`",
		"add v6 13 permit iface luid:78 `noctis0`",
		"add v6 fwd 13 permit oif luid:78 `noctis0`",
		"delete v4 13 permit iface luid:77 `noctis0`",
		"delete v4 fwd 13 permit oif luid:77 `noctis0`",
		"delete v6 13 permit iface luid:77 `noctis0`",
		"delete v6 fwd 13 permit oif luid:77 `noctis0`",
	}
	if strings.Join(o, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(o, "\n"), strings.Join(want, "\n"))
	}
	back, _ = p.Rules(Anchor)
	if err := p.Verify(r, back); err != nil {
		t.Fatal(err)
	}
}

func TestWFPUnknownFilterInOurSublayer(t *testing.T) {
	p, api, _ := newTestWFP()
	r := loadRendered(t, p, CaptureIface, "respect-rules")
	callout := wfpFilter{Key: wfpGUID{Data1: 1}, Weight: 3, Action: wfpActionOther, Persistent: true, Odd: "action 0x5003"}
	api.filters[callout.Key] = callout
	permit := wfpFilter{Key: wfpGUID{Data1: 2}, Weight: 4, Action: wfpPermit, Persistent: true, Odd: "IP_REMOTE_ADDRESS != 1.2.3.4"}
	api.filters[permit.Key] = permit
	back, _ := p.Rules(Anchor)
	for _, l := range []string{"v4 3 unknown `action 0x5003`\n", "v4 4 unknown `IP_REMOTE_ADDRESS != 1.2.3.4`\n"} {
		if !strings.Contains(back, l) {
			t.Fatalf("no %q in read back:\n%s", l, back)
		}
	}
	if err := p.Verify(r, back); err == nil {
		t.Fatal("an unknown filter verified")
	}
	// A permit is removed whatever it matches: removing one only closes more.
	// What might block stays for Flush, and keeps the guard reporting.
	opsOf(api)
	loadRendered(t, p, CaptureIface, "respect-rules")
	if o := opsOf(api); len(o) != 1 || o[0] != "delete v4 4 unknown `IP_REMOTE_ADDRESS != 1.2.3.4`" {
		t.Fatalf("load: %q", o)
	}
	if _, ok := api.filters[callout.Key]; !ok {
		t.Fatal("load removed a filter that may block")
	}
	// A transient copy of one of ours reads back marked, so it fails too; so
	// does a boot-time one where a persistent one belongs.
	delete(api.filters, callout.Key)
	for k, f := range api.filters {
		switch formatWFPFilter(f) {
		case "v4 14 permit loopback":
			f.Persistent = false
			api.filters[k] = f
		case "v6 0 block all":
			f.Persistent, f.Boot = false, true
			api.filters[k] = f
		}
	}
	back, _ = p.Rules(Anchor)
	if err := p.Verify(r, back); err == nil || !strings.Contains(err.Error(), "v4 14 permit loopback transient") {
		t.Fatalf("a transient filter: %v", err)
	}
	if strings.Count(back, "v6 0 block all boot\n") != 2 {
		t.Fatalf("a boot-time filter in place of a persistent one:\n%s", back)
	}
}

func TestWFPFlush(t *testing.T) {
	p, api, _ := newTestWFP()
	if err := p.Flush(Anchor); err != nil {
		t.Fatalf("flush of nothing: %v", err)
	}
	if len(api.ops) != 0 {
		t.Fatalf("flush of nothing changed: %q", api.ops)
	}
	loadRendered(t, p, CaptureIface, "bypass")
	opsOf(api)
	if err := p.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	o := opsOf(api)
	if len(api.filters) != 0 || api.sublayer || api.provider {
		t.Fatalf("flush left something: %d filters, sublayer %v, provider %v", len(api.filters), api.sublayer, api.provider)
	}
	// The permits go first, the blocks (the boot-time ones too) last, then
	// the sublayer, then the provider.
	n := len(o)
	if n < 8 || o[n-1] != "delete provider" || o[n-2] != "delete sublayer" {
		t.Fatalf("flush order: %q", o)
	}
	var blocks []string
	for _, l := range o[n-8 : n-2] {
		blocks = append(blocks, strings.TrimPrefix(l, "delete "))
	}
	sort.Strings(blocks)
	if got := strings.Join(blocks, "|"); got != "v4 0 block all|v4 0 block all boot|v4 fwd 0 block all|v6 0 block all|v6 0 block all boot|v6 fwd 0 block all" {
		t.Fatalf("flush order (blocks last): %q", o)
	}
	if err := p.Flush("com.apple/other"); err == nil {
		t.Fatal("flushed another anchor")
	}
	back, err := p.Rules(Anchor)
	if err != nil || back != "" {
		t.Fatalf("rules after flush: %q %v", back, err)
	}
}

// A failure half way through a teardown keeps the whole guard (review H7):
// the v4 block deleted before the v6 one failed comes back with everything
// else.
func TestWFPFlushFailureKeepsTheGuard(t *testing.T) {
	for name, fail := range map[string]func(*fakeWFP){
		"the v6 block": func(api *fakeWFP) {
			api.deleteErr = map[string]error{"v6 0 block all": errors.New("engine says no")}
		},
		"the commit": func(api *fakeWFP) { api.commitErr = errors.New("engine says no") },
	} {
		t.Run(name, func(t *testing.T) {
			p, api, _ := newTestWFP()
			loadRendered(t, p, CaptureIface, "respect-rules")
			before := snapshot(t, p, api)
			fail(api)
			if err := p.Flush(Anchor); err == nil || !strings.Contains(err.Error(), "engine says no") {
				t.Fatalf("flush: %v", err)
			}
			if after := snapshot(t, p, api); after != before {
				t.Fatalf("a failed flush changed the filter:\nbefore\n%s\nafter\n%s", before, after)
			}
		})
	}
}

func TestWFPHookedEnableEnabled(t *testing.T) {
	p, api, _ := newTestWFP()
	if err := p.Hooked(); err == nil {
		t.Fatal("hooked with no provider")
	}
	loadRendered(t, p, "", "respect-rules")
	if err := p.Hooked(); err != nil {
		t.Fatal(err)
	}
	api.sublayer = false
	if err := p.Hooked(); err == nil {
		t.Fatal("hooked with no sublayer")
	}
	tok, err := p.Enable()
	if err != nil || tok != "wfp" {
		t.Fatalf("enable: %q %v", tok, err)
	}
	api.openErr = errors.New("access denied")
	if _, err := p.Enable(); err == nil {
		t.Fatal("enable with no engine")
	}
	if err := p.Release("wfp"); err != nil {
		t.Fatal(err)
	}
	if on, err := p.Enabled(); !on || err != nil {
		t.Fatalf("enabled: %v %v", on, err)
	}
	api.running = false
	if on, _ := p.Enabled(); on {
		t.Fatal("enabled with BFE stopped")
	}
	if _, err := p.Rules("com.apple/other"); err == nil {
		t.Fatal("read another anchor")
	}
}

func TestWFPKeys(t *testing.T) {
	a := deriveWFPKey(wfpSublayerID, "v4 0 block all")
	if a != deriveWFPKey(wfpSublayerID, "v4 0 block all") {
		t.Fatal("not deterministic")
	}
	if a == deriveWFPKey(wfpSublayerID, "v6 0 block all") || a == deriveWFPKey(wfpTestSublayerID, "v4 0 block all") {
		t.Fatal("keys collide")
	}
	// A name-based (version 5, RFC 4122 variant) GUID.
	if a.Data3>>12 != 5 || a.Data4[0]&0xc0 != 0x80 {
		t.Fatalf("not a v5 GUID: %s", a)
	}
	if wfpProviderID == wfpTestProviderID || wfpSublayerID == wfpTestSublayerID {
		t.Fatal("test objects share the production GUIDs")
	}
}

func ap(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

func TestForeignTCP(t *testing.T) {
	rows := []tcpRow{
		{State: tcpListen, Local: ap("0.0.0.0:3389")},
		{State: tcpListen, Local: ap("192.168.1.5:22")},
		{State: tcpListen, Local: ap("127.0.0.1:8080")},
		// Inbound: RDP on the wildcard listener, SSH on the address one.
		{State: tcpEstablished, Local: ap("192.168.1.5:3389"), Remote: ap("192.168.1.9:50000")},
		{State: tcpEstablished, Local: ap("192.168.1.5:22"), Remote: ap("192.168.1.9:50001")},
		// Outbound, direct: reset.
		{State: tcpEstablished, Local: ap("192.168.1.5:50010"), Remote: ap("1.1.1.1:443")},
		// A port listened on at another address is not this connection's.
		{State: tcpEstablished, Local: ap("10.0.0.5:22"), Remote: ap("8.8.8.8:443")},
		// Loopback and the capture's own subnet are kept.
		{State: tcpEstablished, Local: ap("127.0.0.1:50020"), Remote: ap("127.0.0.1:8080")},
		{State: tcpEstablished, Local: ap("172.19.0.1:50030"), Remote: ap("1.1.1.1:443")},
		{State: tcpEstablished, Local: ap("172.19.0.2:50031"), Remote: ap("1.1.1.1:443")},
		// Not established: nothing to reset.
		{State: tcpSynSent, Local: ap("192.168.1.5:50040"), Remote: ap("1.1.1.1:443")},
	}
	got := foreignTCP(rows)
	var s []string
	for _, r := range got {
		s = append(s, r.Local.String())
	}
	if strings.Join(s, " ") != "192.168.1.5:50010 10.0.0.5:22" {
		t.Fatalf("reset %v", s)
	}
}

func TestWFPKillStates(t *testing.T) {
	p, _, n := newTestWFP()
	n.tcp = []tcpRow{
		{State: tcpEstablished, Local: ap("192.168.1.5:50010"), Remote: ap("1.1.1.1:443")},
		{State: tcpEstablished, Local: ap("192.168.1.5:50011"), Remote: ap("1.1.1.1:443")},
		{State: tcpEstablished, Local: ap("192.168.1.5:50012"), Remote: ap("1.1.1.1:443")},
	}
	n.resetErr = map[netip.AddrPort]error{ap("192.168.1.5:50011"): errors.New("access denied")}
	err := p.KillStates("foreign")
	if err == nil || !strings.Contains(err.Error(), "192.168.1.5:50011") || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("kill: %v", err)
	}
	// One failure does not stop the others.
	if len(n.reset) != 2 {
		t.Fatalf("reset %v", n.reset)
	}
	if err := p.KillStates("none"); err == nil {
		t.Fatal("an unknown policy was accepted")
	}
}
