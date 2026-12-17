package domain

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
)

// b64 encodes a payload the way a panel would.
func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// One test per protocol: the shape a panel actually emits, then the ways it
// goes wrong. The assertions name fields rather than comparing whole structs,
// so a new field added to Server does not rewrite thirteen tests.

func TestParseVLESS(t *testing.T) {
	s := mustParse(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443"+
		"?type=ws&path=%2Fws&host=cdn.example.com&security=reality&sni=a.com&pbk=PBK&sid=ab&fp=chrome&spx=%2F&flow=xtls-rprx-vision#NL")
	if s.Protocol != VLESS || s.UUID != "d342d11e-d424-4583-b36e-524ab1f0afa4" {
		t.Fatalf("got %+v", s)
	}
	if s.Flow != "xtls-rprx-vision" || s.Encryption != "none" {
		t.Errorf("flow=%q encryption=%q", s.Flow, s.Encryption)
	}
	if s.Transport.Kind != TransportWS || s.Transport.Path != "/ws" || s.Transport.FirstHost() != "cdn.example.com" {
		t.Errorf("transport = %+v", s.Transport)
	}
	want := &Security{Kind: SecurityReality, ServerName: "a.com", PublicKey: "PBK", ShortID: "ab", Fingerprint: "chrome", SpiderX: "/"}
	if !reflect.DeepEqual(s.Security, want) {
		t.Errorf("security = %+v, want %+v", s.Security, want)
	}
}

func TestParseVLESSRejections(t *testing.T) {
	wantErr(t, "vless://example.com:443", "missing UUID")
	// REALITY without a target name or a key cannot be dialled at all; a config
	// built from it fails at connect time pointing at the core, not the link.
	wantErr(t, "vless://u@example.com:443?security=reality&pbk=k", "reality requires sni")
	wantErr(t, "vless://u@example.com:443?security=reality&sni=a.com", "reality requires pbk")
}

func TestParseTrojan(t *testing.T) {
	// No `security` parameter at all still means TLS, with the sni honoured.
	s := mustParse(t, "trojan://pw@t.example:443?peer=sni.example&alpn=h2,http%2F1.1&fp=firefox&allowInsecure=1#T")
	if s.Password != "pw" {
		t.Fatalf("password = %q", s.Password)
	}
	sec := s.Security
	if sec.Kind != SecurityTLS || sec.ServerName != "sni.example" || sec.Fingerprint != "firefox" || !sec.AllowInsecure {
		t.Errorf("security = %+v", sec)
	}
	if !reflect.DeepEqual(sec.ALPN, []string{"h2", "http/1.1"}) {
		t.Errorf("alpn = %v", sec.ALPN)
	}
	// An explicit security=none is respected: the user said plaintext.
	plain := mustParse(t, "trojan://pw@t.example:443?security=none")
	if plain.Security.Kind != SecurityNone {
		t.Errorf("explicit none became %q", plain.Security.Kind)
	}
	wantErr(t, "trojan://t.example:443", "missing password")
}

func TestParseVMessURLForm(t *testing.T) {
	s := mustParse(t, "vmess://uuid-1@v.example:443?type=grpc&serviceName=svc&mode=multi&scy=aes-128-gcm&aid=4&security=tls&sni=v.example#V")
	if s.Protocol != VMess || s.UUID != "uuid-1" || s.Cipher != "aes-128-gcm" || s.AlterID != 4 {
		t.Fatalf("got %+v", s)
	}
	if s.Transport.Kind != TransportGRPC || s.Transport.ServiceName != "svc" || s.Transport.Mode != "multi" {
		t.Errorf("transport = %+v", s.Transport)
	}
	wantErr(t, "vmess://@v.example:443", "missing UUID")
}

func TestParseVMessV2rayN(t *testing.T) {
	// port and aid quoted, which is what most panels emit.
	payload := `{"v":"2","ps":"Test","add":"1.2.3.4","port":"443","id":"abc","aid":"0","scy":"auto","net":"ws","path":"/p","host":"h.com","tls":"tls","sni":"s.com","alpn":"h2","fp":"chrome"}`
	s := mustParse(t, "vmess://"+b64(payload))
	if s.Name != "Test" || s.Host != "1.2.3.4" || s.Port != 443 || s.UUID != "abc" {
		t.Fatalf("got %+v", s)
	}
	if s.Cipher != "auto" {
		t.Errorf("cipher = %q", s.Cipher)
	}
	if s.Transport.Kind != TransportWS || s.Transport.Path != "/p" || s.Transport.FirstHost() != "h.com" {
		t.Errorf("transport = %+v", s.Transport)
	}
	if s.Security.ServerName != "s.com" || s.Security.Fingerprint != "chrome" {
		t.Errorf("security = %+v", s.Security)
	}
}

func TestParseVMessV2rayNReality(t *testing.T) {
	s := mustParse(t, "vmess://"+b64(`{"add":"1.2.3.4","port":443,"id":"abc","tls":"reality","sni":"s.com","pbk":"k","sid":"01"}`))
	if s.Security.Kind != SecurityReality || s.Security.PublicKey != "k" || s.Security.ShortID != "01" {
		t.Errorf("security = %+v", s.Security)
	}
	// A name the payload does not carry falls back to the endpoint.
	if s.Name != "1.2.3.4:443" {
		t.Errorf("name = %q", s.Name)
	}
	wantErr(t, "vmess://"+b64(`{"add":"h","port":1,"id":"a","tls":"reality","pbk":"k"}`), "reality requires sni")
	wantErr(t, "vmess://"+b64(`{"add":"h","port":1,"id":"a","tls":"reality","sni":"s"}`), "reality requires pbk")
}

func TestParseVMessV2rayNRejections(t *testing.T) {
	wantErr(t, "vmess://!!!not-base64!!!", "not base64")
	wantErr(t, "vmess://"+b64(`not json`), "bad JSON")
	wantErr(t, "vmess://"+b64(`{"port":443,"id":"a"}`), "missing host")
	wantErr(t, "vmess://"+b64(`{"add":"h","port":"0","id":"a"}`), "invalid port")
	wantErr(t, "vmess://"+b64(`{"add":"h","port":443}`), "missing UUID")
}

func TestTransportFromV2rayN(t *testing.T) {
	cases := []struct {
		net, headerType, host, path string
		want                        Transport
	}{
		{"", "", "", "", Transport{Kind: TransportTCP}},
		{"tcp", "http", "", "", Transport{Kind: TransportTCP, HeaderType: "http"}},
		{"ws", "", "h", "", Transport{Kind: TransportWS, Path: "/", Host: []string{"h"}}},
		// v2rayN has no query string, so grpc's service name rides in `path`.
		{"grpc", "", "", "svc", Transport{Kind: TransportGRPC, ServiceName: "svc"}},
		{"httpupgrade", "", "h", "/u", Transport{Kind: TransportHTTPUpgrade, Path: "/u", Host: []string{"h"}}},
		{"h2", "", "a,b", "/p", Transport{Kind: TransportHTTP, Path: "/p", Host: []string{"a", "b"}}},
		{"meek", "", "", "", Transport{Kind: TransportUnsupported, Type: "meek"}},
		// v2rayN keeps the mKCP header in type, the seed in path and the dns domain in host.
		{"kcp", "", "", "", Transport{Kind: TransportKCP}},
		{"mkcp", "none", "", "", Transport{Kind: TransportKCP}},
		{"kcp", "wechat-video", "", "s1", Transport{Kind: TransportKCP, HeaderType: "wechat-video", Seed: "s1"}},
		{"kcp", "dns", "d.example.com", "", Transport{Kind: TransportKCP, HeaderType: "dns", Domain: "d.example.com"}},
		{"kcp", "srtp", "d.example.com", "", Transport{Kind: TransportKCP, HeaderType: "srtp"}},
		{"kcp", "http", "", "", Transport{Kind: TransportUnsupported, Type: "kcp+http"}},
		// v2rayN keeps the QUIC security in host, the key in path and the header in type.
		{"quic", "", "", "", Transport{Kind: TransportQUIC}},
		{"quic", "none", "none", "", Transport{Kind: TransportQUIC}},
		{"quic", "", "aes-128-gcm", "", Transport{Kind: TransportUnsupported, Type: "quic+security"}},
		{"quic", "", "", "k", Transport{Kind: TransportUnsupported, Type: "quic+key"}},
		{"quic", "wechat-video", "", "", Transport{Kind: TransportUnsupported, Type: "quic+header"}},
	}
	for _, tc := range cases {
		got := transportFromV2rayN(tc.net, tc.headerType, tc.host, tc.path)
		if !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("net=%q -> %+v, want %+v", tc.net, *got, tc.want)
		}
	}
}

func TestParseShadowsocksSIP002(t *testing.T) {
	s := mustParse(t, "ss://aes-256-gcm:pa%3Ass@1.2.3.4:8388?plugin=obfs-local%3Bobfs%3Dhttp#SS")
	if s.Method != "aes-256-gcm" || s.Password != "pa:ss" {
		t.Fatalf("method=%q password=%q", s.Method, s.Password)
	}
	if s.Plugin != "obfs-local" || s.PluginOpts != "obfs=http" {
		t.Errorf("plugin=%q opts=%q", s.Plugin, s.PluginOpts)
	}
}

func TestParseShadowsocksBase64Userinfo(t *testing.T) {
	s := mustParse(t, "ss://"+b64("aes-256-gcm:pass")+"@1.2.3.4:8388#SS")
	if s.Method != "aes-256-gcm" || s.Password != "pass" {
		t.Errorf("got method=%q password=%q", s.Method, s.Password)
	}
	// IPv6 in the host:port half.
	s = mustParse(t, "ss://"+b64("aes-256-gcm:pass")+"@[2001:db8::1]:8388")
	if s.Host != "2001:db8::1" {
		t.Errorf("host = %q", s.Host)
	}
}

func TestParseShadowsocksLegacy(t *testing.T) {
	s := mustParse(t, "ss://"+b64("aes-256-gcm:pass@1.2.3.4:8388")+"#Legacy")
	if s.Method != "aes-256-gcm" || s.Password != "pass" || s.Host != "1.2.3.4" || s.Port != 8388 {
		t.Fatalf("got %+v", s)
	}
	if s.Name != "Legacy" {
		t.Errorf("name = %q", s.Name)
	}
	// No fragment: the endpoint names it.
	s = mustParse(t, "ss://"+b64("aes-256-gcm:pass@[2001:db8::1]:8388"))
	if s.Host != "2001:db8::1" || s.Name != "[2001:db8::1]:8388" {
		t.Errorf("got host=%q name=%q", s.Host, s.Name)
	}
}

func TestParseShadowsocksRejections(t *testing.T) {
	cases := []struct{ uri, want string }{
		{"ss://nocolon@1.2.3.4:8388", "malformed userinfo"},
		{"ss://aes-256-gcm:pass@not-a-hostport", "malformed host:port"},
		{"ss://!!!", "not base64"},
		{"ss://" + b64("nonsense"), "malformed legacy payload"},
		{"ss://:pass@1.2.3.4:8388", "missing method"},
		{"ss://aes-256-gcm:@1.2.3.4:8388", "missing password"},
		{"ss://aes-256-gcm:pass@1.2.3.4:99999", "invalid port"},
	}
	for _, tc := range cases {
		wantErr(t, tc.uri, tc.want)
	}
}

// ssrLink wraps a decoded SSR payload the way a panel does: unpadded base64url.
func ssrLink(payload string) string { return "ssr://" + encodeBase64(payload) }

// proxy.example.com:8388:auth_aes128_md5:aes-256-cfb:tls1.2_ticket_auth:pass
//
//	/?obfsparam=cdn.example.com&protoparam=123:abc&remarks=Tokyo
const ssrFullURI = "ssr://cHJveHkuZXhhbXBsZS5jb206ODM4ODphdXRoX2FlczEyOF9tZDU6YWVzLTI1Ni1jZmI6dGxzMS4yX3RpY2tldF9hdXRoOmNHRnpjdy8_b2Jmc3BhcmFtPVkyUnVMbVY0WVcxd2JHVXVZMjl0JnByb3RvcGFyYW09TVRJek9tRmlZdyZyZW1hcmtzPVZHOXJlVzg"

func TestParseSSR(t *testing.T) {
	s := mustParse(t, ssrFullURI)
	if s.Protocol != SSR || s.Host != "proxy.example.com" || s.Port != 8388 {
		t.Fatalf("got %+v", s)
	}
	if s.SSRProtocol != "auth_aes128_md5" || s.Method != "aes-256-cfb" || s.Obfs != "tls1.2_ticket_auth" {
		t.Errorf("protocol=%q method=%q obfs=%q", s.SSRProtocol, s.Method, s.Obfs)
	}
	if s.Password != "pass" || s.ObfsParam != "cdn.example.com" || s.SSRProtocolParam != "123:abc" {
		t.Errorf("password=%q obfsParam=%q protocolParam=%q", s.Password, s.ObfsParam, s.SSRProtocolParam)
	}
	if s.Name != "Tokyo" || s.Raw != ssrFullURI {
		t.Errorf("name=%q raw=%q", s.Name, s.Raw)
	}
}

func TestParseSSRRejections(t *testing.T) {
	pw := encodeBase64("pass")
	wantErr(t, ssrLink("proxy.example.com:8388:auth_aes128_md5:aes-256-cfb:tls1.2_ticket_auth:/?remarks="+encodeBase64("Tokyo")),
		"ShadowsocksR link has no password")
	for _, main := range []string{
		"h.example.com:443::aes-256-cfb:plain:" + pw + "/",
		"h.example.com:443:origin::plain:" + pw + "/",
		"h.example.com:443:origin:aes-256-cfb::" + pw + "/",
	} {
		wantErr(t, ssrLink(main), "ShadowsocksR link has no cipher, protocol or obfs")
	}
	wantErr(t, ssrLink("proxy.example.com:8388:origin:aes-256-cfb:plain:%%%/"), "ShadowsocksR link password is not valid base64")
	wantErr(t, "ssr://%%%", "ShadowsocksR link payload is not valid base64")
	wantErr(t, ssrLink("nocolons"), "ShadowsocksR link has a malformed payload")
	for _, main := range []string{
		":443:origin:aes-256-cfb:plain:" + pw + "/",
		"h.example:0:origin:aes-256-cfb:plain:" + pw + "/",
		"h.example:abc:origin:aes-256-cfb:plain:" + pw + "/",
		"h.example:99999:origin:aes-256-cfb:plain:" + pw + "/",
	} {
		wantErr(t, ssrLink(main), "ShadowsocksR link has an invalid host or port")
	}
	// A foreign scheme reaching this parser directly is refused.
	if _, err := parseSSR("vless://x@h:1"); err == nil || err.Error() != "not an ssr URI" {
		t.Errorf("foreign scheme: %v", err)
	}
}

// btoa('??>') is 'Pz8+', btoa('???') is 'Pz8/': the padding-free standard form
// keeps the slash, which must not be mistaken for the parameter separator.
func TestParseSSRStandardBase64PasswordWithSlash(t *testing.T) {
	s := mustParse(t, ssrLink("h.example.com:443:origin:aes-256-cfb:plain:Pz8//?remarks="+encodeBase64("Slash")))
	if s.Password != "???" || s.Name != "Slash" {
		t.Errorf("password=%q name=%q", s.Password, s.Name)
	}
}

func TestParseSSRIPv6AndDefaults(t *testing.T) {
	uri := ssrLink("[2001:db8::1]:8388:origin:aes-256-cfb:plain:" + encodeBase64("s3cret") + "/?remarks=" + encodeBase64("v6"))
	s := mustParse(t, uri)
	if s.Host != "2001:db8::1" || s.Port != 8388 || s.SSRProtocol != "origin" || s.Method != "aes-256-cfb" ||
		s.Obfs != "plain" || s.Password != "s3cret" || s.Name != "v6" {
		t.Errorf("got %+v", s)
	}
	if s.ObfsParam != "" || s.SSRProtocolParam != "" {
		t.Errorf("params present: %q/%q", s.ObfsParam, s.SSRProtocolParam)
	}
	// Remarks absent: the name falls back to host:port; a trailing slash is optional,
	// and undecodable parameters are ignored rather than failing the entry.
	bare := mustParse(t, ssrLink("1.2.3.4:443:origin:aes-256-cfb:plain:"+encodeBase64("pw")))
	if bare.Name != "1.2.3.4:443" || bare.ObfsParam != "" || bare.SSRProtocolParam != "" {
		t.Errorf("bare: %+v", bare)
	}
	bad := mustParse(t, ssrLink("1.2.3.4:443:origin:aes-256-cfb:plain:"+encodeBase64("pw")+"/?remarks=%%%&obfsparam=%%%&protoparam=%%%"))
	if bad.Name != "1.2.3.4:443" || bad.ObfsParam != "" || bad.SSRProtocolParam != "" {
		t.Errorf("bad params: %+v", bad)
	}
}

func TestParseHysteria2(t *testing.T) {
	s := mustParse(t, "hy2://p%40ss@h.example:443?obfs=salamander&obfs-password=abc&sni=x.com&insecure=1&up=100&down=200#HY2")
	if s.Protocol != Hysteria2 || s.Password != "p@ss" {
		t.Fatalf("got %+v", s)
	}
	if s.Obfs != "salamander" || s.ObfsPassword != "abc" {
		t.Errorf("obfs=%q password=%q", s.Obfs, s.ObfsPassword)
	}
	if s.UpMbps != 100 || s.DownMbps != 200 {
		t.Errorf("up=%d down=%d", s.UpMbps, s.DownMbps)
	}
	if !s.Security.AllowInsecure || s.Security.ServerName != "x.com" {
		t.Errorf("security = %+v", s.Security)
	}
	// Raw keeps the alias the user pasted rather than the rewritten scheme.
	if s.Raw[:6] != "hy2://" {
		t.Errorf("raw = %q, want the original scheme", s.Raw)
	}
}

func TestParseHysteria2PasswordWithColon(t *testing.T) {
	// A colon in the password reads as userinfo's separator; both halves are
	// the secret.
	s := mustParse(t, "hysteria2://user:pass@h.example:443")
	if s.Password != "user:pass" {
		t.Errorf("password = %q", s.Password)
	}
}

func TestParseHysteria2ObfsNeedsBoth(t *testing.T) {
	// Half of salamander configured is a tunnel that never connects.
	s := mustParse(t, "hy2://pw@h.example:443?obfs=salamander")
	if s.Obfs != "" || s.ObfsPassword != "" {
		t.Errorf("obfs kept without a password: %q/%q", s.Obfs, s.ObfsPassword)
	}
	s = mustParse(t, "hy2://pw@h.example:443?obfs=other&obfs-password=abc")
	if s.Obfs != "" {
		t.Errorf("unknown obfs kept: %q", s.Obfs)
	}
	wantErr(t, "hy2://h.example:443", "missing password")
	wantErr(t, "hysteria2://h.example", "missing port")
}

func TestParseHysteria(t *testing.T) {
	s := mustParse(t, "hysteria://h.example:443?auth=secret&peer=p.example&obfs=xyz&upmbps=50&downmbps=100&insecure=true#HY")
	if s.AuthPayload != "secret" || s.Obfs != "xyz" {
		t.Fatalf("got %+v", s)
	}
	if s.UpMbps != 50 || s.DownMbps != 100 {
		t.Errorf("up=%d down=%d", s.UpMbps, s.DownMbps)
	}
	if s.Security.ServerName != "p.example" || !s.Security.AllowInsecure {
		t.Errorf("security = %+v", s.Security)
	}
	// hysteria 1 has no required credential in the URI: auth can be absent.
	if _, err := ParseURI("hysteria://h.example:443"); err != nil {
		t.Errorf("bare hysteria: %v", err)
	}
}

func TestParseTUIC(t *testing.T) {
	s := mustParse(t, "tuic://uuid-1:pw@t.example:443?sni=t.example&alpn=h3&congestion_control=bbr&udp_relay_mode=quic&allow_insecure=1#TUIC")
	if s.UUID != "uuid-1" || s.Password != "pw" {
		t.Fatalf("got %+v", s)
	}
	if s.CongestionControl != "bbr" || s.UDPRelayMode != "quic" {
		t.Errorf("cc=%q mode=%q", s.CongestionControl, s.UDPRelayMode)
	}
	if !s.Security.AllowInsecure {
		t.Error("allow_insecure was not honoured")
	}
	// An unknown relay mode is dropped, not passed through to the core.
	s = mustParse(t, "tuic://uuid-1:pw@t.example:443?udp_relay_mode=nonsense")
	if s.UDPRelayMode != "" {
		t.Errorf("udpRelayMode = %q", s.UDPRelayMode)
	}
	wantErr(t, "tuic://t.example:443", "missing uuid")
	wantErr(t, "tuic://uuid-1@t.example:443", "missing password")
}

func TestParseWireGuard(t *testing.T) {
	s := mustParse(t, "wg://cHJpdg%3D%3D@wg.example:51820?publickey=cHVi&address=10.0.0.2%2F32,fd00::2%2F128&mtu=1420&reserved=1,2,3&psk=cHNr#WG")
	if s.PrivateKey != "cHJpdg==" || s.PeerPublicKey != "cHVi" || s.PreSharedKey != "cHNr" {
		t.Fatalf("keys: %+v", s)
	}
	if !reflect.DeepEqual(s.LocalAddress, []string{"10.0.0.2/32", "fd00::2/128"}) {
		t.Errorf("localAddress = %v", s.LocalAddress)
	}
	if s.MTU != 1420 || !reflect.DeepEqual(s.Reserved, []int{1, 2, 3}) {
		t.Errorf("mtu=%d reserved=%v", s.MTU, s.Reserved)
	}
	// Junk in the reserved triplet is skipped rather than failing the entry.
	s = mustParse(t, "wireguard://k@wg.example:51820?publickey=p&address=10.0.0.2%2F32&reserved=1,x,3")
	if !reflect.DeepEqual(s.Reserved, []int{1, 3}) {
		t.Errorf("reserved = %v", s.Reserved)
	}
}

func TestParseWireGuardRejections(t *testing.T) {
	wantErr(t, "wg://wg.example:51820?publickey=p&address=10.0.0.2%2F32", "missing private key")
	wantErr(t, "wg://k@wg.example:51820?address=10.0.0.2%2F32", "missing peer publickey")
	// Without a local address the tunnel interface has no address to take.
	wantErr(t, "wg://k@wg.example:51820?publickey=p", "missing local address")
}

func TestParseWireGuardAmnezia(t *testing.T) {
	s := mustParse(t, "wireguard://pk@1.2.3.4:51820?publickey=p&address=10.0.0.2%2F32&jc=4&jmin=40&jmax=70&s1=0&h1=1&h2=100-200&i1=%3Cb%200xdeadbeef%3E&itime=30")
	if s.Amnezia == nil {
		t.Fatal("no amnezia")
	}
	data, err := json.Marshal(s.Amnezia)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"jc": float64(4), "jmin": float64(40), "jmax": float64(70), "s1": float64(0),
		"h1": "1", "h2": "100-200", "i1": "<b 0xdeadbeef>", "itime": float64(30),
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("amnezia = %v, want %v", got, want)
	}
	// A plain link stays plain, and unusable values do not create an object.
	if plain := mustParse(t, "wireguard://pk@1.2.3.4:51820?publickey=p&address=10.0.0.2%2F32"); plain.Amnezia != nil {
		t.Errorf("plain link has amnezia: %+v", plain.Amnezia)
	}
	junk := mustParse(t, "wireguard://pk@1.2.3.4:51820?publickey=p&address=10.0.0.2%2F32&jc=fast&h1=")
	if junk.Amnezia != nil {
		t.Errorf("junk amnezia kept: %+v", junk.Amnezia)
	}
	// The helper map readers tolerate a number where a string key expects one.
	if a := parseAmneziaMap(map[string]any{"H1": 1, "h2": "100-200"}); a == nil || *a.H1 != "1" || *a.H2 != "100-200" {
		t.Errorf("parseAmneziaMap mixed values = %+v", a)
	}
}

func TestParseAnyTLSAndShadowTLS(t *testing.T) {
	s := mustParse(t, "anytls://pw@a.example:443?sni=a.example&insecure=1#A")
	if s.Protocol != AnyTLS || s.Password != "pw" || !s.Security.AllowInsecure {
		t.Fatalf("anytls: %+v", s)
	}
	wantErr(t, "anytls://a.example:443", "missing password")

	st := mustParse(t, "shadowtls://pw@s.example:443?version=2&sni=s.example#S")
	if st.Version != 2 || st.Security.ServerName != "s.example" {
		t.Fatalf("shadowtls: %+v", st)
	}
	// An absent or out-of-range version means the current one.
	for _, uri := range []string{
		"shadowtls://pw@s.example:443",
		"shadowtls://pw@s.example:443?version=9",
		"shadowtls://pw@s.example:443?version=abc",
	} {
		if got := mustParse(t, uri).Version; got != 3 {
			t.Errorf("%s -> version %d, want 3", uri, got)
		}
	}
	wantErr(t, "shadowtls://s.example:443", "missing password")
}

func TestParseSSH(t *testing.T) {
	s := mustParse(t, "ssh://root:pw@s.example:22?private_key=KEY#SSH")
	if s.User != "root" || s.Password != "pw" || s.PrivateKey != "KEY" {
		t.Fatalf("got %+v", s)
	}
	wantErr(t, "ssh://s.example:22", "missing user")
}

func TestParseSOCKS(t *testing.T) {
	cases := map[string]string{
		"socks://h:1080":   "5",
		"socks5://h:1080":  "5",
		"socks4://h:1080":  "4",
		"socks4a://h:1080": "4a",
	}
	for uri, want := range cases {
		s := mustParse(t, uri)
		if s.SocksVersion != want {
			t.Errorf("%s -> version %q, want %q", uri, s.SocksVersion, want)
		}
		if s.Protocol != SOCKS {
			t.Errorf("%s -> protocol %q", uri, s.Protocol)
		}
	}
	s := mustParse(t, "socks5://u:p@h:1080#S")
	if s.User != "u" || s.Password != "p" {
		t.Errorf("credentials: %+v", s)
	}
	// Raw keeps the version the user pasted; the rewrite is only so one parser
	// body can serve every spelling.
	if s.Raw[:9] != "socks5://" {
		t.Errorf("raw = %q", s.Raw)
	}
}

func TestParseHTTP(t *testing.T) {
	plain := mustParse(t, "http://u:p@proxy.example:8080#P")
	if plain.Security != nil {
		t.Errorf("plain http has a security layer: %+v", plain.Security)
	}
	if plain.User != "u" || plain.Password != "p" {
		t.Errorf("credentials: %+v", plain)
	}
	secure := mustParse(t, "https://proxy.example:8443")
	if secure.Security == nil || secure.Security.Kind != SecurityTLS {
		t.Errorf("https has no TLS: %+v", secure.Security)
	}
	if secure.Raw[:8] != "https://" {
		t.Errorf("raw = %q", secure.Raw)
	}
}

// A scheme that reaches a parser it does not belong to is a programming error,
// not user input; the parsers still refuse rather than mangling it.
func TestParsersRejectForeignSchemes(t *testing.T) {
	cases := []struct {
		fn   Parser
		want string
	}{
		{parseVMess, "not a vmess URI"},
		{parseShadowsocks, "not a ss URI"},
		{parseSSR, "not an ssr URI"},
		{parseHysteria2, "not a hysteria2 URI"},
		{parseWireGuard, "not a wireguard URI"},
		{parseSOCKS, "not a socks URI"},
		{parseHTTP, "not an http URI"},
		{parseVLESS, "not a vless URI"},
		{parseTrojan, "not a trojan URI"},
		{parseHysteria, "not a hysteria URI"},
		{parseTUIC, "not a tuic URI"},
		{parseAnyTLS, "not a anytls URI"},
		{parseShadowTLS, "not a shadowtls URI"},
		{parseSSH, "not a ssh URI"},
	}
	for _, tc := range cases {
		if _, err := tc.fn("nope://h:1"); err == nil || err.Error() != tc.want {
			t.Errorf("got %v, want %q", err, tc.want)
		}
	}
}

func TestRewriteSchemeLeavesShortInputAlone(t *testing.T) {
	if got := rewriteScheme("wg", "wg", "wireguard"); got != "wg" {
		t.Errorf("got %q", got)
	}
}

// v2rayN links in the wild sometimes carry a trailing query or fragment after
// the base64 blob; it is not part of the payload.
func TestParseVMessV2rayNTrailingParts(t *testing.T) {
	s := mustParse(t, "vmess://"+b64(`{"ps":"Named","add":"1.2.3.4","port":443,"id":"abc"}`)+"?allowInsecure=1#ignored")
	if s.Name != "Named" || s.Host != "1.2.3.4" {
		t.Errorf("got %+v", s)
	}
}
