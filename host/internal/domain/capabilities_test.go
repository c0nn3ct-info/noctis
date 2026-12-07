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

func TestUnsupportedReasonsNameTheFeature(t *testing.T) {
	cases := []struct {
		name   string
		server *Server
		want   string
	}{
		{
			"unknown transport",
			&Server{Protocol: VLESS, Transport: &Transport{Kind: TransportUnsupported, Type: "kcp"}},
			`transport "kcp" not supported`,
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
