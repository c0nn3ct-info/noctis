package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const wgConf = `[Interface]
PrivateKey = yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=
Address = 10.0.0.2/32, fd00::2/128
DNS = 1.1.1.1
MTU = 1420

[Peer]
PublicKey = xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=
PresharedKey = /UwcSPg38hW/D9Y3tcS1FOV0K1wuURMbS0sesJEP5ak=
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = vpn.example.com:51820
PersistentKeepalive = 25
`

// amneziaValues renders the optional fields as JSON-decoded values, so a test
// reads like the extension's toEqual table and 0 stays distinguishable from
// unset.
func amneziaValues(t *testing.T, a *AmneziaWG) map[string]any {
	t.Helper()
	if a == nil {
		return nil
	}
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestIsWireGuardConf(t *testing.T) {
	if !isWireGuardConf(wgConf) {
		t.Error("a wg-quick config was not recognised")
	}
	if !isWireGuardConf("[interface]\nprivatekey = x\n[peer]\npublickey = y") {
		t.Error("lower-case sections were not recognised")
	}
	for _, raw := range []string{
		"[Interface]\nPrivateKey = x",
		"vless://x@h:1",
		"",
	} {
		if isWireGuardConf(raw) {
			t.Errorf("%q was recognised as a wg-quick config", raw)
		}
	}
}

func TestParseWireGuardConf(t *testing.T) {
	p := parseWireGuardConf(wgConf)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	s := p.Servers[0]
	if s.Protocol != WireGuard || s.Name != "vpn.example.com:51820" || s.Host != "vpn.example.com" || s.Port != 51820 {
		t.Errorf("server = %+v", s)
	}
	if s.PrivateKey != "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=" ||
		s.PeerPublicKey != "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=" ||
		s.PreSharedKey != "/UwcSPg38hW/D9Y3tcS1FOV0K1wuURMbS0sesJEP5ak=" {
		t.Errorf("keys = %+v", s)
	}
	if !equalStrings(s.LocalAddress, []string{"10.0.0.2/32", "fd00::2/128"}) || s.MTU != 1420 {
		t.Errorf("address/mtu = %v %d", s.LocalAddress, s.MTU)
	}
	if len(s.Unsupported) != 0 || s.Amnezia != nil {
		t.Errorf("plain config flagged: unsupported=%v amnezia=%v", s.Unsupported, s.Amnezia)
	}
}

// The raw value is a share link: parsing it back gives the same server, and
// the extension dedupes against the same server pasted as a link.
func TestParseWireGuardConfRawRoundTrip(t *testing.T) {
	p := parseWireGuardConf(wgConf)
	if p == nil {
		t.Fatal("conf dropped")
	}
	s := p.Servers[0]
	back := mustParse(t, s.Raw)
	if back.Protocol != WireGuard || back.Host != s.Host || back.Port != s.Port ||
		back.Name != s.Name || back.PrivateKey != s.PrivateKey || back.PeerPublicKey != s.PeerPublicKey ||
		back.PreSharedKey != s.PreSharedKey || !equalStrings(back.LocalAddress, s.LocalAddress) ||
		back.MTU != s.MTU || !reflect.DeepEqual(amneziaValues(t, back.Amnezia), amneziaValues(t, s.Amnezia)) {
		t.Errorf("round trip differs:\n got %v\nwant %v\nraw = %s", back, s, s.Raw)
	}
}

func TestParseWireGuardConfIPv6Endpoint(t *testing.T) {
	p := parseWireGuardConf(strings.Replace(wgConf, "vpn.example.com:51820", "[2001:db8::1]:51820", 1))
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	if s := p.Servers[0]; s.Host != "2001:db8::1" || s.Port != 51820 {
		t.Errorf("server = %+v", s)
	}
}

func TestParseWireGuardConfNameComment(t *testing.T) {
	p := parseWireGuardConf("# Name = Home NL\n" + wgConf)
	if p == nil || p.Servers[0].Name != "Home NL" {
		t.Fatalf("got %+v", p)
	}
}

func TestParseWireGuardConfIgnoresCommentsAndBlankLines(t *testing.T) {
	p := parseWireGuardConf(strings.Replace(wgConf, "MTU = 1420", "# a note\nMTU = 1420 # tuned", 1))
	if p == nil || p.Servers[0].MTU != 1420 {
		t.Fatalf("got %+v", p)
	}
}

func TestParseWireGuardConfFirstPeerAndNameOnly(t *testing.T) {
	conf := strings.Join([]string{
		"Orphan = before any section",
		"# Name = First",
		"# Name = Second",
		wgConf,
		"not a key value line",
		"[Peer]",
		"PublicKey = second-peer",
		"Endpoint = other.example.com:1",
	}, "\n")
	p := parseWireGuardConf(conf)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	s := p.Servers[0]
	if s.Name != "First" || s.PeerPublicKey != "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=" || s.Host != "vpn.example.com" {
		t.Errorf("server = %+v", s)
	}
}

func TestParseWireGuardConfAmneziaWG(t *testing.T) {
	awg := strings.Replace(wgConf, "MTU = 1420",
		"MTU = 1420\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 0\nH1 = 1\nH2 = 100-200\nI1 = <b 0xdeadbeef>", 1)
	p := parseWireGuardConf(awg)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	s := p.Servers[0]
	if len(s.Unsupported) != 0 {
		t.Errorf("unsupported = %v", s.Unsupported)
	}
	want := map[string]any{
		"jc": float64(4), "jmin": float64(40), "jmax": float64(70), "s1": float64(0),
		"h1": "1", "h2": "100-200", "i1": "<b 0xdeadbeef>",
	}
	if got := amneziaValues(t, s.Amnezia); !reflect.DeepEqual(got, want) {
		t.Errorf("amnezia = %v, want %v", got, want)
	}
	// The stored share link carries the fields so edits round-trip.
	back := mustParse(t, s.Raw)
	if !reflect.DeepEqual(amneziaValues(t, back.Amnezia), want) {
		t.Errorf("raw link lost amnezia: %s -> %v", s.Raw, back.Amnezia)
	}
}

func TestParseWireGuardConfAmneziaCaseInsensitive(t *testing.T) {
	awg := strings.Replace(wgConf, "MTU = 1420",
		"MTU = 1420\njc = 4\njMiN = 40\ns4 = 8\nh3 = 300-400\nj1 = 5\nitime = 30", 1)
	p := parseWireGuardConf(awg)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	want := map[string]any{"jc": float64(4), "jmin": float64(40), "s4": float64(8), "h3": "300-400", "j1": "5", "itime": float64(30)}
	if got := amneziaValues(t, p.Servers[0].Amnezia); !reflect.DeepEqual(got, want) {
		t.Errorf("amnezia = %v, want %v", got, want)
	}
}

func TestParseWireGuardConfAmneziaJunk(t *testing.T) {
	awg := strings.Replace(wgConf, "MTU = 1420", "MTU = 1420\nJc = fast\nS2 = 008?", 1)
	p := parseWireGuardConf(awg)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	if p.Servers[0].Amnezia != nil {
		t.Errorf("junk amnezia kept: %+v", p.Servers[0].Amnezia)
	}
}

func TestParseWireGuardConfRequiredFields(t *testing.T) {
	for name, mutate := range map[string]func(string) string{
		"private key": func(s string) string { return dropLine(s, "PrivateKey") },
		"public key":  func(s string) string { return dropLine(s, "PublicKey") },
		"address":     func(s string) string { return dropLine(s, "Address") },
		"endpoint":    func(s string) string { return dropLine(s, "Endpoint") },
		"no port":     func(s string) string { return strings.Replace(s, "vpn.example.com:51820", "vpn.example.com", 1) },
		"port range":  func(s string) string { return strings.Replace(s, "vpn.example.com:51820", "h:99999", 1) },
	} {
		if p := parseWireGuardConf(mutate(wgConf)); p != nil {
			t.Errorf("%s: accepted: %+v", name, p)
		}
	}
}

func dropLine(text, key string) string {
	lines := strings.Split(text, "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), key) {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestParseWireGuardConfRejectsOtherFormats(t *testing.T) {
	for _, raw := range []string{"vless://x@h:1#a", `{"servers":[]}`, ""} {
		if p := parseWireGuardConf(raw); p != nil {
			t.Errorf("%q matched: %+v", raw, p)
		}
	}
}

func TestParsePayloadWireGuardConf(t *testing.T) {
	p := ParsePayload(wgConf)
	if p.Format != "wireguard-conf" {
		t.Fatalf("format = %q, want wireguard-conf", p.Format)
	}
	if len(p.Servers) != 1 || p.Servers[0].Protocol != WireGuard || p.Servers[0].Name != "vpn.example.com:51820" {
		t.Fatalf("servers = %+v", p.Servers)
	}
	if !strings.Contains(SupportedFormats, "WireGuard .conf") {
		t.Errorf("SupportedFormats = %q", SupportedFormats)
	}
}
