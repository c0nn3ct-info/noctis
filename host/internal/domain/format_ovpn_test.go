package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The test tables mirror extension/src/lib/subscription-formats/openvpn-conf.test.ts.

func ovpnPEM(kind, body string) string {
	return "-----BEGIN " + kind + "-----\n" + body + "\n-----END " + kind + "-----"
}

var (
	ovpnCA       = ovpnPEM("CERTIFICATE", "MIIBdummyCA")
	ovpnCert     = ovpnPEM("CERTIFICATE", "MIIBdummyCert")
	ovpnKey      = ovpnPEM("PRIVATE KEY", "MIIBdummyKey")
	ovpnTLSCrypt = ovpnPEM("OpenVPN Static key V1", "00112233445566778899aabbccddeeff")
)

const ovpnLogin = "<auth-user-pass>\nuser\npass\n</auth-user-pass>"

var ovpnSample = `client
dev tun
proto udp
remote vpn.example.com 1194
nobind
persist-key
remote-cert-tls server
cipher AES-256-GCM
auth SHA256
verb 3
auth-user-pass
<ca>
` + ovpnCA + `
</ca>
<tls-crypt>
` + ovpnTLSCrypt + `
</tls-crypt>
`

var ovpnSampleWithLogin = strings.Replace(ovpnSample, "auth-user-pass\n", ovpnLogin+"\n", 1)

// withLines is a minimal valid file with extra directives spliced in. It
// carries a login unless the extra lines bring their own auth-user-pass, so
// that only the reason a test is about shows up.
func withLines(extra ...string) string {
	login := ovpnLogin + "\n"
	for _, l := range extra {
		if strings.Contains(l, "auth-user-pass") {
			login = ""
		}
	}
	return "client\nremote vpn.example.com 1194 udp\n" + strings.Join(extra, "\n") + "\n" + login + "<ca>\n" + ovpnCA + "\n</ca>\n"
}

func mustOvpn(t *testing.T, text string) *Server {
	t.Helper()
	s, err := parseOpenVPNConf(text)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, text)
	}
	return s
}

// reasonsOf is what the payload chain stores: Identify derives it.
func reasonsOf(s *Server) []string {
	return openVPNReasons(s)
}

func wantReasons(t *testing.T, s *Server, want ...string) {
	t.Helper()
	if got := reasonsOf(s); !reflect.DeepEqual(got, append([]string(nil), want...)) && !(len(got) == 0 && len(want) == 0) {
		t.Errorf("reasons = %q, want %q", got, want)
	}
}

func TestIsOpenVPNConf(t *testing.T) {
	for _, text := range []string{ovpnSample, "REMOTE vpn.example.com\r\n<CA>\r\nx\r\n</CA>", "client\nremote vpn.example.com\nca ca.crt"} {
		if !isOpenVPNConf(text) {
			t.Errorf("not recognised: %q", text)
		}
	}
	for _, text := range []string{
		"<ca>\nx\n</ca>", "client\nremote vpn.example.com 1194", "vless://x@h:1", "",
		"# client\n; remote vpn.example.com\n# <ca>\n", "client\n# ca ca.crt\n",
	} {
		if isOpenVPNConf(text) {
			t.Errorf("recognised: %q", text)
		}
	}
}

func TestParseOpenVPNConfReadsTheProfile(t *testing.T) {
	s := mustOvpn(t, ovpnSample)
	if s.Protocol != OpenVPN || s.Name != "vpn.example.com:1194" || s.Host != "vpn.example.com" || s.Port != 1194 ||
		s.Proto != "udp" || s.Cipher != "AES-256-GCM" || s.Auth != "SHA256" || s.CA != ovpnCA || s.TLSCrypt != ovpnTLSCrypt ||
		!s.AskCredentials {
		t.Errorf("server = %+v", s)
	}
	// Nothing in the file carries the login yet, so the server says so.
	wantReasons(t, s, "the .ovpn asks for a login: enter the login and password in the server's settings")
	if s.Cert != "" || s.Key != "" || s.Username != "" {
		t.Errorf("server = %+v", s)
	}
}

func TestParseOpenVPNConfKeepsCertAndKeyBlocks(t *testing.T) {
	s := mustOvpn(t, "client\nremote vpn.example.com\n<ca>\n\n"+ovpnCA+"\n\n</ca>\n<cert>\n"+ovpnCert+"\n</cert>\n<key>\n"+ovpnKey+"\n</key>")
	if s.CA != ovpnCA || s.Cert != ovpnCert || s.Key != ovpnKey {
		t.Errorf("server = %+v", s)
	}
}

func TestParseOpenVPNConfRemoteAndPorts(t *testing.T) {
	ca := "\n<ca>\n" + ovpnCA + "\n</ca>"
	s := mustOvpn(t, "client\nremote a.example.com\nremote b.example.com 443 tcp"+ca)
	if s.Host != "a.example.com" || s.Port != 1194 || s.Proto != "udp" {
		t.Errorf("first remote: %+v", s)
	}
	base := func(remote string) *Server {
		return mustOvpn(t, "client\nport 4430\nproto tcp\n"+remote+ca)
	}
	if s := base("remote vpn.example.com"); s.Port != 4430 || s.Proto != "tcp" {
		t.Errorf("directives: %+v", s)
	}
	if s := base("remote vpn.example.com 443 udp"); s.Port != 443 || s.Proto != "udp" {
		t.Errorf("remote line beats them: %+v", s)
	}
	rport := func(remote string) int {
		return mustOvpn(t, "client\nrport 4431\n"+remote+ca).Port
	}
	if rport("remote vpn.example.com") != 4431 || rport("remote vpn.example.com 443") != 443 {
		t.Error("rport is the default port, below the remote line's")
	}
	if got := mustOvpn(t, "client\nport 4430\nrport 4431\nremote vpn.example.com"+ca).Port; got != 4430 {
		t.Errorf("port beats rport: %d", got)
	}
}

func TestParseOpenVPNConfProtoMapping(t *testing.T) {
	for given, want := range map[string]string{
		"udp": "udp", "udp4": "udp", "udp6": "udp", "tcp": "tcp", "tcp4": "tcp", "tcp6": "tcp", "tcp-client": "tcp",
	} {
		text := strings.Replace(withLines("proto "+given), "remote vpn.example.com 1194 udp", "remote vpn.example.com 1194", 1)
		if got := mustOvpn(t, text).Proto; got != want {
			t.Errorf("proto %s = %s, want %s", given, got, want)
		}
	}
}

func TestParseOpenVPNConfCaseAndComments(t *testing.T) {
	s := mustOvpn(t, "CLIENT\nREMOTE Vpn.Example.com 1195\nCipher aes-256-gcm\n<ca>\n"+ovpnCA+"\n</ca>")
	if s.Host != "Vpn.Example.com" || s.Port != 1195 || s.Cipher != "AES-256-GCM" {
		t.Errorf("server = %+v", s)
	}
	s = mustOvpn(t, "# remote bad.example.com 1\n; remote worse.example.com 2\nclient\nremote vpn.example.com 1194\n<ca>\n"+ovpnCA+"\n</ca>")
	if s.Host != "vpn.example.com" {
		t.Errorf("host = %q", s.Host)
	}
	if got := mustOvpn(t, "# Name = Office VPN\n"+ovpnSample).Name; got != "Office VPN" {
		t.Errorf("name = %q", got)
	}
}

func TestParseOpenVPNConfRejects(t *testing.T) {
	ca := "<ca>\n" + ovpnCA + "\n</ca>"
	for text, want := range map[string]string{
		"client\nca ca.crt":                                          "the .ovpn has no remote line",
		"client\nremote\n" + ca:                                      "the .ovpn has no remote line",
		"client\nremote vpn.example.com 99999\n" + ca:                "the .ovpn has an invalid port",
		"client\nremote vpn.example.com udp\n" + ca:                  "the .ovpn has an invalid port",
		"client\nremote vpn.example.com 99999999999999999999\n" + ca: "the .ovpn has an invalid port",
		"client\nremote vpn.example.com 0\n" + ca:                    "the .ovpn has an invalid port",
	} {
		if _, err := parseOpenVPNConf(text); err == nil || err.Error() != want {
			t.Errorf("%q: err = %v, want %q", text, err, want)
		}
	}
}

func TestOpenVPNCiphersAndDigests(t *testing.T) {
	cipher := func(lines ...string) string { return mustOvpn(t, withLines(lines...)).Cipher }
	if got := cipher("data-ciphers CHACHA20-POLY1305:AES-256-GCM"); got != "CHACHA20-POLY1305" {
		t.Errorf("first supported = %q", got)
	}
	if got := cipher("data-ciphers BF-CBC:aes-192-gcm:AES-256-GCM"); got != "AES-192-GCM" {
		t.Errorf("skips unknown = %q", got)
	}
	if got := cipher("cipher AES-128-CBC", "data-ciphers AES-256-GCM"); got != "AES-256-GCM" {
		t.Errorf("data-ciphers wins = %q", got)
	}
	s := mustOvpn(t, withLines("cipher AES-CBC", "auth SHA-1"))
	if s.Cipher != "AES-128-CBC" || s.Auth != "SHA1" {
		t.Errorf("normalised = %q %q", s.Cipher, s.Auth)
	}
	wantReasons(t, s)

	// An unknown name stays as written, and the reason quotes it.
	s = mustOvpn(t, withLines("cipher BF-CBC"))
	if s.Cipher != "BF-CBC" {
		t.Errorf("cipher = %q", s.Cipher)
	}
	wantReasons(t, s, "cipher BF-CBC is not supported by mihomo")
	s = mustOvpn(t, withLines("data-ciphers BF-CBC:DES-CBC"))
	wantReasons(t, s, "cipher BF-CBC is not supported by mihomo")
	s = mustOvpn(t, withLines("auth WHIRLPOOL"))
	if s.Auth != "WHIRLPOOL" {
		t.Errorf("auth = %q", s.Auth)
	}
	wantReasons(t, s, "auth WHIRLPOOL is not supported by mihomo")
	for _, a := range []string{"MD5", "SHA1", "SHA256", "SHA384", "SHA512"} {
		wantReasons(t, mustOvpn(t, withLines("auth "+a)))
	}
}

func TestOpenVPNNumbersAndCompression(t *testing.T) {
	s := mustOvpn(t, withLines("comp-lzo", "tun-mtu 1400", "ping 10", "ping-restart 60"))
	if s.CompLZO != "yes" || s.MTU != 1400 || s.Ping != 10 || s.PingRestart != 60 {
		t.Errorf("server = %+v", s)
	}
	for line, want := range map[string]string{"comp-lzo yes": "yes", "comp-lzo adaptive": "adaptive", "comp-lzo no": "", "compress lzo": "yes", "compress LZO": "yes"} {
		if got := mustOvpn(t, withLines(line)).CompLZO; got != want {
			t.Errorf("%s -> %q, want %q", line, got, want)
		}
	}
	wantReasons(t, mustOvpn(t, withLines("compress lzo")))
	wantReasons(t, mustOvpn(t, withLines("comp-lzo no")))
	s = mustOvpn(t, withLines("tun-mtu abc", "ping 0", "ping-restart -5"))
	if s.MTU != 0 || s.Ping != 0 || s.PingRestart != 0 {
		t.Errorf("not positive integers kept: %+v", s)
	}
}

func TestOvpnPositiveIntReadsLikeNumber(t *testing.T) {
	for raw, want := range map[string]int{"1400": 1400, "1e3": 1000, "+5": 5, "5.": 5, "0x10": 16, "0b11": 3, "0o7": 7,
		"0": 0, "-5": 0, "1.5": 0, "abc": 0, "": 0, "1_0": 0, "inf": 0, "NaN": 0, "0x": 0, "0xZZ": 0, "99999999999": 0, ".5": 0} {
		if got := ovpnPositiveInt(raw, true); got != want {
			t.Errorf("%q = %d, want %d", raw, got, want)
		}
	}
	if ovpnPositiveInt("5", false) != 0 {
		t.Error("an absent argument is not a number")
	}
}

func TestOpenVPNCommentedBlocksAreIgnored(t *testing.T) {
	s := mustOvpn(t, withLines("# <tls-auth>", "# -----BEGIN OpenVPN Static key V1-----", "# </tls-auth>", "; <tls-crypt-v2>", "; </tls-crypt-v2>"))
	if len(s.Unrunnable) != 0 {
		t.Errorf("unrunnable = %q", s.Unrunnable)
	}
	wantReasons(t, s)
	s = mustOvpn(t, "# Name = Office\n"+withLines("# <tls-auth>"))
	if s.Name != "Office" || s.CA != ovpnCA {
		t.Errorf("server = %+v", s)
	}
}

func TestOpenVPNDevTypeTap(t *testing.T) {
	s := mustOvpn(t, withLines("dev-type tap"))
	if !reflect.DeepEqual(s.Unrunnable, []string{"dev-type tap"}) {
		t.Errorf("unrunnable = %q", s.Unrunnable)
	}
	wantReasons(t, s, "dev tap is not supported; mihomo runs only dev tun")
	for _, l := range []string{"dev-type tun", "dev-type", "dev tun0", "dev"} {
		wantReasons(t, mustOvpn(t, withLines(l)))
	}
	wantReasons(t, mustOvpn(t, withLines("dev tap")), "dev tap is not supported; mihomo runs only dev tun")
}

func TestOpenVPNCompressForms(t *testing.T) {
	for line, arg := range map[string]string{"compress": "stub", "compress stub": "stub", "compress stub-v2": "stub-v2", "compress lz4": "lz4", "compress lz4-v2": "lz4-v2"} {
		s := mustOvpn(t, withLines(line))
		if !reflect.DeepEqual(s.Unrunnable, []string{line}) {
			t.Errorf("%s: unrunnable = %q", line, s.Unrunnable)
		}
		want := "compress " + arg + " is not supported; mihomo supports only lzo"
		wantReasons(t, s, want)
		again := mustOvpn(t, serializeOpenVPN(s))
		wantReasons(t, again, want)
	}
}

func TestOpenVPNCRLFBodiesAreStoredWithLF(t *testing.T) {
	text := strings.ReplaceAll(withLines("<tls-crypt>", ovpnTLSCrypt, "</tls-crypt>"), "\n", "\r\n")
	s := mustOvpn(t, text)
	if s.CA != ovpnCA || s.TLSCrypt != ovpnTLSCrypt || strings.Contains(s.CA, "\r") {
		t.Errorf("server = %q %q", s.CA, s.TLSCrypt)
	}
}

func TestOpenVPNCredentials(t *testing.T) {
	if s := mustOvpn(t, withLines("auth-user-pass")); !s.AskCredentials || s.Username != "" {
		t.Errorf("bare auth-user-pass: %+v", s)
	}
	if s := mustOvpn(t, withLines("auth-user-pass creds.txt")); !s.AskCredentials {
		t.Errorf("auth-user-pass file: %+v", s)
	}
	s := mustOvpn(t, withLines("auth-user-pass", "<auth-user-pass>", "user", "pass", "</auth-user-pass>"))
	if s.Username != "user" || s.Password != "pass" || s.AskCredentials {
		t.Errorf("inline block: %+v", s)
	}
	s = mustOvpn(t, withLines("<auth-user-pass>", "user", "</auth-user-pass>"))
	if s.Username != "user" || s.Password != "" || s.AskCredentials {
		t.Errorf("user only: %+v", s)
	}
	if s := mustOvpn(t, strings.Replace(withLines(), ovpnLogin+"\n", "", 1)); s.AskCredentials {
		t.Errorf("no auth-user-pass at all asks: %+v", s)
	}
	// An empty block carries nothing and asks for nothing.
	s = mustOvpn(t, withLines("<auth-user-pass>", "</auth-user-pass>"))
	if s.AskCredentials || s.Username != "" {
		t.Errorf("empty block: %+v", s)
	}
	wantReasons(t, s, ovpnNoAuthReason)
}

func TestOpenVPNWhatMihomoCannotRun(t *testing.T) {
	const tlsAuth = "tls-auth is not supported; mihomo reads only tls-crypt"
	const v2 = "tls-crypt-v2 is not supported; mihomo reads only tls-crypt"
	login := ovpnLogin
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"tls-auth line", withLines("tls-auth ta.key 1"), []string{tlsAuth}},
		{"tls-auth block", withLines("<tls-auth>", "x", "</tls-auth>"), []string{tlsAuth}},
		{"tls-crypt-v2 line", withLines("tls-crypt-v2 v2.key"), []string{v2}},
		{"tls-crypt-v2 block", withLines("<tls-crypt-v2>", "x", "</tls-crypt-v2>"), []string{v2}},
		{"dev tap", withLines("dev tap"), []string{"dev tap is not supported; mihomo runs only dev tun"}},
		{"ca file", "client\nremote vpn.example.com\nca ca.crt\n" + login, []string{ovpnInlineOnly}},
		{"all files", "client\nremote vpn.example.com\nca ca.crt\ncert c.crt\nkey c.key\n" + login, []string{ovpnInlineOnly}},
		{"cert file", withLines("cert c.crt"), []string{ovpnInlineOnly}},
		{"key file", withLines("key c.key"), []string{ovpnInlineOnly}},
		{"tls-crypt file", withLines("tls-crypt tc.key"), []string{ovpnInlineOnly}},
		{"http-proxy", withLines("http-proxy proxy.example.com 8080"), []string{"connecting through http-proxy is not supported"}},
		{"socks-proxy", withLines("socks-proxy proxy.example.com 1080"), []string{"connecting through socks-proxy is not supported"}},
		{"no CA", "client\nremote vpn.example.com 1194\n" + login, []string{"the .ovpn has no CA certificate"}},
		{"several", withLines("tls-auth ta.key", "dev tap", "cipher BF-CBC"), []string{
			"cipher BF-CBC is not supported by mihomo", tlsAuth, "dev tap is not supported; mihomo runs only dev tun"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := mustOvpn(t, tc.text)
			wantReasons(t, s, tc.want...)
			if len(SupportedBy(Identify(s))) != 0 {
				t.Error("a profile mihomo cannot run is supported by a core")
			}
		})
	}
	s := mustOvpn(t, withLines("tls-auth ta.key", "dev tap", "cipher BF-CBC"))
	if !reflect.DeepEqual(s.Unrunnable, []string{"tls-auth ta.key", "dev tap"}) {
		t.Errorf("unrunnable = %q", s.Unrunnable)
	}
}

// Every reason survives a re-read of the saved file and a rename: the reasons
// are computed from the fields alone.
func TestOpenVPNReasonsSurviveReread(t *testing.T) {
	files := map[string]struct {
		text       string
		unrunnable []string
	}{
		"tls-auth line":  {withLines("tls-auth ta.key 1"), []string{"tls-auth ta.key 1"}},
		"tls-auth block": {withLines("<tls-auth>", ovpnPEM("OpenVPN Static key V1", "aabbccdd"), "</tls-auth>"), []string{"<tls-auth>\n" + ovpnPEM("OpenVPN Static key V1", "aabbccdd") + "\n</tls-auth>"}},
		"tls-crypt-v2":   {withLines("<tls-crypt-v2>", "x", "</tls-crypt-v2>"), []string{"<tls-crypt-v2>\nx\n</tls-crypt-v2>"}},
		"dev tap":        {withLines("dev tap"), []string{"dev tap"}},
		"ca file":        {"client\nremote vpn.example.com 1194\nca ca.crt\n", []string{"ca ca.crt"}},
		"cert and key":   {withLines("cert c.crt", "key c.key"), []string{"cert c.crt", "key c.key"}},
		"cipher":         {withLines("cipher BF-CBC"), nil},
		"auth":           {withLines("auth WHIRLPOOL"), nil},
		"http-proxy":     {withLines("http-proxy p.example.com 8080"), []string{"http-proxy p.example.com 8080"}},
		"no CA at all":   {"client\nremote vpn.example.com 1194\n", nil},
	}
	for name, tc := range files {
		t.Run(name, func(t *testing.T) {
			parsed := mustOvpn(t, tc.text)
			if len(reasonsOf(parsed)) == 0 {
				t.Fatal("no reasons")
			}
			if !reflect.DeepEqual(parsed.Unrunnable, tc.unrunnable) {
				t.Errorf("unrunnable = %q, want %q", parsed.Unrunnable, tc.unrunnable)
			}
			out := serializeOpenVPN(parsed)
			again := mustOvpn(t, out)
			if !reflect.DeepEqual(reasonsOf(again), reasonsOf(parsed)) || !reflect.DeepEqual(again.Unrunnable, parsed.Unrunnable) || serializeOpenVPN(again) != out {
				t.Errorf("re-read differs:\n%s", out)
			}
			renamed := *parsed
			renamed.Name = "renamed"
			if !reflect.DeepEqual(reasonsOf(&renamed), reasonsOf(parsed)) {
				t.Error("a rename changed the reasons")
			}
			if got := Identify(parsed).Unsupported; !reflect.DeepEqual(got, reasonsOf(parsed)) {
				t.Errorf("Unsupported = %q", got)
			}
		})
	}

	s := mustOvpn(t, withLines("dev tap", "http-proxy p.example.com 8080", "tls-auth ta.key"))
	out := serializeOpenVPN(s)
	if !reflect.DeepEqual(s.Unrunnable, []string{"dev tap", "http-proxy p.example.com 8080", "tls-auth ta.key"}) ||
		strings.Index(out, "dev tap") > strings.Index(out, "<ca>") || strings.Index(out, "tls-auth ta.key") > strings.Index(out, "<ca>") {
		t.Errorf("order: %q\n%s", s.Unrunnable, out)
	}
	s = mustOvpn(t, withLines("tls-auth a.key", "<tls-crypt-v2>", "x", "</tls-crypt-v2>", "dev tap"))
	if !reflect.DeepEqual(s.Unrunnable, []string{"tls-auth a.key", "<tls-crypt-v2>\nx\n</tls-crypt-v2>", "dev tap"}) {
		t.Errorf("a block and a line keep file order: %q", s.Unrunnable)
	}
}

func TestOpenVPNCleanServerHasNoReasons(t *testing.T) {
	s := Identify(mustOvpn(t, ovpnSampleWithLogin))
	if s.Unrunnable != nil || s.Unsupported != nil {
		t.Errorf("unrunnable = %q, unsupported = %q", s.Unrunnable, s.Unsupported)
	}
	if got := SupportedBy(s); !reflect.DeepEqual(got, []Core{CoreMihomo}) {
		t.Errorf("supported by %v, want [mihomo]", got)
	}
	// Named cores: mihomo can, sing-box and xray have no outbound for it.
	if got := UnsupportedReasons(s, CoreMihomo); got != nil {
		t.Errorf("mihomo: %q", got)
	}
	if got := UnsupportedReasons(s, CoreSingBox); got != nil {
		t.Errorf("sing-box: %q", got)
	}
}

func TestOpenVPNUnknownEntryIsExplainedByItsDirective(t *testing.T) {
	s := mustOvpn(t, ovpnSampleWithLogin)
	s.Unrunnable = []string{"mystery 1"}
	wantReasons(t, s, "mystery is not supported by mihomo")
	s.Unrunnable = []string{"   "}
	wantReasons(t, s, " is not supported by mihomo")
}

func TestOpenVPNAuthCompleteness(t *testing.T) {
	server := func(mutate func(*Server)) *Server {
		s := mustOvpn(t, ovpnSampleWithLogin)
		s.Username, s.Password = "", ""
		mutate(s)
		return s
	}
	wantReasons(t, server(func(s *Server) { s.Cert, s.Key = ovpnCert, ovpnKey }))
	wantReasons(t, server(func(s *Server) { s.Cert, s.Username = ovpnCert, "u" }), ovpnNoKeyReason)
	wantReasons(t, server(func(s *Server) { s.Key, s.Username = ovpnKey, "u" }), ovpnNoKeyReason)
	wantReasons(t, server(func(s *Server) {}), ovpnNoAuthReason)
	wantReasons(t, server(func(s *Server) { s.Cert = ovpnCert }), ovpnNoKeyReason, ovpnNoAuthReason)
	wantReasons(t, server(func(s *Server) { s.Username, s.Password = "user", "pass" }))
	if got := strings.Join(reasonsOf(server(func(s *Server) { s.AskCredentials = true })), ";"); strings.Contains(got, "neither") {
		t.Errorf("a login still to enter is not 'neither': %q", got)
	}
}

func TestOpenVPNSerializeRoundTrip(t *testing.T) {
	stable := func(text string) *Server {
		t.Helper()
		first := mustOvpn(t, text)
		out := serializeOpenVPN(first)
		second := mustOvpn(t, out)
		if serializeOpenVPN(second) != out {
			t.Fatalf("not stable:\n%s", out)
		}
		a, b := *first, *second
		a.ID, b.ID, a.Raw, b.Raw = "", "", "", ""
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("re-read differs:\n%+v\n%+v", a, b)
		}
		return second
	}
	if s := stable(ovpnSample); !s.AskCredentials {
		t.Errorf("a login asked for later: %+v", s)
	}
	s := stable("# Name = Office\n" + withLines("cipher AES-256-GCM", "auth SHA512", "comp-lzo adaptive", "tun-mtu 1400", "ping 10", "ping-restart 60",
		"<auth-user-pass>", "user", "pass", "</auth-user-pass>", "<cert>", ovpnCert, "</cert>", "<key>", ovpnKey, "</key>", "<tls-crypt>", ovpnTLSCrypt, "</tls-crypt>"))
	if s.Name != "Office" || s.Username != "user" || s.Password != "pass" || s.AskCredentials || s.CompLZO != "adaptive" ||
		s.MTU != 1400 || s.Ping != 10 || s.PingRestart != 60 || s.Cert != ovpnCert || s.Key != ovpnKey {
		t.Errorf("server = %+v", s)
	}
	if s := stable(withLines()); s.AskCredentials || s.Name != "vpn.example.com:1194" {
		t.Errorf("no optional fields: %+v", s)
	}
	if s := stable("client\nremote vpn.example.com 443 tcp\n<auth-user-pass>\nuser\n</auth-user-pass>\n<ca>\n" + ovpnCA + "\n</ca>"); s.Proto != "tcp" || s.Username != "user" {
		t.Errorf("tcp, user without password: %+v", s)
	}
}

func TestOpenVPNSerializeLayout(t *testing.T) {
	s := mustOvpn(t, withLines("cipher AES-256-GCM", "<auth-user-pass>", "user", "pass", "</auth-user-pass>"))
	want := strings.Join([]string{
		"# Name = vpn.example.com:1194", "client", "dev tun", "proto udp", "remote vpn.example.com 1194", "cipher AES-256-GCM",
		"<auth-user-pass>", "user", "pass", "</auth-user-pass>", "<ca>", ovpnCA, "</ca>", "",
	}, "\n")
	if got := serializeOpenVPN(s); got != want {
		t.Errorf("layout:\n%s\nwant\n%s", got, want)
	}
	if got := serializeOpenVPN(mustOvpn(t, ovpnSample)); !strings.Contains(got, "\nauth-user-pass\n") {
		t.Errorf("a prompt is a bare auth-user-pass:\n%s", got)
	}
	if got := serializeOpenVPN(mustOvpn(t, "client\nremote vpn.example.com 1194")); strings.Contains(got, "<ca>") {
		t.Errorf("no CA block without a CA:\n%s", got)
	}
	s.Name = "a\nb"
	if got := strings.Split(serializeOpenVPN(s), "\n")[0]; got != "# Name = a b" {
		t.Errorf("name line = %q", got)
	}
}

func TestParsePayloadOpenVPNConf(t *testing.T) {
	p := ParsePayload(ovpnSample)
	if p.Format != "openvpn-conf" || len(p.Servers) != 1 {
		t.Fatalf("payload = %+v", p)
	}
	s := p.Servers[0]
	if s.Protocol != OpenVPN || s.Host != "vpn.example.com" || s.ID == "" || s.Fingerprint == "" || s.Raw != serializeOpenVPN(s) {
		t.Errorf("server = %+v", s)
	}
	if !reflect.DeepEqual(s.Unsupported, []string{ovpnLoginReason}) {
		t.Errorf("unsupported = %q", s.Unsupported)
	}
	if !strings.Contains(SupportedFormats, "OpenVPN .ovpn") {
		t.Errorf("SupportedFormats = %q", SupportedFormats)
	}
	// A file that looks like a profile but cannot be read says why.
	bad := ParsePayload("client\nremote vpn.example.com 99999\n<ca>\n" + ovpnCA + "\n</ca>")
	if !bad.Empty() || bad.Format != "openvpn-conf" || !reflect.DeepEqual(bad.Skipped, []string{"the .ovpn has an invalid port"}) {
		t.Errorf("unreadable = %+v", bad)
	}
	if got := ParsePayload("hello"); got.Format != "" || len(got.Skipped) != 0 {
		t.Errorf("other text = %+v", got)
	}
}

func TestParseURIRefusesOpenVPNLink(t *testing.T) {
	_, err := ParseURI("openvpn://vpn.example.com:1194")
	if err == nil || !strings.Contains(err.Error(), "OpenVPN is added from a .ovpn file, not a link") {
		t.Errorf("err = %v", err)
	}
}

func TestOpenVPNFingerprintDistinguishesProfiles(t *testing.T) {
	a := Identify(mustOvpn(t, ovpnSampleWithLogin))
	b := Identify(mustOvpn(t, ovpnSampleWithLogin))
	if a.Fingerprint != b.Fingerprint {
		t.Error("the same profile twice is two servers")
	}
	c := Identify(mustOvpn(t, strings.Replace(ovpnSampleWithLogin, "proto udp", "proto tcp", 1)))
	d := Identify(mustOvpn(t, strings.Replace(ovpnSampleWithLogin, "user\npass", "other\npass", 1)))
	if a.Fingerprint == c.Fingerprint || a.Fingerprint == d.Fingerprint {
		t.Error("proto and login are part of the identity")
	}
}

func TestClashOpenVPN(t *testing.T) {
	entry := func(extra map[string]any) map[string]any {
		m := map[string]any{"name": "Office", "type": "openvpn", "server": "vpn.example.com", "port": 1194, "ca": ovpnCA, "username": "user", "password": "pass"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	one := func(extra map[string]any) *Server {
		t.Helper()
		s, reason := clashProxy(entry(extra))
		if s == nil {
			t.Fatalf("refused: %s", reason)
		}
		return s
	}
	s := one(map[string]any{"proto": "tcp-client", "cipher": "aes-256-gcm", "auth": "SHA-1", "comp-lzo": "adaptive", "cert": " CERT\n", "key": "KEY",
		"tls-crypt": "CRYPT", "ping": 10, "ping-restart": "60", "mtu": 1400})
	want := Server{Protocol: OpenVPN, Name: "Office", Host: "vpn.example.com", Port: 1194, Proto: "tcp", CA: ovpnCA, Cipher: "AES-256-GCM", Auth: "SHA1",
		CompLZO: "adaptive", Cert: "CERT", Key: "KEY", TLSCrypt: "CRYPT", Username: "user", Password: "pass", Ping: 10, PingRestart: 60, MTU: 1400}
	raw := s.Raw
	s.Raw = ""
	if !reflect.DeepEqual(*s, want) {
		t.Errorf("server = %+v\nwant     %+v", *s, want)
	}
	if raw != serializeOpenVPN(&want) || len(reasonsOf(s)) != 0 {
		t.Errorf("raw = %q, reasons = %q", raw, reasonsOf(s))
	}

	s = one(map[string]any{"comp-lzo": "yes", "cipher": "AES-CBC"})
	if s.Proto != "udp" || s.CompLZO != "yes" || s.Cipher != "AES-128-CBC" || s.Auth != "" || s.Cert != "" || s.Ping != 0 || s.MTU != 0 {
		t.Errorf("defaults: %+v", s)
	}
	if one(map[string]any{"comp-lzo": true}).CompLZO != "yes" || one(map[string]any{"comp-lzo": "no"}).CompLZO != "" || one(map[string]any{"comp-lzo": false}).CompLZO != "" {
		t.Error("comp-lzo spellings")
	}
	// YAML reads `password: 1234` as a number; it is still the login.
	if s := one(map[string]any{"username": 1234, "password": 5678}); s.Username != "1234" || s.Password != "5678" || len(reasonsOf(s)) != 0 {
		t.Errorf("numeric login: %+v", s)
	}
	if got := reasonsOf(one(map[string]any{"cipher": "BF-CBC", "auth": "WHIRLPOOL"})); !reflect.DeepEqual(got,
		[]string{"cipher BF-CBC is not supported by mihomo", "auth WHIRLPOOL is not supported by mihomo"}) {
		t.Errorf("reasons = %q", got)
	}
	if s, reason := clashProxy(entry(map[string]any{"ca": nil})); s != nil || reason == "" {
		t.Errorf("an entry without a CA is dropped: %v %q", s, reason)
	}

	p := parseClashYAML(`{"proxies":[{"name":"bad","type":"openvpn","server":"vpn.example.com","port":1194},` +
		`{"name":"Office","type":"openvpn","server":"vpn.example.com","port":1194,"ca":"` + strings.ReplaceAll(ovpnCA, "\n", `\n`) + `","username":"user","password":"pass"}]}`)
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "Office" || len(p.Skipped) != 1 {
		t.Errorf("payload = %+v", p)
	}
}

func TestRedactOpenVPN(t *testing.T) {
	s := Identify(mustOvpn(t, withLines("<key>", ovpnKey, "</key>", "<tls-crypt>", ovpnTLSCrypt, "</tls-crypt>")))
	red := Redact(s)
	if red.Password != Redacted || red.Username != Redacted || red.Key != Redacted || red.TLSCrypt != Redacted || red.Raw != Redacted {
		t.Errorf("redacted = %+v", red)
	}
	if red.CA != s.CA || red.Host != s.Host {
		t.Error("the CA and the endpoint are not secrets")
	}
	for label, value := range Credentials(s) {
		if value == "" {
			t.Errorf("%s is empty", label)
		}
	}
	if !ContainsSecret(s, "key: "+s.Key) {
		t.Error("the key is a secret")
	}
}

func TestRedactOVPNText(t *testing.T) {
	text := "imported:\n" + strings.Join([]string{
		"client", "remote vpn.example.com 1194 udp", "cipher AES-256-GCM", "<auth-user-pass>", "user", "pass", "</auth-user-pass>",
		"<ca>", ovpnPEM("CERTIFICATE", "MIIBdummyCA"), "</ca>", "<key>", ovpnPEM("PRIVATE KEY", "MIIBdummyKey"), "</key>",
		"<tls-crypt>", ovpnPEM("OpenVPN Static key V1", "00112233445566778899aabbccddeeff"), "</tls-crypt>", ""}, "\n") + "failed"
	out := RedactOVPNText(text)
	for _, secret := range []string{"MIIBdummy", "00112233", "BEGIN", "END ", "pass\n"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q survived:\n%s", secret, out)
		}
	}
	for _, keep := range []string{"<ca>" + Redacted + "</ca>", "<auth-user-pass>\nuser\n" + Redacted + "\n</auth-user-pass>", "cipher AES-256-GCM"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q lost:\n%s", keep, out)
		}
	}
	cases := map[string][2]string{
		"blank lines before the password": {"<auth-user-pass>\nuser\n\n  \npass1234\n</auth-user-pass>", "pass1234"},
		"an unclosed login block":         {"<auth-user-pass>\nuser\npass1234", "pass1234"},
		"a tls-auth block":                {"<tls-auth>\n" + ovpnPEM("OpenVPN Static key V1", "aabbccdd00112233") + "\n</tls-auth>", "aabbccdd"},
	}
	for name, tc := range cases {
		if got := RedactOVPNText(tc[0]); strings.Contains(got, tc[1]) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := RedactOVPNText("x\n-----BEGIN OpenVPN tls-crypt-v2 client key-----\nSECRETBODY\n-----END OpenVPN tls-crypt-v2 client key-----\ny"); got != "x\n"+Redacted+"\ny" {
		t.Errorf("a label with dashes: %q", got)
	}
	if got := RedactOVPNText("x\n-----BEGIN CERTIFICATE-----\nSECRETBODY\nMORE"); got != "x\n"+Redacted {
		t.Errorf("a truncated PEM: %q", got)
	}
	if got := RedactOVPNText("bad\n-----BEGIN CERTIFICATE-----\nMIIBdummy\n-----END CERTIFICATE-----\nend"); got != "bad\n"+Redacted+"\nend" {
		t.Errorf("a stray PEM: %q", got)
	}
	if got := RedactOVPNText("<ca>\nunclosed"); got != "<ca>\nunclosed" {
		t.Errorf("an unclosed block is plain text: %q", got)
	}
}

// Redact is the contract for anything that leaves the process: no field may
// carry a key body or the login password, Unrunnable's whole tls-auth and
// tls-crypt-v2 blocks included.
func TestRedactOpenVPNMasksUnrunnableKeyBlocks(t *testing.T) {
	text := withLines("<tls-auth>", ovpnPEM("OpenVPN Static key V1", "aabbccdd00112233"), "</tls-auth>",
		"<tls-crypt-v2>", ovpnPEM("OpenVPN tls-crypt-v2 client key", "eeff44556677"), "</tls-crypt-v2>", "tls-auth ta.key 1",
		"<key>", ovpnKey, "</key>", "<tls-crypt>", ovpnTLSCrypt, "</tls-crypt>")
	s := Identify(mustOvpn(t, text))
	if len(s.Unrunnable) != 3 {
		t.Fatalf("unrunnable = %q", s.Unrunnable)
	}
	data, err := json.Marshal(Redact(s))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"aabbccdd", "eeff4455", "MIIBdummyKey", "00112233445566778899", `"pass"`, "BEGIN OpenVPN"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("%q survived Redact: %s", secret, data)
		}
	}
	if got := Redact(s).Unrunnable; len(got) != 3 || got[0] != "<tls-auth>"+Redacted+"</tls-auth>" || got[2] != "tls-auth ta.key 1" {
		t.Errorf("the directives are what makes the view readable: %q", got)
	}
	if !strings.Contains(s.Unrunnable[0], "aabbccdd") {
		t.Error("Redact changed the original server")
	}
}

// A UTF-8 byte order mark opens many Windows-written files; the TS side strips
// it with trim().
func TestOpenVPNConfWithBOM(t *testing.T) {
	text := "\ufeff" + ovpnSampleWithLogin
	if !isOpenVPNConf(text) {
		t.Fatal("a BOM-prefixed profile is not recognised")
	}
	s := mustOvpn(t, text)
	if s.Host != "vpn.example.com" || s.Cipher != "AES-256-GCM" || s.CA != ovpnCA {
		t.Errorf("server = %+v", s)
	}
	// The first line being `remote` is the case the BOM broke.
	s = mustOvpn(t, "\ufeffremote vpn.example.com 443 tcp\n<ca>\n"+ovpnCA+"\n</ca>")
	if s.Host != "vpn.example.com" || s.Port != 443 || s.Proto != "tcp" {
		t.Errorf("remote first: %+v", s)
	}
	if got := mustOvpn(t, "\ufeff# Name = Office\n"+ovpnSampleWithLogin).Name; got != "Office" {
		t.Errorf("name = %q", got)
	}
}
