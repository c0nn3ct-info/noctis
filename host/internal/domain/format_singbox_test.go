package domain

import (
	"strings"
	"testing"
)

func sbOne(t *testing.T, ob map[string]any) *Server {
	t.Helper()
	p := parseSingBoxJSON(mustJSON(t, map[string]any{"outbounds": []any{ob}}))
	if p == nil {
		return nil
	}
	return p.Servers[0]
}

func TestSingBoxDocumentShape(t *testing.T) {
	for _, raw := range []string{"vless://x", "{bad json", "{}", `{"outbounds": "nope"}`} {
		if parseSingBoxJSON(raw) != nil {
			t.Errorf("%q matched", raw)
		}
	}
	if p := parseSingBoxJSON(mustJSON(t, map[string]any{"outbounds": []any{map[string]any{"type": "direct"}, map[string]any{"type": "dns"}}})); p != nil {
		t.Errorf("plumbing-only doc matched: %+v", p)
	}
	// server_port must be a number in this dialect.
	if sbOne(t, map[string]any{"type": "trojan", "server": "h.example", "server_port": "443", "password": "p"}) != nil {
		t.Error("a string port was accepted")
	}
	if sbOne(t, map[string]any{"type": "trojan", "server_port": 443, "password": "p"}) != nil {
		t.Error("a missing server was accepted")
	}
	if sbOne(t, map[string]any{"type": "block", "server": "h.example", "server_port": 80}) != nil {
		t.Error("an unknown type was accepted")
	}
	// Non-object entries and plumbing produce no report line; a broken real
	// outbound does.
	p := parseSingBoxJSON(mustJSON(t, map[string]any{"outbounds": []any{42, map[string]any{"type": "selector"},
		map[string]any{"type": "vless", "server": "h", "server_port": 1}, sb("ok")}}))
	if p == nil || len(p.Servers) != 1 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0], "outbound 3: vless without a uuid") {
		t.Errorf("got %+v", p)
	}
}

func TestSingBoxRawAndRouting(t *testing.T) {
	p := parseSingBoxJSON(mustJSON(t, map[string]any{"outbounds": []any{
		map[string]any{"type": "trojan", "tag": "de", "server": "de.example.com", "server_port": 443, "password": "pw"}}}))
	if p == nil || !strings.Contains(p.Servers[0].Raw, `"tag":"de"`) || p.Routing != nil {
		t.Fatalf("got %+v", p)
	}
}

func TestSingBoxVLESSRealityWS(t *testing.T) {
	s := sbOne(t, map[string]any{
		"type": "vless", "tag": "NL 1", "server": "nl.example.com", "server_port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "flow": "xtls-rprx-vision",
		"tls": map[string]any{"enabled": true, "server_name": "yahoo.com",
			"utls":    map[string]any{"enabled": true, "fingerprint": "chrome"},
			"reality": map[string]any{"enabled": true, "public_key": "PUBKEY", "short_id": "5a"}},
		"transport": map[string]any{"type": "ws", "path": "/ws", "headers": map[string]any{"Host": "cdn.example.com"}},
	})
	if s == nil || s.Protocol != VLESS || s.Name != "NL 1" || s.Flow != "xtls-rprx-vision" {
		t.Fatalf("got %+v", s)
	}
	sec := s.Security
	if sec.Kind != SecurityReality || sec.ServerName != "yahoo.com" || sec.PublicKey != "PUBKEY" || sec.ShortID != "5a" || sec.Fingerprint != "chrome" {
		t.Errorf("security = %+v", sec)
	}
	if s.Transport.Kind != TransportWS || s.Transport.Path != "/ws" || s.Transport.FirstHost() != "cdn.example.com" {
		t.Errorf("transport = %+v", s.Transport)
	}
}

func TestSingBoxVLESSEdges(t *testing.T) {
	if sbOne(t, map[string]any{"type": "vless", "server": "h.example", "server_port": 443}) != nil {
		t.Error("vless without uuid accepted")
	}
	s := sbOne(t, map[string]any{"type": "vless", "server": "h.example", "server_port": 443, "uuid": "u",
		"tls": map[string]any{"enabled": false}, "transport": map[string]any{"type": "meek"}})
	if s.Name != "h.example:443" || s.Security != nil {
		t.Errorf("got %+v", s)
	}
	// A transport no core implements is kept and flagged, as the URI parser
	// does, rather than silently read as tcp.
	if s.Transport.Kind != TransportUnsupported || s.Transport.Type != "meek" || len(UnsupportedReasons(s)) == 0 {
		t.Errorf("transport = %+v unsupported = %v", s.Transport, UnsupportedReasons(s))
	}
	bare := sbOne(t, map[string]any{"type": "vless", "server": "h.example", "server_port": 443, "uuid": "u",
		"tls": map[string]any{"enabled": true, "reality": map[string]any{"enabled": true}}})
	if bare.Security.Kind != SecurityReality || bare.Security.ServerName != "" || bare.Security.PublicKey != "" {
		t.Errorf("reality defaults: %+v", bare.Security)
	}
}

// sing-box has no mKCP transport, so a `kcp` block stays flagged.
func TestSingBoxKCPTransportStaysUnsupported(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "vless", "server": "h.example", "server_port": 443, "uuid": "u",
		"transport": map[string]any{"type": "kcp"}})
	if s.Transport.Kind != TransportUnsupported || s.Transport.Type != "kcp" {
		t.Errorf("transport = %+v", s.Transport)
	}
}

func TestSingBoxQUICTransport(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "vless", "server": "h.example", "server_port": 443, "uuid": "u",
		"tls": map[string]any{"enabled": true}, "transport": map[string]any{"type": "quic"}})
	if s.Transport.Kind != TransportQUIC {
		t.Errorf("transport = %+v", s.Transport)
	}
}

func TestSingBoxVMessTLSAndGRPC(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "vmess", "server": "h.example", "server_port": 443, "uuid": "u", "alter_id": 0,
		"tls": map[string]any{"enabled": true, "server_name": "sni.example", "alpn": []any{"h2", "http/1.1"}, "insecure": true,
			"utls": map[string]any{"enabled": true, "fingerprint": "firefox"}, "reality": map[string]any{"enabled": false}},
		"transport": map[string]any{"type": "grpc", "service_name": "svc"}})
	if s.Protocol != VMess || s.AlterID != 0 {
		t.Fatalf("got %+v", s)
	}
	sec := s.Security
	if sec.Kind != SecurityTLS || sec.ServerName != "sni.example" || len(sec.ALPN) != 2 || !sec.AllowInsecure || sec.Fingerprint != "firefox" {
		t.Errorf("security = %+v", sec)
	}
	if s.Transport.Kind != TransportGRPC || s.Transport.ServiceName != "svc" {
		t.Errorf("transport = %+v", s.Transport)
	}
	if sbOne(t, map[string]any{"type": "vmess", "server": "h.example", "server_port": 443}) != nil {
		t.Error("vmess without uuid accepted")
	}
}

func TestSingBoxTrojanShadowsocks(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "trojan", "server": "h.example", "server_port": 443, "password": "pw", "tls": map[string]any{"enabled": true}})
	if s.Protocol != Trojan || s.Password != "pw" || s.Security.Kind != SecurityTLS || s.Security.ServerName != "" {
		t.Errorf("got %+v", s)
	}
	if sbOne(t, map[string]any{"type": "trojan", "server": "h.example", "server_port": 443}) != nil {
		t.Error("trojan without password accepted")
	}
	ss := sbOne(t, map[string]any{"type": "shadowsocks", "server": "h.example", "server_port": 8388, "method": "aes-256-gcm", "password": "pw",
		"plugin": "obfs-local", "plugin_opts": "obfs=http"})
	if ss.Method != "aes-256-gcm" || ss.Plugin != "obfs-local" || ss.PluginOpts != "obfs=http" {
		t.Errorf("got %+v", ss)
	}
	if sbOne(t, map[string]any{"type": "shadowsocks", "server": "h", "server_port": 1, "password": "pw"}) != nil ||
		sbOne(t, map[string]any{"type": "shadowsocks", "server": "h", "server_port": 1, "method": "rc4"}) != nil {
		t.Error("incomplete shadowsocks accepted")
	}
}

func TestSingBoxHysteria(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "hysteria2", "server": "h.example", "server_port": 443, "password": "pw",
		"obfs": map[string]any{"type": "salamander", "password": "ob"}, "up_mbps": 100, "down_mbps": 200,
		"tls": map[string]any{"enabled": true, "insecure": true}})
	if s.Protocol != Hysteria2 || s.Obfs != "salamander" || s.ObfsPassword != "ob" || s.UpMbps != 100 || s.DownMbps != 200 || !s.Security.AllowInsecure {
		t.Errorf("got %+v", s)
	}
	other := sbOne(t, map[string]any{"type": "hysteria2", "server": "h", "server_port": 1, "password": "pw", "obfs": map[string]any{"type": "other", "password": "x"}})
	if other.Obfs != "" {
		t.Errorf("non-salamander obfs kept: %+v", other)
	}
	if sbOne(t, map[string]any{"type": "hysteria2", "server": "h", "server_port": 1}) != nil {
		t.Error("hysteria2 without password accepted")
	}
	v1 := sbOne(t, map[string]any{"type": "hysteria", "server": "h", "server_port": 443, "auth_str": "secret", "obfs": "xplus", "up_mbps": 50, "down_mbps": 150, "tls": map[string]any{"enabled": true}})
	if v1.Protocol != Hysteria || v1.AuthPayload != "secret" || v1.Obfs != "xplus" || v1.UpMbps != 50 || v1.DownMbps != 150 || v1.Security.Kind != SecurityTLS {
		t.Errorf("got %+v", v1)
	}
	if bare := sbOne(t, map[string]any{"type": "hysteria", "server": "h", "server_port": 443}); bare == nil || bare.AuthPayload != "" {
		t.Errorf("bare hysteria: %+v", bare)
	}
}

func TestSingBoxTUIC(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "tuic", "server": "h", "server_port": 443, "uuid": "u", "password": "pw",
		"congestion_control": "bbr", "udp_relay_mode": "native", "tls": map[string]any{"enabled": true}})
	if s.Protocol != TUIC || s.UUID != "u" || s.CongestionControl != "bbr" || s.UDPRelayMode != "native" {
		t.Errorf("got %+v", s)
	}
	if q := sbOne(t, map[string]any{"type": "tuic", "server": "h", "server_port": 1, "uuid": "u", "password": "p", "udp_relay_mode": "quic"}); q.UDPRelayMode != "quic" {
		t.Errorf("quic: %+v", q)
	}
	if odd := sbOne(t, map[string]any{"type": "tuic", "server": "h", "server_port": 1, "uuid": "u", "password": "p", "udp_relay_mode": "weird"}); odd.UDPRelayMode != "" {
		t.Errorf("weird mode kept: %+v", odd)
	}
	if sbOne(t, map[string]any{"type": "tuic", "server": "h", "server_port": 1, "password": "p"}) != nil ||
		sbOne(t, map[string]any{"type": "tuic", "server": "h", "server_port": 1, "uuid": "u"}) != nil {
		t.Error("incomplete tuic accepted")
	}
}

func TestSingBoxWireGuard(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "wireguard", "server": "h.example", "server_port": 51820, "private_key": "PRIV", "peer_public_key": "PEER",
		"local_address": []any{"10.0.0.2/32", 42}, "pre_shared_key": "PSK", "mtu": 1420, "reserved": []any{1, "x", 2}})
	if s.Protocol != WireGuard || s.PrivateKey != "PRIV" || s.PeerPublicKey != "PEER" || !equalStrings(s.LocalAddress, []string{"10.0.0.2/32"}) ||
		s.PreSharedKey != "PSK" || s.MTU != 1420 || len(s.Reserved) != 2 || s.Reserved[1] != 2 {
		t.Errorf("got %+v", s)
	}
	base := map[string]any{"type": "wireguard", "server": "h", "server_port": 1, "private_key": "PRIV", "peer_public_key": "PEER", "local_address": []any{"10.0.0.2/32"}}
	if n := sbOne(t, merge(base, map[string]any{"reserved": []any{"not-a-number"}})); n.Reserved != nil || n.MTU != 0 {
		t.Errorf("got %+v", n)
	}
	for _, k := range []string{"private_key", "peer_public_key", "local_address"} {
		if sbOne(t, without(base, k)) != nil {
			t.Errorf("wireguard without %s accepted", k)
		}
	}
	if sbOne(t, merge(base, map[string]any{"local_address": []any{}})) != nil {
		t.Error("wireguard with an empty address list accepted")
	}
}

func TestSingBoxAnyTLSShadowTLSSSH(t *testing.T) {
	if s := sbOne(t, map[string]any{"type": "anytls", "server": "h", "server_port": 1, "password": "pw", "tls": map[string]any{"enabled": true}}); s.Protocol != AnyTLS || s.Password != "pw" {
		t.Errorf("got %+v", s)
	}
	if sbOne(t, map[string]any{"type": "anytls", "server": "h", "server_port": 1}) != nil {
		t.Error("anytls without password accepted")
	}
	st := func(extra map[string]any) *Server {
		return sbOne(t, merge(map[string]any{"type": "shadowtls", "server": "h", "server_port": 1, "password": "p"}, extra))
	}
	if st(nil).Version != 3 || st(map[string]any{"version": 1}).Version != 1 || st(map[string]any{"version": 2}).Version != 2 || st(map[string]any{"version": 9}).Version != 3 {
		t.Error("shadowtls version clamp is wrong")
	}
	if sbOne(t, map[string]any{"type": "shadowtls", "server": "h", "server_port": 1}) != nil {
		t.Error("shadowtls without password accepted")
	}
	ssh := sbOne(t, map[string]any{"type": "ssh", "server": "h", "server_port": 22, "user": "root", "password": "pw", "private_key": "KEY"})
	if ssh.Protocol != SSH || ssh.User != "root" || ssh.Password != "pw" || ssh.PrivateKey != "KEY" {
		t.Errorf("got %+v", ssh)
	}
	if sbOne(t, map[string]any{"type": "ssh", "server": "h", "server_port": 22}) != nil {
		t.Error("ssh without user accepted")
	}
}

func TestSingBoxSOCKSHTTP(t *testing.T) {
	s := sbOne(t, map[string]any{"type": "socks", "server": "h", "server_port": 1, "version": "5", "username": "u", "password": "p"})
	if s.Protocol != SOCKS || s.SocksVersion != "5" || s.User != "u" || s.Password != "p" {
		t.Errorf("got %+v", s)
	}
	if sbOne(t, map[string]any{"type": "socks", "server": "h", "server_port": 1, "version": "4a"}).SocksVersion != "4a" {
		t.Error("4a lost")
	}
	if sbOne(t, map[string]any{"type": "socks", "server": "h", "server_port": 1, "version": 5}).SocksVersion != "" {
		t.Error("a numeric version was accepted")
	}
	h := sbOne(t, map[string]any{"type": "http", "server": "h", "server_port": 1, "username": "u", "password": "p", "tls": map[string]any{"enabled": true}})
	if h.Protocol != HTTP || h.User != "u" || h.Security.Kind != SecurityTLS {
		t.Errorf("got %+v", h)
	}
	if bare := sbOne(t, map[string]any{"type": "http", "server": "h", "server_port": 1}); bare.User != "" || bare.Security != nil {
		t.Errorf("bare http: %+v", bare)
	}
}

func TestSingBoxTransportDialects(t *testing.T) {
	base := map[string]any{"type": "vless", "server": "h", "server_port": 1, "uuid": "u"}
	tr := func(transport any) *Transport {
		if transport == nil {
			return sbOne(t, base).Transport
		}
		return sbOne(t, merge(base, map[string]any{"transport": transport})).Transport
	}
	if got := tr(nil); got.Kind != TransportTCP {
		t.Errorf("no block: %+v", got)
	}
	if got := tr(map[string]any{"type": "ws"}); got.Kind != TransportWS || got.Path != "/" || got.Host != nil {
		t.Errorf("ws: %+v", got)
	}
	if got := tr(map[string]any{"type": "grpc"}); got.Kind != TransportGRPC || got.ServiceName != "" {
		t.Errorf("grpc: %+v", got)
	}
	if got := tr(map[string]any{"type": "httpupgrade", "path": "/up", "host": "cdn.example"}); got.Kind != TransportHTTPUpgrade || got.Path != "/up" || got.FirstHost() != "cdn.example" {
		t.Errorf("httpupgrade: %+v", got)
	}
	if got := tr(map[string]any{"type": "httpupgrade"}); got.Path != "/" || got.Host != nil {
		t.Errorf("bare httpupgrade: %+v", got)
	}
	if got := tr(map[string]any{"type": "http", "path": "/h", "host": []any{"a.example", "b.example"}}); got.Kind != TransportHTTP || got.Path != "/h" || len(got.Host) != 2 {
		t.Errorf("http: %+v", got)
	}
	if got := tr(map[string]any{"type": "http"}); got.Kind != TransportHTTP || got.Host != nil {
		t.Errorf("bare http: %+v", got)
	}
}

func TestParseSingBoxRoute(t *testing.T) {
	if ParseSingBoxRoute(nil) != nil || ParseSingBoxRoute(map[string]any{}) != nil || ParseSingBoxRoute(map[string]any{"rules": "nope"}) != nil {
		t.Error("route without rules should be nil")
	}
	r := ParseSingBoxRoute(map[string]any{
		"rules": []any{
			map[string]any{"outbound": "direct", "domain_suffix": []any{".ru"}, "domain": []any{"direct.example"}, "geosite": []any{"category-ru"}, "geoip": []any{"ru"}},
			map[string]any{"outbound": "block", "domain_suffix": []any{"ads.example"}, "geosite": []any{"category-ads"}, "geoip": []any{"ad-net"}},
			map[string]any{"outbound": "proxy-out", "domain": []any{"proxy.example"}, "geosite": []any{"google"}, "geoip": []any{"telegram"}},
			map[string]any{"domain": []any{"implicit-proxy.example", "proxy.example"}},
			"not a rule",
		},
		"final": "direct",
	})
	want := &Routing{
		ProxyDomains: []string{"proxy.example", "implicit-proxy.example"}, DirectDomains: []string{".ru", "direct.example"}, BlockDomains: []string{"ads.example"},
		ProxyGeosite: []string{"google"}, DirectGeosite: []string{"category-ru"}, BlockGeosite: []string{"category-ads"},
		ProxyGeoIP: []string{"telegram"}, DirectGeoIP: []string{"ru"}, BlockGeoIP: []string{"ad-net"},
		Mode: RoutingRules,
	}
	if mustJSON(t, r) != mustJSON(t, want) {
		t.Errorf("got  %s\nwant %s", mustJSON(t, r), mustJSON(t, want))
	}
	if ParseSingBoxRoute(map[string]any{"rules": []any{}, "final": "proxy-out"}).Mode != RoutingGlobal {
		t.Error("final=proxy-out should be global")
	}
	if ParseSingBoxRoute(map[string]any{"rules": []any{}, "final": "dns-out"}).Mode != "" {
		t.Error("final=dns-out says nothing about the mode")
	}
	empty := ParseSingBoxRoute(map[string]any{"rules": []any{map[string]any{"outbound": "direct"}}})
	if mustJSON(t, empty) != `{"proxyDomains":[],"directDomains":[],"blockDomains":[]}` {
		t.Errorf("empty = %s", mustJSON(t, empty))
	}
	p := parseSingBoxJSON(mustJSON(t, map[string]any{"outbounds": []any{sb("h")},
		"route": map[string]any{"rules": []any{map[string]any{"outbound": "direct", "domain": []any{"a.example"}}}, "final": "direct"}}))
	if p.Routing == nil || !equalStrings(p.Routing.DirectDomains, []string{"a.example"}) || p.Routing.Mode != RoutingRules {
		t.Errorf("routing not attached: %+v", p.Routing)
	}
}

func merge(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func without(base map[string]any, key string) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		if k != key {
			out[k] = v
		}
	}
	return out
}
