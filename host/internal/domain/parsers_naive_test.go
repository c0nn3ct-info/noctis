package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const naiveInsecureReason = "NaïveProxy cannot skip certificate checks; sing-box verifies the server certificate"

func TestParseNaiveHTTPS(t *testing.T) {
	s := mustParse(t, "naive+https://user:pass@proxy.example.com:443?padding=true#My%20NaiveProxy")
	if s.Protocol != Naive || s.Name != "My NaiveProxy" || s.Host != "proxy.example.com" || s.Port != 443 ||
		s.Username != "user" || s.Password != "pass" || s.QUIC || s.ExtraHeaders != nil {
		t.Errorf("got %+v", s)
	}
	if s.Security == nil || s.Security.Kind != SecurityTLS || s.Security.ServerName != "" || s.Security.AllowInsecure {
		t.Errorf("security = %+v", s.Security)
	}
	if len(s.Unsupported) != 0 {
		t.Errorf("unsupported = %v", s.Unsupported)
	}
	if s.Raw != "naive+https://user:pass@proxy.example.com:443?padding=true#My%20NaiveProxy" {
		t.Errorf("raw = %q", s.Raw)
	}
	if got := SupportedBy(s); !reflect.DeepEqual(got, []Core{CoreSingBox}) {
		t.Errorf("naive runs on %v, want sing-box only", got)
	}
}

func TestParseNaiveQUICAndName(t *testing.T) {
	if s := mustParse(t, "naive+quic://user:pass@proxy.example.com:443"); !s.QUIC {
		t.Error("naive+quic did not set QUIC")
	}
	if s := mustParse(t, "NAIVE+QUIC://user:pass@proxy.example.com:443"); !s.QUIC {
		t.Error("the scheme is case-insensitive")
	}
	if s := mustParse(t, "naive+https://user:pass@proxy.example.com:8443"); s.Name != "proxy.example.com:8443" {
		t.Errorf("name = %q", s.Name)
	}
}

func TestParseNaiveLogin(t *testing.T) {
	s := mustParse(t, "naive+https://us%40er:p%3Ass@proxy.example.com:443")
	if s.Username != "us@er" || s.Password != "p:ss" {
		t.Errorf("login = %q %q", s.Username, s.Password)
	}
	bare := mustParse(t, "naive+https://proxy.example.com:443")
	if bare.Username != "" || bare.Password != "" {
		t.Errorf("bare = %+v", bare)
	}
	onlyUser := mustParse(t, "naive+https://user@proxy.example.com:443")
	if onlyUser.Username != "user" || onlyUser.Password != "" {
		t.Errorf("user only = %+v", onlyUser)
	}
	// A bare % stays as written instead of costing the entry.
	odd := mustParse(t, "naive+https://us%er:pass%word@proxy.example.com:443")
	if odd.Username != "us%er" || odd.Password != "pass%word" {
		t.Errorf("bare percent = %q %q", odd.Username, odd.Password)
	}
}

func TestParseNaiveExtraHeaders(t *testing.T) {
	enc := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), "\r", "%0D"), "\n", "%0A")
	}
	s := mustParse(t, "naive+https://user:pass@proxy.example.com:443?extra-headers="+enc("X-Custom: one\r\nx-lower:two: parts\r\n"))
	if want := map[string]string{"X-Custom": "one", "x-lower": "two: parts"}; !reflect.DeepEqual(s.ExtraHeaders, want) {
		t.Errorf("headers = %v", s.ExtraHeaders)
	}
	s = mustParse(t, "naive+https://proxy.example.com:443?extra-headers="+enc("garbage\r\n: novalue\r\nGood: yes\r\n\r\n"))
	if want := map[string]string{"Good": "yes"}; !reflect.DeepEqual(s.ExtraHeaders, want) {
		t.Errorf("headers = %v", s.ExtraHeaders)
	}
	if s := mustParse(t, "naive+https://proxy.example.com:443?extra-headers=garbage"); s.ExtraHeaders != nil {
		t.Errorf("no header line left a map: %v", s.ExtraHeaders)
	}
}

func TestParseNaiveSNIAndInsecure(t *testing.T) {
	s := mustParse(t, "naive+https://proxy.example.com:443?sni=front.example.com")
	if s.Security.ServerName != "front.example.com" {
		t.Errorf("sni = %+v", s.Security)
	}
	for _, q := range []string{"insecure=1", "allowInsecure=1", "insecure=true"} {
		s := mustParse(t, "naive+https://proxy.example.com:443?"+q)
		if !s.Security.AllowInsecure || !reflect.DeepEqual(s.Unsupported, []string{naiveInsecureReason}) {
			t.Errorf("%s: security %+v, unsupported %v", q, s.Security, s.Unsupported)
		}
		if len(SupportedBy(s)) != 0 {
			t.Errorf("%s: an insecure naive server has a core: %v", q, SupportedBy(s))
		}
		// The reason is also the answer for a named core, so a re-read of the
		// saved server keeps it.
		if got := UnsupportedReasons(s, CoreSingBox); !reflect.DeepEqual(got, []string{naiveInsecureReason}) {
			t.Errorf("%s: sing-box reasons = %v", q, got)
		}
	}
	if s := mustParse(t, "naive+https://proxy.example.com:443?insecure=0"); s.Security.AllowInsecure || len(s.Unsupported) != 0 {
		t.Errorf("insecure=0 flagged: %+v", s)
	}
}

func TestParseNaiveDefaultsPort443(t *testing.T) {
	for _, scheme := range []string{"naive+https", "naive+quic"} {
		s := mustParse(t, scheme+"://user:pass@proxy.example.com#N")
		if s.Port != 443 || s.Host != "proxy.example.com" || s.Name != "N" || s.Raw != scheme+"://user:pass@proxy.example.com#N" {
			t.Errorf("%s: %+v", scheme, s)
		}
		if s := mustParse(t, scheme+"://proxy.example.com"); s.Name != "proxy.example.com:443" {
			t.Errorf("%s: name = %q", scheme, s.Name)
		}
		v6 := mustParse(t, scheme+"://user:pass@[2001:db8::1]")
		if v6.Host != "2001:db8::1" || v6.Port != 443 || v6.Name != "[2001:db8::1]:443" {
			t.Errorf("%s: ipv6 %+v", scheme, v6)
		}
		withPort := mustParse(t, scheme+"://user:pass@[2001:db8::1]:8443?sni=a.example")
		if withPort.Port != 8443 || withPort.Security.ServerName != "a.example" {
			t.Errorf("%s: ipv6 with port %+v", scheme, withPort)
		}
	}
}

func TestParseNaiveRejects(t *testing.T) {
	wantErr(t, "naive+https://user:pass@:443", "missing host")
	wantErr(t, "naive+https://user:pass@", "missing host")
	wantErr(t, "naive+https://h.example:99999", "invalid port")
	wantErr(t, "naive+https://[bad", "invalid URI")
	if _, err := parseNaive("vless://x@h:1"); err == nil || !strings.Contains(err.Error(), "not a naive URI") {
		t.Errorf("wrong scheme: %v", err)
	}
	// Only the two schemes are links.
	wantErr(t, "naive://user:pass@h.example:443", "unsupported protocol")
}

func TestNaiveInLists(t *testing.T) {
	got := extractURIs("a naive+https://u:p@proxy.example.com:443#One and naive+quic://u:p@h2.example.com:443#Two")
	if len(got) != 2 {
		t.Errorf("extracted %v", got)
	}
	p := ParsePayload("naive+https://u:p@proxy.example.com:443#One\nnaive+quic://u:p@h2.example.com:443#Two\n")
	if len(p.Servers) != 2 || p.Servers[1].Protocol != Naive || !p.Servers[1].QUIC {
		t.Errorf("payload = %+v", p)
	}
}

func TestNaiveFingerprint(t *testing.T) {
	a := mustParse(t, "naive+https://u:p@proxy.example.com:443#One")
	b := mustParse(t, "naive+https://u:p@proxy.example.com:443#Renamed")
	if a.Fingerprint != b.Fingerprint {
		t.Error("the name changed the fingerprint")
	}
	for name, link := range map[string]string{
		"quic":    "naive+quic://u:p@proxy.example.com:443",
		"user":    "naive+https://v:p@proxy.example.com:443",
		"headers": "naive+https://u:p@proxy.example.com:443?extra-headers=A%3A%20b",
		"sni":     "naive+https://u:p@proxy.example.com:443?sni=front.example.com",
	} {
		if mustParse(t, link).Fingerprint == a.Fingerprint {
			t.Errorf("%s did not change the fingerprint", name)
		}
	}
	x := mustParse(t, "naive+https://u:p@proxy.example.com:443?extra-headers=A%3A%201%0D%0AB%3A%202")
	y := mustParse(t, "naive+https://u:p@proxy.example.com:443?extra-headers=B%3A%202%0D%0AA%3A%201")
	if x.Fingerprint != y.Fingerprint {
		t.Error("header order changed the fingerprint")
	}
}

func TestNaiveJSONKeysMatchTheExtension(t *testing.T) {
	s := mustParse(t, "naive+quic://u:p@proxy.example.com:443?extra-headers=A%3A%201&sni=f.example")
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	for _, key := range []string{"username", "password", "quic", "extraHeaders", "security"} {
		if _, ok := m[key]; !ok {
			t.Errorf("key %q missing from %s", key, data)
		}
	}
}

func TestSingBoxNaive(t *testing.T) {
	s := sbOne(t, map[string]any{
		"type": "naive", "tag": "N", "server": "h.example", "server_port": 443, "username": "user", "password": "pass", "quic": true,
		"extra_headers": map[string]any{"X-Custom": "one", "Bad": 3}, "tls": map[string]any{"enabled": true, "server_name": "front.example.com"},
	})
	if s == nil || s.Protocol != Naive || s.Name != "N" || s.Username != "user" || s.Password != "pass" || !s.QUIC ||
		!reflect.DeepEqual(s.ExtraHeaders, map[string]string{"X-Custom": "one"}) ||
		s.Security == nil || s.Security.Kind != SecurityTLS || s.Security.ServerName != "front.example.com" {
		t.Fatalf("got %+v", s)
	}
	bare := sbOne(t, map[string]any{"type": "naive", "server": "h.example", "server_port": 443})
	if bare == nil || bare.Protocol != Naive || bare.QUIC || bare.Username != "" || bare.ExtraHeaders != nil ||
		bare.Security == nil || bare.Security.Kind != SecurityTLS {
		t.Errorf("bare = %+v", bare)
	}
	if got := sbOne(t, map[string]any{"type": "naive", "server": "h", "server_port": 1, "extra_headers": map[string]any{"A": 1}}); got.ExtraHeaders != nil {
		t.Errorf("a non-string header became one: %v", got.ExtraHeaders)
	}
	if got := sbOne(t, map[string]any{"type": "naive", "server": "h", "server_port": 1, "extra_headers": "x"}); got.ExtraHeaders != nil {
		t.Errorf("headers = %v", got.ExtraHeaders)
	}
	// cronet reads no REALITY, so such a block is plain TLS here.
	real := sbOne(t, map[string]any{"type": "naive", "server": "h", "server_port": 1,
		"tls": map[string]any{"enabled": true, "server_name": "r.example", "reality": map[string]any{"enabled": true, "public_key": "K"}}})
	if real.Security.Kind != SecurityTLS || real.Security.PublicKey != "" || real.Security.ServerName != "" {
		t.Errorf("reality block = %+v", real.Security)
	}
	insecure := Identify(sbOne(t, map[string]any{"type": "naive", "server": "h", "server_port": 443, "tls": map[string]any{"enabled": true, "insecure": true}}))
	if !insecure.Security.AllowInsecure || !reflect.DeepEqual(insecure.Unsupported, []string{naiveInsecureReason}) {
		t.Errorf("insecure = %+v", insecure)
	}
	if clean := Identify(sbOne(t, map[string]any{"type": "naive", "server": "h", "server_port": 443})); len(clean.Unsupported) != 0 {
		t.Errorf("clean unsupported = %v", clean.Unsupported)
	}
}
