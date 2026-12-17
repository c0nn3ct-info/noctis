package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const (
	uriA  = "vless://aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa@host.example:443?security=none#A"
	uriTR = "trojan://secret@host.example:443?sni=h.com#TR"
	// Missing port: ParseURI rejects it, the entry is skipped.
	uriBad = "vless://aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa@host.example"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func names(servers []*Server) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		out = append(out, s.Name)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParsePayloadFormatChain(t *testing.T) {
	cases := []struct {
		name, raw, format string
		want              []string
	}{
		{"uri list", uriA + "\n" + uriTR, "uri-list", []string{"A", "TR"}},
		{"base64 uri list", b64(uriA), "base64", []string{"A"}},
		{"sing-box", mustJSON(t, map[string]any{"outbounds": []any{map[string]any{
			"type": "vless", "tag": "nl", "server": "nl.example.com", "server_port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555"}}}), "sing-box", []string{"nl"}},
		{"sip008", mustJSON(t, map[string]any{"servers": []any{map[string]any{
			"remarks": "S", "server": "s.example.com", "server_port": 8388, "password": "pw", "method": "aes-256-gcm"}}}),
			"sip008", []string{"S"}},
		{"clash", "proxies:\n  - name: DE\n    type: trojan\n    server: de.example.com\n    port: 443\n    password: pw\n", "clash", []string{"DE"}},
		{"base64-wrapped document", b64(mustJSON(t, map[string]any{"outbounds": []any{map[string]any{
			"type": "trojan", "tag": "de", "server": "de.example.com", "server_port": 443, "password": "pw"}}})),
			"sing-box", []string{"de"}},
		{"xray array", `[` + xrayConfig("DE", "de1.example.com") + `]`, "xray", []string{"DE"}},
	}
	for _, c := range cases {
		p := ParsePayload(c.raw)
		if p.Format != c.format || !equalStrings(names(p.Servers), c.want) {
			t.Errorf("%s: format %q servers %v, want %q %v", c.name, p.Format, names(p.Servers), c.format, c.want)
		}
		for _, s := range p.Servers {
			if s.ID == "" || s.Fingerprint == "" {
				t.Errorf("%s: %q has no identity", c.name, s.Name)
			}
		}
	}
}

func TestParsePayloadUnrecognised(t *testing.T) {
	// "hello world" is decodable base64 that decodes to junk: the depth-1
	// retry finds nothing and must not recurse again.
	for _, raw := range []string{"hello world", "hello world!!! ###", "", "   \n"} {
		p := ParsePayload(raw)
		if !p.Empty() || p.Format != "" || p.Servers == nil {
			t.Errorf("%q: got %+v", raw, p)
		}
	}
}

// The same tunnel twice is one server; the report says which entry repeated
// which, without quoting either.
func TestParsePayloadDedupesByFingerprint(t *testing.T) {
	renamed := strings.Replace(uriA, "#A", "#A%20again", 1)
	p := ParsePayload(uriA + "\n" + renamed)
	if len(p.Servers) != 1 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0], "entry 2 is the same tunnel as entry 1") {
		t.Fatalf("got %v / %v", names(p.Servers), p.Skipped)
	}
	if strings.Contains(p.Skipped[0], "aaaaaaaa") {
		t.Errorf("the link leaked into the report: %q", p.Skipped[0])
	}
}

// A placeholder is kept apart from the servers, with the hint a caller needs.
func TestParsePayloadSplitsSentinels(t *testing.T) {
	p := ParsePayload(uriA + "\ntrojan://x@0.0.0.0:1#Limit%20of%20devices%20reached")
	if len(p.Servers) != 1 || len(p.Sentinels) != 1 {
		t.Fatalf("servers %v sentinels %v", names(p.Servers), names(p.Sentinels))
	}
	if HintForSentinel(p.Sentinels[0].Name) != SentinelHWID {
		t.Errorf("hint = %q", HintForSentinel(p.Sentinels[0].Name))
	}
	// A payload of nothing but a placeholder still counts as recognised.
	only := ParsePayload("trojan://x@0.0.0.0:1#App%20not%20supported")
	if only.Empty() || only.Format != "uri-list" || len(only.Servers) != 0 {
		t.Errorf("got %+v", only)
	}
}

func TestParsePayloadStopsAtMaxEntries(t *testing.T) {
	old := MaxEntries
	MaxEntries = 2
	t.Cleanup(func() { MaxEntries = old })
	three := uriA + "\n" + uriTR + "\nss://aes-256-gcm:pw@1.2.3.4:8388#SS"
	p := ParsePayload(three)
	if len(p.Servers) != 2 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0], "stopped after 2") {
		t.Errorf("got %v / %v", names(p.Servers), p.Skipped)
	}
	for _, doc := range []string{
		mustJSON(t, map[string]any{"servers": []any{sip("a"), sip("b"), sip("c")}}),
		mustJSON(t, map[string]any{"outbounds": []any{sb("a"), sb("b"), sb("c")}}),
		`[` + xrayConfig("a", "a.example") + `,` + xrayConfig("b", "b.example") + `,` + xrayConfig("c", "c.example") + `]`,
		mustJSON(t, map[string]any{"proxies": []any{clashTrojan("a"), clashTrojan("b"), clashTrojan("c")}}),
	} {
		p := ParsePayload(doc)
		if len(p.Servers) != 2 || len(p.Skipped) != 1 {
			t.Errorf("%s: got %d servers, skipped %v", p.Format, len(p.Servers), p.Skipped)
		}
	}
}

func sip(host string) map[string]any {
	return map[string]any{"server": host + ".example", "server_port": 8388, "password": "pw", "method": "aes-256-gcm"}
}

func sb(host string) map[string]any {
	return map[string]any{"type": "trojan", "server": host + ".example", "server_port": 443, "password": "pw"}
}

func clashTrojan(host string) map[string]any {
	return map[string]any{"type": "trojan", "name": host, "server": host + ".example", "port": 443, "password": "pw"}
}

// Nesting past the cap is refused before the decoder sees it.
func TestParsePayloadRefusesDeepDocuments(t *testing.T) {
	deep := strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1)
	if p := ParsePayload(deep); !p.Empty() {
		t.Errorf("deep JSON parsed: %+v", p)
	}
	// Under the cap, a legitimate document still reads.
	if jsonTooDeep(`{"a":[{"b":[1]}]}`, MaxDepth) {
		t.Error("shallow JSON reported as deep")
	}
	if !flowTooDeep(strings.Repeat("{", 65), 64) || flowTooDeep("{a: [1, 2]}", 64) {
		t.Error("flowTooDeep is wrong")
	}
	// Unbalanced closers do not go negative.
	if flowTooDeep("]]]]{", 64) {
		t.Error("closers before openers counted as depth")
	}
	if !jsonTooDeep(strings.Repeat("{\"a\":", 70)+"1"+strings.Repeat("}", 70), 64) {
		t.Error("deep object not detected")
	}
}

func TestDescribePayload(t *testing.T) {
	cases := map[string]string{
		"":                             "empty body, 0 bytes, content-type: none",
		"  [1, 2]":                     "JSON array",
		`{"a":1}`:                      "JSON object",
		"<!doctype html><html></html>": "HTML/XML page",
		"aGVsbG8gdG\nhlcmU=":           "base64 blob",
		"mixed-port: 7890\nmode: rule": "YAML document",
		"nothing to see here!!!":       "unrecognised text",
	}
	for raw, want := range cases {
		if got := DescribePayload(raw, ""); !strings.Contains(got, want) {
			t.Errorf("%q -> %q, want %q", raw, got, want)
		}
	}
	if got := DescribePayload(`{"a":1}`, "application/json"); got != "JSON object, 7 bytes, content-type: application/json" {
		t.Errorf("got %q", got)
	}
}

// --- URI list ---------------------------------------------------------------

func TestURIListTakesWholeLine(t *testing.T) {
	line := strings.Split(uriA, "#")[0] + "##1 🇳🇱 Netherlands"
	p := parseURIList(line)
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "1 🇳🇱 Netherlands" {
		t.Fatalf("got %+v", p)
	}
	if p.Servers[0].Raw != line {
		t.Errorf("raw = %q, want the whole line", p.Servers[0].Raw)
	}
}

func TestExtractURIsPlainProxyLine(t *testing.T) {
	const vless = "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443"
	got := extractURIs("proxy.example.com:8080:user:pass\nuser:pass@1.2.3.4:3128\nhttp://user:pass@proxy.example.com:8080#Chicago\n" + vless)
	want := []string{
		"http://user:pass@proxy.example.com:8080",
		"http://user:pass@1.2.3.4:3128",
		"http://user:pass@proxy.example.com:8080#Chicago",
		vless,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestURIListSkipsMetadataAndBlankLines(t *testing.T) {
	p := parseURIList("\r\n#profile-title: X\n\n" + uriA + "\r\n")
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
}

func TestURIListSweepsSeveralPerLine(t *testing.T) {
	p := parseURIList(uriA + " " + uriTR)
	if p == nil || !equalStrings(names(p.Servers), []string{"A", "TR"}) {
		t.Fatalf("got %v", p)
	}
	prose := parseURIList("server -> " + uriTR)
	if prose == nil || len(prose.Servers) != 1 || prose.Servers[0].Name != "TR" {
		t.Errorf("embedded: %v", prose)
	}
}

func TestURIListNothing(t *testing.T) {
	if parseURIList("hello world") != nil || parseURIList("") != nil {
		t.Error("prose is not a list")
	}
	// http links are web links, not proxies.
	if parseURIList("see https://example.com/page") != nil {
		t.Error("a web link was read as a proxy")
	}
}

func TestURIListDedupesIdenticalLinks(t *testing.T) {
	p := parseURIList(uriA + "\n" + uriA)
	if len(p.Servers) != 1 || len(p.Skipped) != 0 {
		t.Errorf("got %v / %v", names(p.Servers), p.Skipped)
	}
}

// An invalid link is named by position and reason, never quoted.
func TestURIListSkipsInvalidWithReason(t *testing.T) {
	p := parseURIList(uriBad + "\n" + uriA)
	if len(p.Servers) != 1 || len(p.Skipped) != 1 {
		t.Fatalf("got %v / %v", names(p.Servers), p.Skipped)
	}
	if !strings.Contains(p.Skipped[0], "entry 1") || !strings.Contains(p.Skipped[0], "missing port") {
		t.Errorf("skipped = %q", p.Skipped[0])
	}
	if strings.Contains(p.Skipped[0], "host.example") {
		t.Errorf("the link was quoted: %q", p.Skipped[0])
	}
	// Every link invalid: the chain treats it as no match.
	if ParsePayload(uriBad).Format != "" {
		t.Error("a list of nothing but bad links matched")
	}
}

func TestBase64URIList(t *testing.T) {
	p := parseBase64URIList(b64(uriA + "\n" + uriTR))
	if p == nil || !equalStrings(names(p.Servers), []string{"A", "TR"}) {
		t.Fatalf("got %v", p)
	}
	if parseBase64URIList("!!! not base64 !!!") != nil {
		t.Error("non-base64 matched")
	}
	if parseBase64URIList(b64("hello world")) != nil {
		t.Error("decoded prose matched")
	}
	// URL-safe alphabet without padding decodes too.
	urlSafe := strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(b64(uriTR))
	if p := parseBase64URIList(urlSafe); p == nil || len(p.Servers) != 1 {
		t.Error("url-safe base64 did not decode")
	}
}

// --- SIP008 -----------------------------------------------------------------

func TestSIP008(t *testing.T) {
	full := map[string]any{
		"id": "e6f2bcf0-0000-0000-0000-000000000000", "remarks": "Tokyo 1",
		"server": "jp1.example.com", "server_port": 8388, "password": "pw", "method": "aes-256-gcm",
		"plugin": "v2ray-plugin", "plugin_opts": "server;tls;host=cdn.example.com",
	}
	p := parseSIP008(mustJSON(t, map[string]any{"version": 1, "servers": []any{full}}))
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("got %+v", p)
	}
	s := p.Servers[0]
	if s.Protocol != Shadowsocks || s.Name != "Tokyo 1" || s.Host != "jp1.example.com" || s.Port != 8388 ||
		s.Method != "aes-256-gcm" || s.Password != "pw" || s.Plugin != "v2ray-plugin" || s.PluginOpts != "server;tls;host=cdn.example.com" {
		t.Errorf("got %+v", s)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(s.Raw), &raw); err != nil || raw["remarks"] != "Tokyo 1" {
		t.Errorf("raw = %q", s.Raw)
	}
}

func TestSIP008Rejects(t *testing.T) {
	for _, raw := range []string{"ss://x@h:1#a", `[{"server":"h"}]`, "{not json", "{}", `{"servers": {"a": 1}}`, `{"servers":[{}]}`, `{"servers":[]}`} {
		if parseSIP008(raw) != nil {
			t.Errorf("%q matched", raw)
		}
	}
}

func TestSIP008NameFallbackAndRequiredFields(t *testing.T) {
	base := map[string]any{"server": "h.example.com", "server_port": 8388, "password": "pw", "method": "aes-256-gcm"}
	drop := func(k string) map[string]any {
		m := map[string]any{}
		for kk, v := range base {
			if kk != k {
				m[kk] = v
			}
		}
		return m
	}
	p := parseSIP008(mustJSON(t, map[string]any{"servers": []any{drop("server"), drop("server_port"), drop("password"), drop("method"), base}}))
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "h.example.com:8388" || len(p.Skipped) != 4 {
		t.Fatalf("got %+v", p)
	}
	if p.Servers[0].Plugin != "" || p.Servers[0].PluginOpts != "" {
		t.Errorf("absent plugin fields were filled: %+v", p.Servers[0])
	}
}
