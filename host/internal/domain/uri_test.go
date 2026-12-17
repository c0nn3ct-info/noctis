package domain

import (
	"reflect"
	"strings"
	"testing"
)

// mustParse parses a link that is expected to be good.
func mustParse(t *testing.T, uri string) *Server {
	t.Helper()
	s, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI(%q): %v", uri, err)
	}
	return s
}

// wantErr parses a link that is expected to be rejected, and checks the reason
// names the actual problem rather than saying "invalid".
func wantErr(t *testing.T, uri, contains string) {
	t.Helper()
	s, err := ParseURI(uri)
	if err == nil {
		t.Fatalf("ParseURI(%q) succeeded: %+v", uri, s)
	}
	var pe *ParseError
	if !asParseError(err, &pe) {
		t.Fatalf("ParseURI(%q) returned %T, want *ParseError", uri, err)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Errorf("ParseURI(%q) = %q, want it to mention %q", uri, err, contains)
	}
}

func asParseError(err error, target **ParseError) bool {
	pe, ok := err.(*ParseError)
	if ok {
		*target = pe
	}
	return ok
}

func TestExtractURIKeepsSSRWhole(t *testing.T) {
	// `ssr` must win over `ss` so the link is not cut after two letters.
	uri := ssrFullURI
	got := extractURIs("Your key: " + uri)
	if len(got) != 1 || got[0] != uri {
		t.Errorf("got %v, want the whole ssr link", got)
	}
}

func TestParseURIDispatch(t *testing.T) {
	wantErr(t, "example.com:443", "missing scheme")
	wantErr(t, "ftp://example.com:21", "unsupported protocol: ftp")
	// OpenVPN gets its own sentence: no core has an outbound for it, and
	// "unsupported protocol" would read as a gap noctis might close.
	wantErr(t, "openvpn://example.com:1194", "OpenVPN")
}

// Every parse assigns an id, a fingerprint and an unsupported verdict in one
// place, so a parser cannot forget one.
func TestParseURIFillsCommonFields(t *testing.T) {
	s := mustParse(t, "trojan://pw@t.example:443#T")
	if len(s.ID) != 36 {
		t.Errorf("id = %q, want a UUID", s.ID)
	}
	if s.Fingerprint == "" {
		t.Error("no fingerprint")
	}
	if len(s.Unsupported) != 0 {
		t.Errorf("unsupported = %v, want none", s.Unsupported)
	}
}

func TestParseURISocks5h(t *testing.T) {
	s := mustParse(t, "socks5h://u:p@h.example.com:1080")
	if s.Protocol != SOCKS || s.SocksVersion != "5" {
		t.Fatalf("got protocol=%q version=%q", s.Protocol, s.SocksVersion)
	}
	if s.User != "u" || s.Password != "p" || s.Host != "h.example.com" || s.Port != 1080 {
		t.Errorf("got %+v", s)
	}
}

func TestParseURIPlainProxy(t *testing.T) {
	s := mustParse(t, "proxy.example.com:8080:user:pass")
	if s.Protocol != HTTP || s.User != "user" {
		t.Fatalf("got %+v", s)
	}
	if s.Host != "proxy.example.com" || s.Port != 8080 || s.Password != "pass" {
		t.Errorf("got %+v", s)
	}
}

func TestSupportedSchemes(t *testing.T) {
	got := SupportedSchemes()
	if len(got) != len(parsers) {
		t.Fatalf("got %d schemes, want %d", len(got), len(parsers))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1] > got[i] {
			t.Fatalf("not sorted: %v", got)
		}
	}
	// Every alias must resolve, or a link that works in one client fails here.
	for _, alias := range []string{"hy2", "wg", "socks4a", "https"} {
		if _, ok := parsers[alias]; !ok {
			t.Errorf("alias %q is missing", alias)
		}
	}
}

// --- headers ---------------------------------------------------------------

func TestHeaderRejections(t *testing.T) {
	cases := []struct{ uri, want string }{
		{"trojan://pw@:443", "missing host"},
		{"trojan://pw@t.example", "missing port"},
		{"trojan://pw@t.example:0", "invalid port"},
		{"trojan://pw@t.example:70000", "invalid port"},
		{"trojan://pw@t.example:443\x7f", "invalid URI"},
		{"trojan://t.example:443", "missing password"},
	}
	for _, tc := range cases {
		wantErr(t, tc.uri, tc.want)
	}
}

func TestHeaderIPv6(t *testing.T) {
	s := mustParse(t, "trojan://pw@[2001:db8::1]:443")
	if s.Host != "2001:db8::1" {
		t.Errorf("host = %q, want the literal without brackets", s.Host)
	}
	// The default name puts the brackets back, because host:port without them
	// is ambiguous.
	if s.Name != "[2001:db8::1]:443" {
		t.Errorf("name = %q", s.Name)
	}
	if s.Endpoint() != "[2001:db8::1]:443" {
		t.Errorf("endpoint = %q", s.Endpoint())
	}
}

func TestFragmentNames(t *testing.T) {
	cases := []struct{ fragment, want string }{
		{"#Simple", "Simple"},
		{"#%F0%9F%87%B3%F0%9F%87%B1%20NL", "🇳🇱 NL"},
		// A doubled marker: the extra # is a panel quirk, not a name.
		{"##1 NL", "1 NL"},
		// Happ appends a per-server description after the name.
		{"#NL?serverDescription=eyJhIjoxfQ", "NL"},
		// A question mark that is not a parameter assignment stays in the name.
		{"#Which one?", "Which one?"},
		{"#  padded  ", "padded"},
		// A stray percent is not worth failing an entry over.
		{"#100%", "100%"},
		{"", "t.example:443"},
	}
	for _, tc := range cases {
		s := mustParse(t, "trojan://pw@t.example:443"+tc.fragment)
		if s.Name != tc.want {
			t.Errorf("fragment %q -> name %q, want %q", tc.fragment, s.Name, tc.want)
		}
	}
}

// --- query string ----------------------------------------------------------

func TestQueryDecoding(t *testing.T) {
	q := parseQuery("a=1&b=x%20y&c&d=%zz&e=a+b&&f=1;g=2")
	if got := q.get("a"); got != "1" {
		t.Errorf("a = %q", got)
	}
	if got := q.get("b"); got != "x y" {
		t.Errorf("b = %q", got)
	}
	// A key with no `=` is present with an empty value, which is how
	// `?insecure` alone has to read.
	if !q.has("c") || q.get("c") != "" {
		t.Errorf("c: has=%v value=%q", q.has("c"), q.get("c"))
	}
	// A malformed escape costs that one value, not the whole query.
	if got := q.get("d"); got != "%zz" {
		t.Errorf("d = %q, want the raw text back", got)
	}
	if got := q.get("e"); got != "a b" {
		t.Errorf("e = %q", got)
	}
	// A legacy `;` separator: keep what precedes it rather than rejecting the
	// query the way net/url does.
	if got := q.get("f"); got != "1" {
		t.Errorf("f = %q", got)
	}
	if q.has("g") {
		t.Error("g should not survive the legacy separator")
	}
	if got := q.get("missing"); got != "" {
		t.Errorf("missing = %q", got)
	}
}

func TestQueryFallbackKeys(t *testing.T) {
	q := parseQuery("peer=b.com")
	if got := q.get("sni", "peer"); got != "b.com" {
		t.Errorf("got %q, want the second spelling to answer", got)
	}
	q = parseQuery("sni=a.com&peer=b.com")
	if got := q.get("sni", "peer"); got != "a.com" {
		t.Errorf("got %q, want the first spelling to win", got)
	}
}

func TestQueryBoolishAndInt(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE", "yes"} {
		if !parseQuery("insecure=" + v).boolish("insecure") {
			t.Errorf("%q should read as true", v)
		}
	}
	for _, v := range []string{"0", "false", "", "maybe"} {
		if parseQuery("insecure=" + v).boolish("insecure") {
			t.Errorf("%q should not read as true", v)
		}
	}
	if got := parseQuery("up=100").positiveInt("up"); got != 100 {
		t.Errorf("up = %d", got)
	}
	// Nonsense and negatives read as absent rather than failing the entry.
	for _, raw := range []string{"up=abc", "up=-5", "up=0", ""} {
		if got := parseQuery(raw).positiveInt("up"); got != 0 {
			t.Errorf("%q -> %d, want 0", raw, got)
		}
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(" h2 , http/1.1 ,, "); !reflect.DeepEqual(got, []string{"h2", "http/1.1"}) {
		t.Errorf("got %v", got)
	}
	if got := splitList(""); got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

// --- base64 ----------------------------------------------------------------

func TestTryDecodeBase64(t *testing.T) {
	cases := []struct {
		in    string
		want  string
		ok    bool
		about string
	}{
		{"aGVsbG8=", "hello", true, "standard, padded"},
		{"aGVsbG8", "hello", true, "standard, unpadded"},
		{"YS9iP2M-ZA", "a/b?c>d", true, "url-safe alphabet"},
		{"aGVs\nbG8=", "hello", true, "whitespace is stripped"},
		{"", "", false, "empty"},
		{"   ", "", false, "whitespace only"},
		{"not base64!", "", false, "characters outside the alphabet"},
		{"a", "", false, "a length no padding can fix"},
	}
	for _, tc := range cases {
		got, ok := TryDecodeBase64(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: TryDecodeBase64(%q) = (%q,%v), want (%q,%v)", tc.about, tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// --- sentinels -------------------------------------------------------------

func TestSentinels(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "[::]", " 0.0.0.0 "} {
		if !IsSentinel(&Server{Host: host}) {
			t.Errorf("%q should read as a sentinel", host)
		}
	}
	if IsSentinel(&Server{Host: "1.2.3.4"}) {
		t.Error("a real address is not a sentinel")
	}
	cases := map[string]SentinelHint{
		"Limit of devices reached": SentinelHWID,
		"App not supported":        SentinelNoServers,
		"Something else":           SentinelUnknown,
	}
	for name, want := range cases {
		if got := HintForSentinel(name); got != want {
			t.Errorf("%q -> %q, want %q", name, got, want)
		}
	}
}

func TestSemver2(t *testing.T) {
	major, minor, ok := Semver2("sing-box version 1.12.4")
	if !ok || major != 1 || minor != 12 {
		t.Errorf("got %d.%d ok=%v", major, minor, ok)
	}
	if _, _, ok := Semver2("unknown"); ok {
		t.Error("an unparseable banner must report that it is unparseable")
	}
}

// Userinfo that is neither a `method:password` pair nor base64 is decoded as
// percent-escaped text, which then fails on the missing colon.
func TestShadowsocksUserinfoOutsideBase64Alphabet(t *testing.T) {
	wantErr(t, "ss://no-colon!@1.2.3.4:8388", "malformed userinfo")
}

func TestQuerySkipsEmptyPairs(t *testing.T) {
	q := parseQuery(";a=1")
	if len(q) != 0 {
		t.Errorf("got %v, want nothing", q)
	}
}

func TestParseURIPlainProxyKeepsAtInPassword(t *testing.T) {
	s, err := ParseURI("user:p@ss@proxy.example.com:8080")
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	if s.Protocol != HTTP || s.User != "user" || s.Password != "p@ss" || s.Host != "proxy.example.com" || s.Port != 8080 {
		t.Fatalf("got %s %q %q %s:%d", s.Protocol, s.User, s.Password, s.Host, s.Port)
	}
}
