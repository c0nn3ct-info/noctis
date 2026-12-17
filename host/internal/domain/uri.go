package domain

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ParseError is what every parser returns for input it will not accept. One
// type, so a caller importing a list of a thousand lines can count the failures
// without matching on strings.
type ParseError struct{ msg string }

func (e *ParseError) Error() string { return e.msg }

func parseErr(format string, args ...any) error {
	return &ParseError{msg: fmt.Sprintf(format, args...)}
}

// Parser is the signature every protocol parser has.
type Parser func(uri string) (*Server, error)

// parsers is the scheme registry. Aliases point at the same function, so
// `hy2://` and `hysteria2://` cannot drift apart.
var parsers = map[string]Parser{
	"vless":       parseVLESS,
	"vmess":       parseVMess,
	"trojan":      parseTrojan,
	"ssr":         parseSSR,
	"mierus":      parseMieru,
	"naive+https": parseNaive,
	"naive+quic":  parseNaive,
	"ss":          parseShadowsocks,
	"hysteria2":   parseHysteria2,
	"hy2":         parseHysteria2,
	"hysteria":    parseHysteria,
	"tuic":        parseTUIC,
	"wireguard":   parseWireGuard,
	"wg":          parseWireGuard,
	"anytls":      parseAnyTLS,
	"shadowtls":   parseShadowTLS,
	"ssh":         parseSSH,
	"socks":       parseSOCKS,
	"socks5":      parseSOCKS,
	"socks5h":     parseSOCKS,
	"socks4":      parseSOCKS,
	"socks4a":     parseSOCKS,
	"http":        parseHTTP,
	"https":       parseHTTP,
}

var schemeRe = regexp.MustCompile(`^([a-zA-Z0-9+-]+)://`)

// ParseURI turns one share link into a server.
func ParseURI(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	// `host:port:user:pass` and `user:pass@host:port` carry no scheme: they are
	// read as the http:// link they stand for.
	if plain, ok := plainProxyURI(trimmed); ok {
		trimmed = plain
	}
	m := schemeRe.FindStringSubmatch(trimmed)
	if m == nil {
		return nil, parseErr("missing scheme")
	}
	scheme := strings.ToLower(m[1])
	if scheme == "openvpn" {
		return nil, parseErr("OpenVPN is added from a .ovpn file, not a link")
	}
	fn, ok := parsers[scheme]
	if !ok {
		return nil, parseErr("unsupported protocol: %s", scheme)
	}
	s, err := fn(trimmed)
	if err != nil {
		return nil, err
	}
	// One place decides these, so a parser cannot forget them.
	s.ID = newID()
	s.Unsupported = UnsupportedReasons(s)
	s.Fingerprint = FingerprintOf(s)
	return s, nil
}

// SupportedSchemes lists every scheme ParseURI accepts, sorted.
func SupportedSchemes() []string {
	out := make([]string, 0, len(parsers))
	for k := range parsers {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// header is what every URI-shaped link has in common.
type header struct {
	url  *url.URL
	q    query
	host string
	port int
	name string
	raw  string
}

// parseHeader splits one share link into the parts every parser needs.
//
// The fragment is taken off before net/url sees it: the display name goes
// through rules of its own (§cleanFragmentName), and url.Parse would hand back
// a fragment already decoded past the point where those rules can be applied.
func parseHeader(uri, expectScheme string) (header, error) {
	trimmed := strings.TrimSpace(uri)
	body, rawFragment, _ := strings.Cut(trimmed, "#")

	u, err := url.Parse(body)
	if err != nil {
		return header{}, parseErr("invalid URI: %v", err)
	}
	if expectScheme != "" && !strings.EqualFold(u.Scheme, expectScheme) {
		return header{}, parseErr("not a %s URI", expectScheme)
	}
	host := u.Hostname() // already unbracketed for IPv6 literals
	if host == "" {
		return header{}, parseErr("missing host")
	}
	rawPort := u.Port()
	if rawPort == "" {
		return header{}, parseErr("missing port")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return header{}, parseErr("invalid port")
	}
	name := cleanFragmentName(rawFragment)
	if name == "" {
		name = JoinHostPort(host, port)
	}
	return header{url: u, q: parseQuery(u.RawQuery), host: host, port: port, name: name, raw: trimmed}, nil
}

// username and password read the userinfo, already percent-decoded.
func (h header) username() string {
	if h.url.User == nil {
		return ""
	}
	return h.url.User.Username()
}

func (h header) password() string {
	if h.url.User == nil {
		return ""
	}
	p, _ := h.url.User.Password()
	return p
}

// query is a parsed query string. Values are decoded best-effort: a stray `%`
// in a subscription's `path` should cost that one escape, not the whole entry,
// which is what net/url.ParseQuery's all-or-nothing error would do.
type query map[string][]string

func parseQuery(raw string) query {
	q := query{}
	for raw != "" {
		var pair string
		pair, raw, _ = strings.Cut(raw, "&")
		if pair == "" {
			continue
		}
		if i := strings.IndexByte(pair, ';'); i >= 0 {
			// A `;` separator is legacy and ambiguous; net/url rejects the whole
			// query for it. Keep the part before it and drop the rest, which is
			// what a browser does with `?a=1;b=2`.
			pair = pair[:i]
			if pair == "" {
				continue
			}
		}
		key, value, _ := strings.Cut(pair, "=")
		q[unescape(key)] = append(q[unescape(key)], unescape(value))
	}
	return q
}

// unescape decodes one query component, falling back to the raw text when the
// escaping is malformed.
func unescape(s string) string {
	if out, err := url.QueryUnescape(s); err == nil {
		return out
	}
	return strings.ReplaceAll(s, "+", " ")
}

// get returns the first value for the first key that is present, so the many
// spellings panels use (`sni` or `peer`, `insecure` or `allowInsecure`) read as
// one lookup.
func (q query) get(keys ...string) string {
	for _, k := range keys {
		if vs, ok := q[k]; ok && len(vs) > 0 {
			return vs[0]
		}
	}
	return ""
}

func (q query) has(key string) bool {
	_, ok := q[key]
	return ok
}

// boolish reads the several ways a share link spells "yes".
func (q query) boolish(keys ...string) bool {
	v := strings.ToLower(q.get(keys...))
	return v == "1" || v == "true" || v == "yes"
}

// positiveInt reads a bandwidth or MTU hint. Zero means absent or nonsense; a
// negative or unparseable megabit figure is not worth failing an entry over.
func (q query) positiveInt(keys ...string) int {
	n, err := strconv.Atoi(strings.TrimSpace(q.get(keys...)))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// splitList reads a comma-separated parameter (alpn, address, reserved).
func splitList(v string) []string {
	if v == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var fragmentParamRe = regexp.MustCompile(`\?[A-Za-z][\w-]*=.*$`)

// cleanFragmentName turns a URI fragment into the name a list shows. Two panel
// quirks are normalised so noctis shows what other clients show:
//
//	##1 🇳🇱 Netherlands           a doubled marker; the extra # is not a name
//	#NL?serverDescription=base64  Happ appends a per-server description
//
// The cut at `?` only happens when what follows looks like a parameter
// assignment: a question mark inside a name is not a query string.
func cleanFragmentName(fragment string) string {
	if fragment == "" {
		return ""
	}
	name := fragmentParamRe.ReplaceAllString(fragment, "")
	name = strings.TrimLeft(name, "#")
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	return strings.TrimSpace(name)
}

// JoinHostPort brackets an IPv6 literal and leaves everything else alone.
func JoinHostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

var base64CharsRe = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)

// TryDecodeBase64 decodes a payload that may be standard or URL-safe base64,
// with or without padding. It returns false rather than an error: every caller
// treats "not base64" as "try the other shape", not as a failure.
func TryDecodeBase64(input string) (string, bool) {
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, input)
	if cleaned == "" {
		return "", false
	}
	normalized := strings.NewReplacer("-", "+", "_", "/").Replace(cleaned)
	for len(normalized)%4 != 0 {
		normalized += "="
	}
	if !base64CharsRe.MatchString(normalized) {
		return "", false
	}
	out, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return "", false
	}
	return string(out), true
}

// IsSentinel reports whether a server is a panel's placeholder rather than a
// real endpoint. Some panels answer an unauthorised client with an entry
// pointing at the unspecified address, named "Limit of devices reached" or
// similar; connecting to it would fail in a way that says nothing.
func IsSentinel(s *Server) bool {
	host := strings.TrimSpace(s.Host)
	return host == "0.0.0.0" || host == "::" || host == "[::]"
}

// SentinelHint classifies a sentinel by its name, so the UI can name the next
// step instead of showing a server that cannot work.
type SentinelHint string

const (
	SentinelHWID      SentinelHint = "hwid"
	SentinelNoServers SentinelHint = "no-servers"
	SentinelUnknown   SentinelHint = "unknown"
)

func HintForSentinel(name string) SentinelHint {
	n := strings.ToLower(name)
	if strings.Contains(n, "limit") && strings.Contains(n, "device") {
		return SentinelHWID
	}
	if strings.Contains(n, "not supported") {
		return SentinelNoServers
	}
	return SentinelUnknown
}

var semverRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// Semver3 is Semver2 with the patch level, for the one check that needs it.
func Semver3(v string) (major, minor, patch int, ok bool) {
	m := semverRe.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	patch, _ = strconv.Atoi(m[3])
	return major, minor, patch, true
}

// Semver2 pulls the major and minor out of a core's version banner.
func Semver2(v string) (major, minor int, ok bool) {
	m := semverRe.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return major, minor, true
}
