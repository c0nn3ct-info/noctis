package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// JSON is valid YAML, so the fixtures can stay in the JSON parsers' style; one
// real YAML document is exercised separately.
func clashOne(t *testing.T, proxy map[string]any) *Server {
	t.Helper()
	p := parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{proxy}}))
	if p == nil {
		return nil
	}
	return p.Servers[0]
}

func TestClashDocumentShape(t *testing.T) {
	for _, raw := range []string{"", "   \n  ", "foo: [1,", "plain text", "42", "null",
		`{"rules": []}`, `{"proxies": {"a": 1}}`, `{"proxies": [{"type": "vless", "name": "x"}]}`} {
		if p := parseClashYAML(raw); p != nil {
			t.Errorf("%q matched: %+v", raw, p)
		}
	}
	p := parseClashYAML(mustJSON(t, map[string]any{"proxy-providers": []any{clashTrojan("T")}}))
	if p == nil || !equalStrings(names(p.Servers), []string{"T"}) {
		t.Errorf("proxy-providers: %v", p)
	}
	// Broken entries are reported by position; non-object ones silently.
	p = parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{42, map[string]any{"type": "vless", "server": "h", "port": 1},
		map[string]any{"server": "h", "port": 1}, map[string]any{"type": "juicity", "server": "h", "port": 1}, clashTrojan("ok")}}))
	if p == nil || len(p.Servers) != 1 || len(p.Skipped) != 3 {
		t.Fatalf("got %+v", p)
	}
	if !strings.Contains(p.Skipped[0], "proxy 2: vless without a uuid") || !strings.Contains(p.Skipped[1], "proxy 3: missing type") || !strings.Contains(p.Skipped[2], `proxy 4: type "juicity" is not supported`) {
		t.Errorf("skipped = %v", p.Skipped)
	}
}

func TestClashRealYAML(t *testing.T) {
	doc := strings.Join([]string{
		"proxies:",
		`  - name: "NL 1"`,
		"    type: vless",
		"    server: nl.example.com",
		"    port: 443",
		"    uuid: 11111111-2222-3333-4444-555555555555",
		"rules:",
		"  - DOMAIN-SUFFIX,intranet.local,DIRECT",
		"  - GEOSITE,Google,Proxy",
		"  - MATCH,,DIRECT",
	}, "\n")
	p := parseClashYAML(doc)
	if p == nil || p.Servers[0].Host != "nl.example.com" || p.Servers[0].Port != 443 || p.Servers[0].Name != "NL 1" {
		t.Fatalf("got %v", p)
	}
	if p.Routing == nil || !equalStrings(p.Routing.DirectDomains, []string{"intranet.local"}) || !equalStrings(p.Routing.ProxyGeosite, []string{"google"}) || p.Routing.Mode != RoutingRules {
		t.Errorf("routing = %+v", p.Routing)
	}
	// An alias bomb is refused by the decoder, not expanded.
	bomb := "a: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]\ng: &g [*f,*f,*f,*f,*f,*f,*f,*f,*f,*f]\nproxies: [*g]\n"
	if p := parseClashYAML(bomb); p != nil {
		t.Errorf("alias bomb parsed: %d servers", len(p.Servers))
	}
	if parseClashYAML(strings.Repeat("[", 70)) != nil {
		t.Error("deep flow document parsed")
	}
}

func TestClashHostPortAndType(t *testing.T) {
	if clashOne(t, map[string]any{"type": "vless", "name": "x", "port": 443, "uuid": "u"}) != nil ||
		clashOne(t, map[string]any{"type": "vless", "name": "x", "server": "h", "uuid": "u"}) != nil ||
		clashOne(t, map[string]any{"type": "vless", "name": "x", "server": "h", "port": "abc", "uuid": "u"}) != nil {
		t.Error("missing host/port accepted")
	}
	if s := clashOne(t, map[string]any{"type": "vless", "server": "h", "port": "443", "uuid": "u"}); s == nil || s.Port != 443 || s.Name != "" {
		t.Errorf("string port: %+v", s)
	}
}

func TestClashVLESSAndTLS(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "vless", "name": "NL", "server": "nl.example.com", "port": 443, "uuid": "u-1", "flow": "xtls-rprx-vision",
		"servername": "yahoo.com", "client-fingerprint": "chrome", "reality-opts": map[string]any{"public-key": "PUBKEY", "short-id": "5a"}, "network": "tcp"})
	if s.Protocol != VLESS || s.Flow != "xtls-rprx-vision" || s.Transport.Kind != TransportTCP {
		t.Fatalf("got %+v", s)
	}
	if sec := s.Security; sec.Kind != SecurityReality || sec.ServerName != "yahoo.com" || sec.PublicKey != "PUBKEY" || sec.ShortID != "5a" || sec.Fingerprint != "chrome" {
		t.Errorf("security = %+v", sec)
	}
	viaSNI := clashOne(t, map[string]any{"type": "vless", "server": "h", "port": 1, "uuid": "u", "sni": "s.example", "reality-opts": map[string]any{"public-key": "K"}})
	if viaSNI.Security.ServerName != "s.example" || viaSNI.Security.PublicKey != "K" {
		t.Errorf("via sni: %+v", viaSNI.Security)
	}
	empty := clashOne(t, map[string]any{"type": "vless", "server": "h", "port": 1, "uuid": "u", "tls": true, "reality-opts": map[string]any{}})
	if empty.Security.Kind != SecurityReality || empty.Security.ServerName != "" {
		t.Errorf("empty reality: %+v", empty.Security)
	}
	full := clashOne(t, map[string]any{"type": "vless", "server": "h", "port": 1, "uuid": "u", "servername": "sni.example", "alpn": []any{"h2"}, "skip-cert-verify": true, "client-fingerprint": "firefox"})
	if sec := full.Security; sec.Kind != SecurityTLS || sec.ServerName != "sni.example" || !equalStrings(sec.ALPN, []string{"h2"}) || !sec.AllowInsecure || sec.Fingerprint != "firefox" {
		t.Errorf("full tls: %+v", sec)
	}
	base := map[string]any{"type": "vless", "server": "h", "port": 1, "uuid": "u"}
	if clashOne(t, merge(base, map[string]any{"tls": true})).Security.Kind != SecurityTLS {
		t.Error("tls: true alone should mean TLS")
	}
	if clashOne(t, merge(base, map[string]any{"sni": "s"})).Security.ServerName != "s" {
		t.Error("sni alone should mean TLS")
	}
	if clashOne(t, merge(base, map[string]any{"client-fingerprint": "chrome"})).Security.Fingerprint != "chrome" {
		t.Error("fingerprint alone should mean TLS")
	}
	if clashOne(t, merge(base, map[string]any{"tls": true, "alpn": []any{}})).Security.ALPN != nil {
		t.Error("empty alpn kept")
	}
	if clashOne(t, base).Security != nil {
		t.Error("no TLS marker should leave security unset")
	}
	if clashOne(t, map[string]any{"type": "vless", "server": "h", "port": 1}) != nil {
		t.Error("vless without uuid accepted")
	}
}

func TestClashTransports(t *testing.T) {
	base := map[string]any{"type": "vless", "server": "h", "port": 1, "uuid": "u"}
	tr := func(extra map[string]any) *Transport { return clashOne(t, merge(base, extra)).Transport }
	if got := tr(map[string]any{"network": "ws", "ws-opts": map[string]any{"path": "/ws", "headers": map[string]any{"Host": "cdn.example"}}}); got.Kind != TransportWS || got.Path != "/ws" || got.FirstHost() != "cdn.example" {
		t.Errorf("ws: %+v", got)
	}
	if got := tr(map[string]any{"network": "ws"}); got.Path != "/" || got.Host != nil {
		t.Errorf("bare ws: %+v", got)
	}
	if got := tr(map[string]any{"network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "svc"}}); got.Kind != TransportGRPC || got.ServiceName != "svc" {
		t.Errorf("grpc: %+v", got)
	}
	if got := tr(map[string]any{"network": "grpc"}); got.ServiceName != "" {
		t.Errorf("bare grpc: %+v", got)
	}
	if got := tr(map[string]any{"network": "http", "http-opts": map[string]any{"path": "/p", "host": []any{"a.example"}}}); got.Kind != TransportHTTP || got.Path != "/p" || !equalStrings(got.Host, []string{"a.example"}) {
		t.Errorf("http: %+v", got)
	}
	if got := tr(map[string]any{"network": "http"}); got.Kind != TransportHTTP || got.Host != nil {
		t.Errorf("bare http: %+v", got)
	}
	if got := tr(map[string]any{"network": "h2", "h2-opts": map[string]any{"host": []any{"b.example"}}}); got.Kind != TransportHTTP || !equalStrings(got.Host, []string{"b.example"}) {
		t.Errorf("h2: %+v", got)
	}
	if got := tr(map[string]any{"network": "h2"}); got.Host != nil {
		t.Errorf("bare h2: %+v", got)
	}
	// mihomo has no v2ray QUIC transport, so a Clash `network: quic` stays flagged
	// rather than being read as the one sing-box dials.
	if got := tr(map[string]any{"network": "quic"}); got.Kind != TransportUnsupported || got.Type != "quic" {
		t.Errorf("quic: %+v", got)
	}
	// mihomo takes any `network` without dialling it, so a Clash `network: kcp`
	// stays flagged rather than being read as the mKCP xray dials.
	if got := tr(map[string]any{"network": "kcp"}); got.Kind != TransportUnsupported || got.Type != "kcp" {
		t.Errorf("kcp: %+v", got)
	}
}

func TestClashVMessTrojan(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "vmess", "server": "h", "port": 1, "uuid": "u", "alterId": 0, "network": "ws", "sni": "s.example"})
	if s.Protocol != VMess || s.AlterID != 0 || s.Security.ServerName != "s.example" || s.Transport.Kind != TransportWS {
		t.Errorf("got %+v", s)
	}
	if clashOne(t, map[string]any{"type": "vmess", "server": "h", "port": 1}) != nil {
		t.Error("vmess without uuid accepted")
	}
	tr := clashOne(t, map[string]any{"type": "trojan", "server": "h", "port": 1, "password": "pw", "network": "ws"})
	if tr.Protocol != Trojan || tr.Security.Kind != SecurityTLS || tr.Transport.Kind != TransportWS {
		t.Errorf("trojan: %+v", tr)
	}
	if clashOne(t, map[string]any{"type": "trojan", "server": "h", "port": 1, "password": "pw", "sni": "s.example"}).Security.ServerName != "s.example" {
		t.Error("trojan sni lost")
	}
	if clashOne(t, map[string]any{"type": "trojan", "server": "h", "port": 1}) != nil {
		t.Error("trojan without password accepted")
	}
}

func TestClashShadowsocks(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "ss", "server": "h", "port": 8388, "cipher": "aes-256-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example", "mux": true}})
	if s.Protocol != Shadowsocks || s.Method != "aes-256-gcm" || s.Plugin != "obfs" || s.PluginOpts != "host=cdn.example;mode=tls;mux=true" {
		t.Errorf("got %+v", s)
	}
	alias := clashOne(t, map[string]any{"type": "shadowsocks", "server": "h", "port": 1, "cipher": "rc4-md5", "password": "pw"})
	if alias.Protocol != Shadowsocks || alias.Plugin != "" || alias.PluginOpts != "" {
		t.Errorf("alias: %+v", alias)
	}
	if clashOne(t, map[string]any{"type": "ss", "server": "h", "port": 1, "cipher": "aes-256-gcm"}) != nil ||
		clashOne(t, map[string]any{"type": "ss", "server": "h", "port": 1, "password": "pw"}) != nil {
		t.Error("incomplete ss accepted")
	}
}

func TestClashSSR(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "ssr", "name": "Tokyo", "server": "h", "port": 8388,
		"cipher": "aes-256-cfb", "password": "pw", "obfs": "tls1.2_ticket_auth", "protocol": "auth_aes128_md5",
		"obfs-param": "cdn.example.com", "protocol-param": "123:abc"})
	if s == nil {
		t.Fatal("ssr entry dropped")
	}
	if s.Protocol != SSR || s.Name != "Tokyo" || s.Host != "h" || s.Port != 8388 ||
		s.Method != "aes-256-cfb" || s.Password != "pw" || s.Obfs != "tls1.2_ticket_auth" ||
		s.SSRProtocol != "auth_aes128_md5" || s.ObfsParam != "cdn.example.com" || s.SSRProtocolParam != "123:abc" {
		t.Errorf("got %+v", s)
	}
	minimal := clashOne(t, map[string]any{"type": "ssr", "server": "h", "port": 1, "cipher": "aes-256-cfb", "password": "pw"})
	if minimal == nil || minimal.Obfs != "plain" || minimal.SSRProtocol != "origin" ||
		minimal.ObfsParam != "" || minimal.SSRProtocolParam != "" {
		t.Errorf("defaults: %+v", minimal)
	}
	if clashOne(t, map[string]any{"type": "ssr", "server": "h", "port": 1, "cipher": "aes-256-cfb"}) != nil ||
		clashOne(t, map[string]any{"type": "ssr", "server": "h", "port": 1, "password": "pw"}) != nil {
		t.Error("incomplete ssr accepted")
	}
	p := parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{
		map[string]any{"name": "bad", "type": "ssr", "server": "h", "port": 1, "cipher": "aes-256-cfb"},
		map[string]any{"name": "ok", "type": "vless", "server": "h.example", "port": 443, "uuid": "u"},
	}}))
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "ok" || len(p.Skipped) != 1 ||
		!strings.Contains(p.Skipped[0], "ssr without a cipher or password") {
		t.Errorf("broken ssr entry: %+v", p)
	}
}

func TestClashMieru(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "mieru", "name": "Mieru", "server": "proxy.example.com", "port": 2999,
		"transport": "TCP", "username": "u", "password": "p", "multiplexing": "MULTIPLEXING_LOW",
		"handshake-mode": "HANDSHAKE_NO_WAIT", "traffic-pattern": "CCoQAQ=="})
	if s == nil {
		t.Fatal("mieru entry dropped")
	}
	if s.Protocol != Mieru || s.Name != "Mieru" || s.Host != "proxy.example.com" || s.Port != 2999 ||
		s.User != "u" || s.Password != "p" || s.MieruTransport != "TCP" || s.PortRange != "" ||
		s.Multiplexing != "MULTIPLEXING_LOW" || s.HandshakeMode != "HANDSHAKE_NO_WAIT" || s.TrafficPattern != "CCoQAQ==" {
		t.Errorf("got %+v", s)
	}
	// Only the range: its first port stands in for `port`.
	ranged := clashOne(t, map[string]any{"type": "mieru", "server": "h", "port-range": "2090-2099",
		"transport": "udp", "username": "u", "password": "p"})
	if ranged == nil || ranged.Port != 2090 || ranged.PortRange != "2090-2099" || ranged.MieruTransport != "UDP" {
		t.Errorf("port-range only: %+v", ranged)
	}
	both := clashOne(t, map[string]any{"type": "mieru", "server": "h", "port": 2095, "port-range": " 2090-2099 ",
		"transport": "UDP", "username": "u", "password": "p"})
	if both == nil || both.Port != 2095 || both.PortRange != "2090-2099" {
		t.Errorf("port and port-range: %+v", both)
	}
	junk := clashOne(t, map[string]any{"type": "mieru", "server": "h", "port": 2999, "port-range": "abc",
		"transport": "TCP", "username": "u", "password": "p"})
	if junk == nil || junk.Port != 2999 || junk.PortRange != "" {
		t.Errorf("junk range: %+v", junk)
	}
	for _, rng := range []any{"2099-2090", "0-5", "1-70000", "2999", 5, ""} {
		if clashOne(t, map[string]any{"type": "mieru", "server": "h", "port-range": rng,
			"transport": "TCP", "username": "u", "password": "p"}) != nil {
			t.Errorf("port-range %v alone should drop the entry", rng)
		}
	}
	valid := map[string]any{"type": "mieru", "server": "h", "port": 1, "transport": "TCP", "username": "u", "password": "p"}
	for _, drop := range []string{"username", "password", "transport"} {
		entry := map[string]any{}
		for k, v := range valid {
			if k != drop {
				entry[k] = v
			}
		}
		if clashOne(t, entry) != nil {
			t.Errorf("mieru without %s should be dropped", drop)
		}
	}
	if clashOne(t, map[string]any{"type": "mieru", "server": "h", "port": 1, "transport": "KCP", "username": "u", "password": "p"}) != nil {
		t.Error("mieru with an unknown transport should be dropped")
	}
	p := parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{
		map[string]any{"name": "bad", "type": "mieru", "server": "h", "port": 1, "transport": "TCP", "username": "u"},
		map[string]any{"name": "ok", "type": "vless", "server": "h.example", "port": 443, "uuid": "u"},
	}}))
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "ok" || len(p.Skipped) != 1 ||
		!strings.Contains(p.Skipped[0], "mieru without a username") {
		t.Errorf("broken mieru entry: %+v", p)
	}
}

func TestClashSnell(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "snell", "name": "Snell", "server": "proxy.example.com", "port": 443,
		"psk": "s3cret", "version": 3, "obfs-opts": map[string]any{"mode": "http", "host": "bing.com"}})
	if s == nil {
		t.Fatal("snell entry dropped")
	}
	if s.Protocol != Snell || s.Name != "Snell" || s.Host != "proxy.example.com" || s.Port != 443 ||
		s.PSK != "s3cret" || s.Version != 3 || s.Obfs != "http" || s.ObfsHost != "bing.com" {
		t.Errorf("got %+v", s)
	}
	minimal := clashOne(t, map[string]any{"type": "snell", "server": "h", "port": 443, "psk": "k"})
	if minimal == nil || minimal.PSK != "k" || minimal.Version != 0 || minimal.Obfs != "" || minimal.ObfsHost != "" {
		t.Errorf("minimal: %+v", minimal)
	}
	tlsObfs := clashOne(t, map[string]any{"type": "snell", "server": "h", "port": 443, "psk": "k",
		"obfs-opts": map[string]any{"mode": "tls"}})
	if tlsObfs == nil || tlsObfs.Obfs != "tls" || tlsObfs.ObfsHost != "" {
		t.Errorf("tls obfs: %+v", tlsObfs)
	}
	for _, opts := range []any{"http", []any{"http"}, map[string]any{"mode": "bogus", "host": "bing.com"}} {
		ignored := clashOne(t, map[string]any{"type": "snell", "server": "h", "port": 443, "psk": "k", "obfs-opts": opts})
		if ignored == nil || ignored.Obfs != "" || ignored.ObfsHost != "" {
			t.Errorf("obfs-opts %v: %+v", opts, ignored)
		}
	}
	if clashOne(t, map[string]any{"type": "snell", "server": "h", "port": 443, "version": 3}) != nil {
		t.Error("snell without a psk accepted")
	}
	p := parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{
		map[string]any{"name": "bad", "type": "snell", "server": "h", "port": 443, "version": 3},
		map[string]any{"name": "ok", "type": "vless", "server": "h.example", "port": 443, "uuid": "u"},
	}}))
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "ok" || len(p.Skipped) != 1 ||
		!strings.Contains(p.Skipped[0], "snell without a psk") {
		t.Errorf("broken snell entry: %+v", p)
	}
}

func TestClashHysteria2TUIC(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "hysteria2", "server": "h", "port": 443, "password": "pw", "obfs": "salamander", "obfs-password": "ob", "up": 100, "down": "200", "sni": "s.example"})
	if s.Protocol != Hysteria2 || s.Obfs != "salamander" || s.ObfsPassword != "ob" || s.UpMbps != 100 || s.DownMbps != 200 || s.Security.ServerName != "s.example" {
		t.Errorf("got %+v", s)
	}
	viaAuth := clashOne(t, map[string]any{"type": "hysteria2", "server": "h", "port": 1, "auth": "pw", "obfs": "salamander"})
	if viaAuth.Password != "pw" || viaAuth.Security.Kind != SecurityTLS || viaAuth.Obfs != "" {
		t.Errorf("via auth: %+v", viaAuth)
	}
	if clashOne(t, map[string]any{"type": "hysteria2", "server": "h", "port": 1}) != nil {
		t.Error("hysteria2 without password accepted")
	}
	tuic := clashOne(t, map[string]any{"type": "tuic", "server": "h", "port": 443, "uuid": "u", "password": "pw", "congestion-controller": "bbr", "udp-relay-mode": "native"})
	if tuic.Protocol != TUIC || tuic.CongestionControl != "bbr" || tuic.UDPRelayMode != "native" || tuic.Security.Kind != SecurityTLS {
		t.Errorf("tuic: %+v", tuic)
	}
	if clashOne(t, map[string]any{"type": "tuic", "server": "h", "port": 1, "uuid": "u", "password": "p", "udp-relay-mode": "quic"}).UDPRelayMode != "quic" {
		t.Error("quic lost")
	}
	odd := clashOne(t, map[string]any{"type": "tuic", "server": "h", "port": 1, "uuid": "u", "password": "p", "udp-relay-mode": "weird", "sni": "s"})
	if odd.UDPRelayMode != "" || odd.Security.ServerName != "s" {
		t.Errorf("odd: %+v", odd)
	}
	if clashOne(t, map[string]any{"type": "tuic", "server": "h", "port": 1, "password": "p"}) != nil ||
		clashOne(t, map[string]any{"type": "tuic", "server": "h", "port": 1, "uuid": "u"}) != nil {
		t.Error("incomplete tuic accepted")
	}
}

func TestClashHysteriaV1(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "hysteria", "server": "h.example.com", "port": 443, "auth-str": "s3cret", "obfs": "xplus", "up": "30 Mbps", "down": "1 Gbps", "sni": "h.example.com"})
	if s == nil {
		t.Fatal("hysteria entry dropped")
	}
	if s.Protocol != Hysteria || s.AuthPayload != "s3cret" || s.Obfs != "xplus" || s.UpMbps != 30 || s.DownMbps != 1000 {
		t.Errorf("got %+v", s)
	}
	if s.Security == nil || s.Security.Kind != SecurityTLS || s.Security.ServerName != "h.example.com" {
		t.Errorf("security = %+v", s.Security)
	}
	if len(s.Unsupported) != 0 {
		t.Errorf("unsupported = %v", s.Unsupported)
	}
	// auth_str is the fallback spelling; TLS is implied even without sni.
	plain := clashOne(t, map[string]any{"type": "hysteria", "server": "h.example.com", "port": 443, "auth_str": "s3cret", "skip-cert-verify": true, "protocol": "udp"})
	if plain == nil || plain.AuthPayload != "s3cret" || plain.Security == nil || plain.Security.Kind != SecurityTLS || !plain.Security.AllowInsecure || len(plain.Unsupported) != 0 {
		t.Errorf("auth_str: %+v", plain)
	}
	// Through ParsePayload, so the reason is the one that survives Identify.
	body := mustJSON(t, map[string]any{"proxies": []any{map[string]any{"type": "hysteria", "server": "h.example.com", "port": 443, "auth-str": "s3cret", "protocol": "wechat-video"}}})
	p := ParsePayload(body)
	if len(p.Servers) != 1 {
		t.Fatalf("wechat-video: %+v", p)
	}
	over := p.Servers[0]
	if len(over.Unsupported) != 1 || over.Unsupported[0] != `transport "wechat-video" not supported by any core` || len(SupportedBy(over)) != 0 {
		t.Errorf("wechat-video: %+v", over)
	}
}

func TestClashSSH(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "ssh", "server": "s.example.com", "port": 22, "username": "root", "password": "pw"})
	if s == nil || s.Protocol != SSH || s.User != "root" || s.Password != "pw" || s.PrivateKey != "" {
		t.Errorf("got %+v", s)
	}
	keyed := clashOne(t, map[string]any{"type": "ssh", "server": "s.example.com", "port": 22, "username": "root", "private-key": "KEY"})
	if keyed == nil || keyed.Protocol != SSH || keyed.User != "root" || keyed.PrivateKey != "KEY" || keyed.Password != "" {
		t.Errorf("keyed: %+v", keyed)
	}
	p := parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{
		map[string]any{"type": "ssh", "server": "s.example.com", "port": 22, "password": "pw"},
		map[string]any{"type": "trojan", "server": "t.example.com", "port": 443, "password": "pw"},
	}}))
	if p == nil || len(p.Servers) != 1 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0], "ssh without a username") {
		t.Errorf("missing username: %+v", p)
	}
}

func TestClashHysteria2Units(t *testing.T) {
	s := clashOne(t, map[string]any{"type": "hysteria2", "server": "h.example.com", "port": 443, "password": "pw", "up": "30 Mbps", "down": "1 Gbps"})
	if s == nil || s.UpMbps != 30 || s.DownMbps != 1000 {
		t.Errorf("units: %+v", s)
	}
	bad := clashOne(t, map[string]any{"type": "hysteria2", "server": "h.example.com", "port": 443, "password": "pw", "up": "fast", "down": "100 Kbps"})
	if bad == nil || bad.UpMbps != 0 || bad.DownMbps != 0 {
		t.Errorf("garbage: %+v", bad)
	}
}

func TestClashMbps(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{100, 100}, {12.6, 13}, {0.2, 0}, {-5, 0}, {0, 0},
		{"30 Mbps", 30}, {"1 Gbps", 1000}, {"1 gbps", 1000}, {" 2.5 Gbps ", 2500}, {"2.5g", 0}, {"80", 80},
		{"fast", 0}, {"100 Kbps", 0}, {"", 0}, {nil, 0}, {true, 0},
	}
	for _, c := range cases {
		if got := clashMbps(c.in); got != c.want {
			t.Errorf("clashMbps(%#v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestClashWireGuardSOCKSHTTP(t *testing.T) {
	kebab := clashOne(t, map[string]any{"type": "wireguard", "server": "h", "port": 51820, "private-key": "PRIV", "public-key": "PEER", "ip": "10.0.0.2", "ipv6": "fd00::2", "preshared-key": "PSK", "mtu": 1420})
	if kebab.Protocol != WireGuard || kebab.PrivateKey != "PRIV" || kebab.PeerPublicKey != "PEER" || !equalStrings(kebab.LocalAddress, []string{"10.0.0.2", "fd00::2"}) || kebab.PreSharedKey != "PSK" || kebab.MTU != 1420 {
		t.Errorf("kebab: %+v", kebab)
	}
	camel := clashOne(t, map[string]any{"type": "wireguard", "server": "h", "port": 1, "privateKey": "PRIV", "publicKey": "PEER", "ipv6": "fd00::2"})
	if camel.PrivateKey != "PRIV" || !equalStrings(camel.LocalAddress, []string{"fd00::2"}) || camel.PreSharedKey != "" {
		t.Errorf("camel: %+v", camel)
	}
	for _, proxy := range []map[string]any{
		{"type": "wireguard", "server": "h", "port": 1, "public-key": "PEER", "ip": "10.0.0.2"},
		{"type": "wireguard", "server": "h", "port": 1, "private-key": "PRIV", "ip": "10.0.0.2"},
		{"type": "wireguard", "server": "h", "port": 1, "private-key": "PRIV", "public-key": "PEER"},
	} {
		if clashOne(t, proxy) != nil {
			t.Errorf("incomplete wireguard accepted: %v", proxy)
		}
	}
	socks := clashOne(t, map[string]any{"type": "socks5", "server": "h", "port": 1080, "username": "u", "password": "p"})
	if socks.Protocol != SOCKS || socks.SocksVersion != "5" || socks.User != "u" || socks.Password != "p" {
		t.Errorf("socks: %+v", socks)
	}
	if bare := clashOne(t, map[string]any{"type": "socks5", "server": "h", "port": 1080}); bare.User != "" {
		t.Errorf("bare socks: %+v", bare)
	}
	h := clashOne(t, map[string]any{"type": "http", "server": "h", "port": 8080, "username": "u", "password": "p"})
	if h.Protocol != HTTP || h.User != "u" || h.Security != nil {
		t.Errorf("http: %+v", h)
	}
	if clashOne(t, map[string]any{"type": "https", "server": "h", "port": 8443}).Security.Kind != SecurityTLS ||
		clashOne(t, map[string]any{"type": "http", "server": "h", "port": 8080, "tls": true}).Security.Kind != SecurityTLS {
		t.Error("https / tls:true should mean TLS")
	}
}

func TestClashWireGuardAmnezia(t *testing.T) {
	base := map[string]any{"type": "wireguard", "server": "h", "port": 51820, "private-key": "PRIV", "public-key": "PEER", "ip": "10.0.0.2"}
	s := clashOne(t, merge(base, map[string]any{"amnezia-wg-option": map[string]any{
		"jc": 4, "jmin": 40, "jmax": 70, "s1": 0, "s2": 1.5, "s3": -1, "h1": 1, "h2": "100-200",
		"h3": "", "i1": "<b 0xdeadbeef>", "j1": true, "itime": "30",
	}}))
	if s == nil || s.Amnezia == nil {
		t.Fatalf("no amnezia: %+v", s)
	}
	data, _ := json.Marshal(s.Amnezia)
	var got map[string]any
	_ = json.Unmarshal(data, &got)
	want := map[string]any{
		"jc": float64(4), "jmin": float64(40), "jmax": float64(70), "s1": float64(0),
		"h1": "1", "h2": "100-200", "i1": "<b 0xdeadbeef>", "itime": float64(30),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("amnezia = %v, want %v", got, want)
	}
	// Keys are matched case-insensitively.
	upper := clashOne(t, merge(base, map[string]any{"amnezia-wg-option": map[string]any{"JC": 4, "H2": "100-200"}}))
	if upper == nil || upper.Amnezia == nil || *upper.Amnezia.JC != 4 || *upper.Amnezia.H2 != "100-200" {
		t.Errorf("upper-case keys: %+v", upper)
	}
	// Unknown-only or non-object options leave a plain WireGuard server.
	for _, opt := range []any{
		map[string]any{"unknown": 1},
		[]any{map[string]any{"jc": 4}},
		"jc=4",
	} {
		plain := clashOne(t, merge(base, map[string]any{"amnezia-wg-option": opt}))
		if plain == nil || plain.Amnezia != nil {
			t.Errorf("option %#v produced amnezia: %+v", opt, plain)
		}
	}
}

func TestClashRules(t *testing.T) {
	routingFor := func(rules any) *Routing {
		return parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{clashTrojan("T")}, "rules": rules})).Routing
	}
	if parseClashYAML(mustJSON(t, map[string]any{"proxies": []any{clashTrojan("T")}})).Routing != nil || routingFor(map[string]any{"a": 1}) != nil {
		t.Error("absent rules should give no routing")
	}
	r := routingFor([]any{
		"DOMAIN,proxy.example", "DOMAIN-SUFFIX,direct.example,DIRECT", "DOMAIN-KEYWORD,ads,REJECT", "DOMAIN,blocked.example,BLOCK",
		"GEOSITE,Google", "GEOSITE,Category-Ru,DIRECT", "GEOSITE,Category-Ads,REJECT",
		"GEOIP,Telegram", "GEOIP,RU,DIRECT", "GEOIP,Ads,REJECT",
		"IP-CIDR,10.0.0.0/8,DIRECT", 42, "MATCH,,DIRECT",
	})
	want := &Routing{
		ProxyDomains: []string{"proxy.example"}, DirectDomains: []string{"direct.example"}, BlockDomains: []string{"ads", "blocked.example"},
		ProxyGeosite: []string{"google"}, DirectGeosite: []string{"category-ru"}, BlockGeosite: []string{"category-ads"},
		ProxyGeoIP: []string{"telegram"}, DirectGeoIP: []string{"ru"}, BlockGeoIP: []string{"ads"},
		Mode: RoutingRules,
	}
	if mustJSON(t, r) != mustJSON(t, want) {
		t.Errorf("got  %s\nwant %s", mustJSON(t, r), mustJSON(t, want))
	}
	if routingFor([]any{"FINAL,,Proxy"}).Mode != RoutingGlobal || routingFor([]any{"MATCH"}).Mode != RoutingGlobal {
		t.Error("FINAL/MATCH without DIRECT should be global")
	}
	if routingFor([]any{"DOMAIN,a.example"}).Mode != "" {
		t.Error("no MATCH should leave the mode unset")
	}
	if mustJSON(t, routingFor([]any{})) != `{"proxyDomains":[],"directDomains":[],"blockDomains":[]}` {
		t.Errorf("empty rules = %s", mustJSON(t, routingFor([]any{})))
	}
}
