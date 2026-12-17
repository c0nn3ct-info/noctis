package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// A subscription payload is whatever a panel answered with: a URI list, the
// same list in base64, a sing-box config, an xray config (or an array of them),
// a SIP008 document, a Clash YAML. The chain below tries each in turn; the
// first that yields at least one entry wins.

// Limits a payload has to stay inside. Vars so the tests can lower them.
var (
	// MaxEntries caps the servers one payload may produce. A list past this
	// is a bug on the panel or an attack, and the rest of the program is not
	// built to render it.
	MaxEntries = 50_000
	// MaxDepth caps JSON/YAML nesting.
	MaxDepth = 64
)

// Payload is a parsed subscription body.
type Payload struct {
	// Format names the parser that matched, or "" when none did.
	Format string `json:"format,omitempty"`
	// Servers are the real entries; Sentinels the panel placeholders, kept
	// apart so a caller can say "the panel says the device limit is reached"
	// instead of "no servers".
	Servers   []*Server `json:"servers"`
	Sentinels []*Server `json:"sentinels,omitempty"`
	// Routing is the rule set the document carried, if it carried one.
	Routing *Routing `json:"routing,omitempty"`
	// Skipped explains every entry that did not become a server, without
	// quoting the entry: a subscription line is a credential.
	Skipped []string `json:"skipped,omitempty"`
}

// Empty reports whether nothing at all was recognised.
func (p *Payload) Empty() bool { return len(p.Servers)+len(p.Sentinels) == 0 }

// formatParser reads one shape. nil means "not this format"; a payload with no
// servers means the same thing to the chain.
type formatParser struct {
	name  string
	parse func(raw string) *Payload
}

// formats is the chain, in the order the extension tries them. URI lists come
// first because they are the common case and the cheapest to reject.
var formats = []formatParser{
	{"uri-list", parseURIList},
	{"base64", parseBase64URIList},
	{"sing-box", parseSingBoxJSON},
	{"xray", parseXrayJSON},
	{"sip008", parseSIP008},
	{"clash", parseClashYAML},
	{"wireguard-conf", parseWireGuardConf},
	{"openvpn-conf", parseOpenVPNPayload},
}

// SupportedFormats is the list a "no proxy entries" error names.
const SupportedFormats = "URI list / base64 / sing-box JSON / xray JSON / SIP008 / Clash YAML / WireGuard .conf / OpenVPN .ovpn"

// ParsePayload reads a subscription body. It never returns nil: an
// unrecognised body is an empty payload with Format "".
func ParsePayload(raw string) *Payload {
	return parsePayload(raw, 0)
}

func parsePayload(raw string, depth int) *Payload {
	// A .ovpn that was recognised but cannot be read says why; it is returned
	// when nothing else matches, instead of an empty "unrecognised" payload.
	var refused *Payload
	for _, f := range formats {
		p := f.parse(raw)
		if p != nil && len(p.Servers) > 0 {
			p.Format = f.name
			return finishPayload(p)
		}
		if p != nil && f.name == "openvpn-conf" && len(p.Skipped) > 0 {
			p.Format = f.name
			refused = p
		}
	}
	if refused != nil {
		return refused
	}
	// Some panels base64-wrap a JSON or YAML document rather than a URI
	// list; the base64 step above only covers the list case. One retry on the
	// decoded text, depth-capped so a payload that decodes to itself cannot
	// loop.
	if depth == 0 {
		if decoded, ok := TryDecodeBase64(strings.TrimSpace(raw)); ok && strings.TrimSpace(decoded) != strings.TrimSpace(raw) {
			if p := parsePayload(decoded, 1); !p.Empty() {
				return p
			}
		}
	}
	return &Payload{Servers: []*Server{}}
}

// finishPayload assigns identities, splits sentinels out and drops repeats.
//
// Repeats are decided by fingerprint, not by the bytes of the entry: panels
// repeat entries across pages, and the same tunnel under two names is one
// server in this library, as it is when the user adds it twice by hand.
func finishPayload(p *Payload) *Payload {
	seen := map[string]int{}
	real := make([]*Server, 0, len(p.Servers))
	var sentinels []*Server
	for i, s := range p.Servers {
		finish(s)
		if IsSentinel(s) {
			sentinels = append(sentinels, s)
			continue
		}
		if first, dup := seen[s.Fingerprint]; dup {
			p.Skipped = append(p.Skipped, fmt.Sprintf("entry %d is the same tunnel as entry %d", i+1, first+1))
			continue
		}
		seen[s.Fingerprint] = i
		real = append(real, s)
	}
	p.Servers, p.Sentinels = real, sentinels
	return p
}

// finish is the one place a server gets its identity, whichever parser built
// it, so no parser can forget.
func finish(s *Server) *Server {
	s.ID = newID()
	return Identify(s)
}

// Identify recomputes what is derived — the fingerprint and the unsupported
// reasons — and gives a server with no id one. For servers that arrive with an
// id worth keeping, such as a backup's.
func Identify(s *Server) *Server {
	if s.ID == "" {
		s.ID = newID()
	}
	s.Unsupported = UnsupportedReasons(s)
	s.Fingerprint = FingerprintOf(s)
	return s
}

// nameOr is the display name a document gave, or host:port when it gave none.
func nameOr(name, host string, port int) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	return JoinHostPort(host, port)
}

var (
	base64BlobRe = regexp.MustCompile(`^[A-Za-z0-9+/_-]+={0,2}$`)
	yamlKeyRe    = regexp.MustCompile(`(?m)^[\w-]+:\s`)
)

// DescribePayload says what a body that yielded nothing looked like. Knowing
// the shape turns "no proxy entries" into a one-line diagnosis: an HTML page is
// a login wall, a JSON object is a panel API answer, an empty body is a dead
// link.
func DescribePayload(raw, contentType string) string {
	t := strings.TrimSpace(raw)
	shape := "unrecognised text"
	switch {
	case t == "":
		shape = "empty body"
	case strings.HasPrefix(t, "["):
		shape = "JSON array"
	case strings.HasPrefix(t, "{"):
		shape = "JSON object"
	case strings.HasPrefix(t, "<"):
		shape = "HTML/XML page"
	case base64BlobRe.MatchString(strings.Join(strings.Fields(t), "")):
		shape = "base64 blob"
	case yamlKeyRe.MatchString(t):
		shape = "YAML document"
	}
	if contentType == "" {
		contentType = "none"
	}
	return fmt.Sprintf("%s, %d bytes, content-type: %s", shape, len(raw), contentType)
}
