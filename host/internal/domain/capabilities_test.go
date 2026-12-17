package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestSupportedByProtocol(t *testing.T) {
	cases := []struct {
		protocol Protocol
		want     []Core
	}{
		{VLESS, []Core{CoreSingBox, CoreXray, CoreMihomo}},
		// xray has no outbound for the QUIC protocols.
		{Hysteria2, []Core{CoreSingBox, CoreMihomo}},
		{TUIC, []Core{CoreSingBox, CoreMihomo}},
		// mihomo has shadowtls only as a shadowsocks plugin, not an outbound.
		{ShadowTLS, []Core{CoreSingBox}},
		{Shadowsocks, []Core{CoreSingBox, CoreXray, CoreMihomo}},
		// sing-box removed SSR in 1.6 and xray never had it.
		{SSR, []Core{CoreMihomo}},
		// Snell has no outbound in sing-box or xray.
		{Snell, []Core{CoreMihomo}},
		// Mieru has no outbound in sing-box or xray either.
		{Mieru, []Core{CoreMihomo}},
		// NaïveProxy is sing-box's cronet outbound; no other core has one.
		{Naive, []Core{CoreSingBox}},
	}
	for _, tc := range cases {
		got := SupportedBy(&Server{Protocol: tc.protocol})
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.protocol, got, tc.want)
		}
	}
}

func TestTransportSupport(t *testing.T) {
	// xhttp is xray's transport; nobody else emits it.
	xhttp := &Server{Protocol: VLESS, Transport: &Transport{Kind: TransportXHTTP}}
	if got := SupportedBy(xhttp); !reflect.DeepEqual(got, []Core{CoreXray}) {
		t.Errorf("xhttp: got %v", got)
	}
	if len(UnsupportedReasons(xhttp)) != 0 {
		t.Error("xhttp is supported by xray and must not be flagged")
	}
	for _, tr := range []*Transport{
		{Kind: TransportWS}, {Kind: TransportGRPC}, {Kind: TransportHTTPUpgrade},
		{Kind: TransportHTTP}, {Kind: TransportTCP}, nil,
	} {
		if len(SupportedBy(&Server{Protocol: VLESS, Transport: tr})) != 3 {
			t.Errorf("transport %+v should run on every core", tr)
		}
	}
}

// v2ray QUIC: xray dropped it in 24.9.7 and mihomo never had it, so sing-box
// alone carries it, and only inside TLS.
func TestQUICTransportSupport(t *testing.T) {
	tls := &Security{Kind: SecurityTLS}
	quic := func(p Protocol, sec *Security) *Server {
		return &Server{Protocol: p, Transport: &Transport{Kind: TransportQUIC}, Security: sec}
	}
	for _, p := range []Protocol{VLESS, VMess, Trojan} {
		if got := SupportedBy(quic(p, tls)); !reflect.DeepEqual(got, []Core{CoreSingBox}) {
			t.Errorf("%s over quic+tls: %v", p, got)
		}
		if got := UnsupportedReasons(quic(p, tls)); len(got) != 0 {
			t.Errorf("%s over quic+tls reasons: %v", p, got)
		}
	}
	want := []string{"QUIC transport needs TLS"}
	for name, sec := range map[string]*Security{
		"none":    {Kind: SecurityNone},
		"reality": {Kind: SecurityReality, ServerName: "s", PublicKey: "k"},
		"missing": nil,
	} {
		s := quic(VLESS, sec)
		if got := SupportedBy(s); len(got) != 0 {
			t.Errorf("quic + %s runs on %v", name, got)
		}
		if got := UnsupportedReasons(s); !reflect.DeepEqual(got, want) {
			t.Errorf("quic + %s reasons: %v", name, got)
		}
	}
	// A named core is told the same.
	if got := UnsupportedReasons(quic(VLESS, nil), CoreSingBox); !reflect.DeepEqual(got, want) {
		t.Errorf("named sing-box: %v", got)
	}
	// A link that parsed to a QUIC option no core runs reads as that, not as a TLS problem.
	opt := &Server{Protocol: VLESS, Security: tls, Transport: &Transport{Kind: TransportUnsupported, Type: "quic+key"}}
	if got := UnsupportedReasons(opt); !reflect.DeepEqual(got, []string{`transport "quic+key" not supported by any core`}) {
		t.Errorf("quic+key: %v", got)
	}
}

// mKCP: sing-box has no kcp transport and mihomo takes any `network` silently
// without dialling it, so xray alone carries it.
func TestKCPTransportSupport(t *testing.T) {
	for _, p := range []Protocol{VLESS, VMess, Trojan} {
		s := &Server{Protocol: p, Transport: &Transport{Kind: TransportKCP, Seed: "s1", HeaderType: "srtp"}}
		if got := SupportedBy(s); !reflect.DeepEqual(got, []Core{CoreXray}) {
			t.Errorf("%s over kcp: %v", p, got)
		}
		if got := UnsupportedReasons(s); len(got) != 0 {
			t.Errorf("%s over kcp reasons: %v", p, got)
		}
	}
	s, err := ParseURI("vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=kcp&seed=s1&headerType=wechat-video")
	if err != nil {
		t.Fatal(err)
	}
	if got := SupportedBy(s); !reflect.DeepEqual(got, []Core{CoreXray}) {
		t.Errorf("kcp link: %v", got)
	}
	// A header no mask carries is a transport nobody runs.
	bad, err := ParseURI("vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=kcp&headerType=http")
	if err != nil {
		t.Fatal(err)
	}
	if got := UnsupportedReasons(bad); !reflect.DeepEqual(got, []string{`transport "kcp+http" not supported by any core`}) {
		t.Errorf("kcp+http: %v", got)
	}
}

func TestUnsupportedReasonsNameTheFeature(t *testing.T) {
	cases := []struct {
		name   string
		server *Server
		want   string
	}{
		{
			"unknown transport",
			&Server{Protocol: VLESS, Transport: &Transport{Kind: TransportUnsupported, Type: "meek"}},
			`transport "meek" not supported`,
		},
		{
			"tcp http obfuscation",
			&Server{Protocol: VLESS, Transport: &Transport{Kind: TransportTCP, HeaderType: "http"}},
			"tcp + headerType=http not supported",
		},
		{
			"unknown security",
			&Server{Protocol: VLESS, Security: &Security{Kind: SecurityUnsupported, Type: "xtls"}},
			`security "xtls" not supported`,
		},
		{
			"retired vless flow",
			&Server{Protocol: VLESS, Flow: "xtls-rprx-direct"},
			`vless flow "xtls-rprx-direct" not supported`,
		},
		{
			"deprecated vmess cipher",
			&Server{Protocol: VMess, Cipher: "aes-128-cfb"},
			`vmess cipher "aes-128-cfb" not supported`,
		},
		{
			"a protocol no core has",
			&Server{Protocol: Protocol("quicproxy")},
			"no available core supports this server",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := UnsupportedReasons(tc.server)
			if len(got) == 0 {
				t.Fatal("want a reason")
			}
			if !strings.Contains(strings.Join(got, "; "), tc.want) {
				t.Errorf("got %v, want it to mention %q", got, tc.want)
			}
		})
	}
}

// A vision flow and a supported cipher are not reasons for anything.
func TestUnsupportedReasonsEmptyWhenRunnable(t *testing.T) {
	for _, s := range []*Server{
		{Protocol: VLESS, Flow: "xtls-rprx-vision"},
		{Protocol: VMess, Cipher: "chacha20-poly1305"},
		{Protocol: Trojan},
	} {
		if got := UnsupportedReasons(s); len(got) != 0 {
			t.Errorf("%+v flagged: %v", s, got)
		}
	}
}

// A server that several things are wrong with lists all of them, so one fix
// does not just reveal the next.
func TestUnsupportedReasonsAccumulate(t *testing.T) {
	s := &Server{
		Protocol:  VLESS,
		Flow:      "xtls-rprx-direct",
		Transport: &Transport{Kind: TransportUnsupported, Type: "meek"},
		Security:  &Security{Kind: SecurityUnsupported, Type: "xtls"},
	}
	if got := UnsupportedReasons(s); len(got) != 3 {
		t.Errorf("got %d reasons, want 3: %v", len(got), got)
	}
}

func TestSelectCore(t *testing.T) {
	all := []Core{CoreSingBox, CoreXray, CoreMihomo}
	vless := &Server{Protocol: VLESS}
	tuic := &Server{Protocol: TUIC}

	cases := []struct {
		name      string
		server    *Server
		preferred Core
		installed []Core
		want      Core
		ok        bool
	}{
		{"default is sing-box", vless, "", all, CoreSingBox, true},
		{"honours a preference", vless, CoreXray, all, CoreXray, true},
		{"auto takes the priority order", vless, "auto", all, CoreSingBox, true},
		// A preference the server cannot use falls back rather than failing:
		// the user picked a default, not a per-server requirement.
		{"falls back when the preferred core cannot drive it", tuic, CoreXray, all, CoreSingBox, true},
		{"falls back when the preferred core is absent", vless, CoreXray, []Core{CoreMihomo}, CoreMihomo, true},
		{"nothing installed", vless, "", nil, "", false},
		{"nothing installed that can drive it", tuic, "", []Core{CoreXray}, "", false},
		{"ssr only runs on mihomo", &Server{Protocol: SSR}, "", []Core{CoreMihomo}, CoreMihomo, true},
		{"ssr cannot run on sing-box", &Server{Protocol: SSR}, CoreSingBox, []Core{CoreSingBox}, "", false},
		{"snell only runs on mihomo", &Server{Protocol: Snell}, "", []Core{CoreMihomo}, CoreMihomo, true},
		{"mieru only runs on mihomo", &Server{Protocol: Mieru}, "", []Core{CoreMihomo}, CoreMihomo, true},
		{"mieru cannot run on sing-box", &Server{Protocol: Mieru}, CoreSingBox, []Core{CoreSingBox}, "", false},
		{"snell cannot run on sing-box", &Server{Protocol: Snell}, CoreSingBox, []Core{CoreSingBox}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectCore(tc.server, tc.preferred, tc.installed)
			if got != tc.want || ok != tc.ok {
				t.Errorf("got (%q,%v), want (%q,%v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAmneziaWGCapabilities(t *testing.T) {
	wg := func(extra *AmneziaWG) *Server {
		return &Server{Protocol: WireGuard, PrivateKey: "PRIV", PeerPublicKey: "PEER", LocalAddress: []string{"10.0.0.2/32"}, Amnezia: extra}
	}
	jc, h2 := 4, "100-200"
	// Plain WireGuard keeps every core its protocol list allows.
	if got := SupportedBy(wg(nil)); !reflect.DeepEqual(got, []Core{CoreSingBox, CoreXray, CoreMihomo}) {
		t.Errorf("plain wireguard: got %v", got)
	}
	s := wg(&AmneziaWG{JC: &jc, H2: &h2})
	if got := SupportedBy(s); !reflect.DeepEqual(got, []Core{CoreMihomo}) {
		t.Errorf("amnezia: got %v", got)
	}
	if got := UnsupportedReasons(s); len(got) != 0 {
		t.Errorf("amnezia is runnable on mihomo and must not be flagged: %v", got)
	}
	// When a core was named and it cannot run AmneziaWG, the reason names it.
	for _, tc := range []struct {
		core Core
		want []string
	}{
		{CoreSingBox, []string{"AmneziaWG obfuscation needs mihomo"}},
		{CoreXray, []string{"AmneziaWG obfuscation needs mihomo"}},
		{CoreMihomo, nil},
	} {
		if got := UnsupportedReasons(s, tc.core); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.core, got, tc.want)
		}
	}
	// Without a named core the other blocker explains the failure.
	blocked := &Server{Protocol: WireGuard, Amnezia: &AmneziaWG{JC: &jc}, Transport: &Transport{Kind: TransportUnsupported, Type: "kcp"}}
	if got := UnsupportedReasons(blocked); !reflect.DeepEqual(got, []string{`transport "kcp" not supported by any core`}) {
		t.Errorf("amnezia + kcp: %v", got)
	}
	// A preference for sing-box falls back to mihomo; without mihomo, none.
	if got, ok := SelectCore(s, CoreSingBox, []Core{CoreSingBox, CoreMihomo}); !ok || got != CoreMihomo {
		t.Errorf("select with mihomo: got (%q,%v)", got, ok)
	}
	if _, ok := SelectCore(s, "auto", []Core{CoreSingBox, CoreXray}); ok {
		t.Error("select without mihomo succeeded")
	}
}

func TestNeedsLegacySingBox(t *testing.T) {
	cases := map[string]bool{
		"sing-box version 1.10.7": true,
		"1.11.99":                 true,
		"0.9.0":                   true,
		"1.12.0":                  false,
		"1.13.21":                 false,
		"2.0.0":                   false,
		// A helper that reports no version reads as modern: that is the
		// new-helper default, and the schema retry corrects an old build.
		"":        false,
		"unknown": false,
	}
	for version, want := range cases {
		if got := NeedsLegacySingBox(version); got != want {
			t.Errorf("%q -> %v, want %v", version, got, want)
		}
	}
}
