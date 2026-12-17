package domain

import (
	"strings"
	"testing"
)

// rewriteCorpus is one link per shape the rewriter has to handle.
var rewriteCorpus = []string{
	"vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=ws&path=%2Fws&security=tls&sni=nl.example&weird=keepme#Amsterdam",
	"trojan://hunter2@de.example:443?sni=de.example#Frankfurt",
	"ss://aes-256-gcm:pw@1.2.3.4:8388#NYC",
	"ss://YWVzLTI1Ni1nY206cHc@1.2.3.4:8388#NYC",
	"hysteria2://pw@h2.example:443?obfs=salamander&obfs-password=x#HY2",
	"tuic://d342d11e-d424-4583-b36e-524ab1f0afa4:pw@tuic.example:443?congestion_control=bbr#TUIC",
	"anytls://pw@any.example:443?sni=any.example#AnyTLS",
	"shadowtls://pw@stls.example:443?version=3&sni=stls.example#STLS",
	"ssh://root@ssh.example:22#SSH",
	"ssh://root:pw@ssh.example:22?private_key=cHJpdmtleQ&type=ws#SSH-key",
	"socks5://user:pw@socks.example:1080#SOCKS",
	"http://user:pw@proxy.example:8080#HTTP",
	"vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@vm.example:443?type=ws&scy=auto#VMess",
	"vless://d342d11e-d424-4583-b36e-524ab1f0afa4@q.example:443?type=quic&security=tls&sni=q.example&alpn=h3#QUIC",
	"trojan://hunter2@q.example:443?type=quic&sni=q.example#TrojanQUIC",
	"vless://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:443?type=kcp&seed=s1&headerType=wechat-video#KCP",
	"vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:443?type=mkcp&headerType=dns&host=d.example.com&scy=auto#KCPDNS",
	"wireguard://cHJpdmF0ZWtleQ@wg.example:51820?publickey=cGVlcmtleQ&address=10.0.0.2%2F32&mtu=1420#WG",
}

// The rewriter's whole contract: a link rewritten from a server it has not
// changed parses back to that same server. Anything it drops or garbles shows
// up here as a field that no longer matches.
func TestRewriteRoundTrips(t *testing.T) {
	for _, raw := range rewriteCorpus {
		before, err := ParseURI(raw)
		if err != nil {
			t.Fatalf("%s: the fixture does not parse: %v", raw, err)
		}
		out, ok := RewriteURI(raw, before)
		if !ok {
			t.Errorf("%s: refused to rewrite", raw)
			continue
		}
		after, err := ParseURI(out)
		if err != nil {
			t.Errorf("%s: the rewrite does not parse: %v\n  %s", raw, err, out)
			continue
		}
		if diff := serverDiff(before, after); diff != "" {
			t.Errorf("%s\n  rewrote to %s\n  %s", raw, out, diff)
		}
	}
}

// An edit lands in the link, and the query the panel sent survives it.
func TestRewriteAppliesAnEdit(t *testing.T) {
	raw := rewriteCorpus[0]
	s, err := ParseURI(raw)
	if err != nil {
		t.Fatal(err)
	}
	s.Host, s.Port, s.Name = "moved.example", 8443, "my nl box"
	s.UUID = "11111111-2222-3333-4444-555555555555"
	out, ok := RewriteURI(raw, s)
	if !ok {
		t.Fatal("refused")
	}
	after, err := ParseURI(out)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if after.Host != "moved.example" || after.Port != 8443 || after.Name != "my nl box" || after.UUID != s.UUID {
		t.Errorf("the edit did not land: %+v", after)
	}
	// A query token noctis does not read is still there.
	if !strings.Contains(out, "weird=keepme") {
		t.Errorf("an unread query token was dropped: %s", out)
	}
	if after.Transport == nil || after.Transport.Path != "/ws" {
		t.Errorf("the transport was lost: %+v", after.Transport)
	}
}

// The spelling the panel used is the spelling written back: a client that only
// reads one form is not handed the other because noctis edited a port.
func TestRewriteKeepsTheLinkSpelling(t *testing.T) {
	plain := "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC"
	encoded := "ss://YWVzLTI1Ni1nY206cHc@1.2.3.4:8388#NYC"
	legacy := "ss://" + encodeBase64("aes-256-gcm:pw@1.2.3.4:8388") + "#NYC"
	for _, c := range []struct{ raw, wantSubstring string }{
		{plain, "aes-256-gcm:pw@"},
		{encoded, "@1.2.3.4:8388"},
		{legacy, "ss://"},
	} {
		s, err := ParseURI(c.raw)
		if err != nil {
			t.Fatalf("%s: %v", c.raw, err)
		}
		out, ok := RewriteURI(c.raw, s)
		if !ok {
			t.Fatalf("%s: refused", c.raw)
		}
		if !strings.Contains(out, c.wantSubstring) {
			t.Errorf("%s rewrote to %s, wanted %q in it", c.raw, out, c.wantSubstring)
		}
		back, err := ParseURI(out)
		if err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		if back.Method != s.Method || back.Password != s.Password {
			t.Errorf("%s: credentials changed: %q:%q", out, back.Method, back.Password)
		}
	}
	// The encoded userinfo stays encoded rather than becoming plain text.
	s, _ := ParseURI(encoded)
	out, _ := RewriteURI(encoded, s)
	if strings.Contains(out, "aes-256-gcm:pw@") {
		t.Errorf("a base64 link was rewritten in the clear: %s", out)
	}
	// The legacy whole-payload form stays whole.
	s, _ = ParseURI(legacy)
	out, _ = RewriteURI(legacy, s)
	if strings.Contains(out, "@") {
		t.Errorf("the legacy form grew an @: %s", out)
	}
}

// The v2rayN object keeps every key the panel put in it, including ones noctis
// does not read, and the port keeps the type it arrived as.
func TestRewriteVMessJSON(t *testing.T) {
	raw := "vmess://" + encodeBase64(`{"v":"2","ps":"Tokyo","add":"jp.example","port":"443","id":"d342d11e-d424-4583-b36e-524ab1f0afa4","aid":"0","net":"ws","path":"/x","tls":"tls","mystery":"keep"}`)
	s, err := ParseURI(raw)
	if err != nil {
		t.Fatalf("%v", err)
	}
	s.Host, s.Port, s.Name = "moved.example", 8443, "Moved"
	out, ok := RewriteURI(raw, s)
	if !ok {
		t.Fatal("refused")
	}
	body := strings.TrimPrefix(out, "vmess://")
	decoded, ok := TryDecodeBase64(body)
	if !ok {
		t.Fatalf("the rewrite is not base64: %s", out)
	}
	for _, want := range []string{`"mystery":"keep"`, `"add":"moved.example"`, `"ps":"Moved"`, `"port":"8443"`} {
		if !strings.Contains(decoded, want) {
			t.Errorf("missing %s in %s", want, decoded)
		}
	}
	after, err := ParseURI(out)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if after.Host != "moved.example" || after.Port != 8443 || after.Name != "Moved" {
		t.Errorf("the edit did not land: %+v", after)
	}
	// A numeric port stays numeric.
	numeric := "vmess://" + encodeBase64(`{"ps":"T","add":"a.example","port":443,"id":"d342d11e-d424-4583-b36e-524ab1f0afa4","net":"tcp"}`)
	ns, err := ParseURI(numeric)
	if err != nil {
		t.Fatal(err)
	}
	nOut, _ := RewriteURI(numeric, ns)
	nDecoded, _ := TryDecodeBase64(strings.TrimPrefix(nOut, "vmess://"))
	if !strings.Contains(nDecoded, `"port":443`) {
		t.Errorf("a numeric port was quoted: %s", nDecoded)
	}
}

// What it refuses, and why refusing is the right answer.
func TestRewriteRefusals(t *testing.T) {
	s, err := ParseURI(rewriteCorpus[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := RewriteURI("", s); ok {
		t.Error("an empty link was rewritten")
	}
	if _, ok := RewriteURI("vless://x@h:1", nil); ok {
		t.Error("a nil server was rewritten")
	}
	if _, ok := RewriteURI("no-scheme-here", s); ok {
		t.Error("a link with no scheme was rewritten")
	}
	// A protocol with no credential at all.
	bare := &Server{Protocol: VLESS, Host: "h", Port: 1}
	if _, ok := RewriteURI("vless://@h:1", bare); ok {
		t.Error("a vless server with no uuid was rewritten")
	}
	ss := &Server{Protocol: Shadowsocks, Host: "h", Port: 1}
	if _, ok := RewriteURI("ss://x@h:1", ss); ok {
		t.Error("a shadowsocks server with no method was rewritten")
	}
	if _, ok := RewriteURI("ss://", &Server{Protocol: Shadowsocks, Method: "m", Password: "p"}); ok {
		t.Error("an ss link with no body was rewritten")
	}
	// A vmess payload that is not base64 JSON.
	if _, ok := RewriteURI("vmess://not-base64!!", &Server{Protocol: VMess, UUID: "u", Host: "h", Port: 1}); ok {
		t.Error("an unreadable vmess payload was rewritten")
	}
	if _, ok := RewriteURI("vmess://"+encodeBase64("[1,2]"), &Server{Protocol: VMess, UUID: "u", Host: "h", Port: 1}); ok {
		t.Error("a vmess payload that is not an object was rewritten")
	}
	// An anonymous socks proxy has an empty userinfo, which is legitimate.
	anon := &Server{Protocol: SOCKS, Host: "h", Port: 1080, Name: "n"}
	out, ok := RewriteURI("socks5://h:1080", anon)
	if !ok || strings.Contains(out, "@") {
		t.Errorf("anonymous socks = %q (%v)", out, ok)
	}
	// An ss link with a query keeps it.
	ssq := "ss://aes-256-gcm:pw@1.2.3.4:8388?plugin=obfs-local%3Bobfs%3Dhttp#NYC"
	sq, err := ParseURI(ssq)
	if err != nil {
		t.Fatal(err)
	}
	if outq, ok := RewriteURI(ssq, sq); !ok || !strings.Contains(outq, "plugin=") {
		t.Errorf("the ss query was lost: %q (%v)", outq, ok)
	}
	// A wireguard link with no key to write is refused; one with a key is not.
	if _, ok := RewriteURI("wireguard://k@h:1", &Server{Protocol: WireGuard, Host: "h", Port: 1}); ok {
		t.Error("wireguard was rewritten without its key")
	}
	// A protocol the rewriter has no credential rule for is refused.
	if _, ok := credentialFor(&Server{Protocol: Protocol("made-up")}); ok {
		t.Error("an unknown protocol was given a credential")
	}
	// A vmess object with no uuid to write.
	if _, ok := RewriteURI("vmess://"+encodeBase64(`{"add":"a","port":1}`), &Server{Protocol: VMess, Host: "h", Port: 1}); ok {
		t.Error("a vmess server with no uuid was rewritten")
	}
	// afterScheme on a string that has none.
	if got := afterScheme("nothing-here"); got != "" {
		t.Errorf("afterScheme = %q", got)
	}
	// An IPv6 literal keeps its brackets.
	v6 := &Server{Protocol: VLESS, UUID: "u", Host: "2001:db8::1", Port: 443, Name: "v6"}
	out, ok = RewriteURI("vless://u@[2001:db8::1]:443", v6)
	if !ok || !strings.Contains(out, "[2001:db8::1]:443") {
		t.Errorf("ipv6 = %q", out)
	}
}

// serverDiff names the first field two servers disagree on, so a round-trip
// failure says what was lost rather than dumping two structs.
func serverDiff(a, b *Server) string {
	type field struct {
		name string
		a, b any
	}
	for _, f := range []field{
		{"protocol", a.Protocol, b.Protocol},
		{"name", a.Name, b.Name},
		{"host", a.Host, b.Host},
		{"port", a.Port, b.Port},
		{"uuid", a.UUID, b.UUID},
		{"password", a.Password, b.Password},
		{"user", a.User, b.User},
		{"privateKey", a.PrivateKey, b.PrivateKey},
		{"peerPublicKey", a.PeerPublicKey, b.PeerPublicKey},
		{"method", a.Method, b.Method},
		{"cipher", a.Cipher, b.Cipher},
		{"flow", a.Flow, b.Flow},
		{"encryption", a.Encryption, b.Encryption},
		{"alterID", a.AlterID, b.AlterID},
		{"socksVersion", a.SocksVersion, b.SocksVersion},
		{"version", a.Version, b.Version},
		{"plugin", a.Plugin, b.Plugin},
		{"pluginOpts", a.PluginOpts, b.PluginOpts},
		{"obfs", a.Obfs, b.Obfs},
		{"obfsPassword", a.ObfsPassword, b.ObfsPassword},
		{"congestionControl", a.CongestionControl, b.CongestionControl},
		{"udpRelayMode", a.UDPRelayMode, b.UDPRelayMode},
		{"fingerprint", a.Fingerprint, b.Fingerprint},
	} {
		if f.a != f.b {
			return "field " + f.name + ": " + toString(f.a) + " → " + toString(f.b)
		}
	}
	if (a.Transport == nil) != (b.Transport == nil) {
		return "transport presence changed"
	}
	if a.Transport != nil {
		if a.Transport.Kind != b.Transport.Kind || a.Transport.Path != b.Transport.Path ||
			a.Transport.ServiceName != b.Transport.ServiceName || a.Transport.Mode != b.Transport.Mode ||
			a.Transport.Seed != b.Transport.Seed || a.Transport.HeaderType != b.Transport.HeaderType ||
			a.Transport.Domain != b.Transport.Domain ||
			strings.Join(a.Transport.Host, ",") != strings.Join(b.Transport.Host, ",") {
			return "transport changed"
		}
	}
	if (a.Security == nil) != (b.Security == nil) {
		return "security presence changed"
	}
	if a.Security != nil && (a.Security.Kind != b.Security.Kind ||
		a.Security.ServerName != b.Security.ServerName ||
		a.Security.PublicKey != b.Security.PublicKey ||
		a.Security.AllowInsecure != b.Security.AllowInsecure) {
		return "security changed"
	}
	return ""
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case Protocol:
		return string(t)
	case int:
		return strings.TrimSpace(strings.Repeat(" ", 0)) + itoa(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	}
	return "?"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

// An edited ssh private key lands in the link. The key rides in the query rather
// than the userinfo, so the header-only rewrite would have left the old one
// there; this is the regression that proves it does not.
func TestRewriteSSHKeyEdit(t *testing.T) {
	raw := "ssh://root:pw@ssh.example:22?private_key=cHJpdmtleQ&type=ws#SSH"
	s, err := ParseURI(raw)
	if err != nil {
		t.Fatal(err)
	}
	if s.PrivateKey != "cHJpdmtleQ" {
		t.Fatalf("fixture key = %q", s.PrivateKey)
	}
	// Correct the key and the endpoint.
	s.PrivateKey = "bmV3a2V5"
	s.Host = "moved.example"
	out, ok := RewriteURI(raw, s)
	if !ok {
		t.Fatal("refused to rewrite an ssh link")
	}
	back, err := ParseURI(out)
	if err != nil {
		t.Fatalf("the rewrite does not parse: %v\n  %s", err, out)
	}
	if back.PrivateKey != "bmV3a2V5" {
		t.Errorf("the new key did not reach the link: %q\n  %s", back.PrivateKey, out)
	}
	if back.Host != "moved.example" {
		t.Errorf("host = %q", back.Host)
	}
	// The unrelated query parameter is carried through untouched.
	if !strings.Contains(out, "type=ws") {
		t.Errorf("the query was not carried: %s", out)
	}
}
