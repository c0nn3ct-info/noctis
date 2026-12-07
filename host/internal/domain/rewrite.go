package domain

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// Rewriting a share link after its server was edited by hand (§5.7).
//
// A stored server is a parsed link, and noctis has no serialiser from a server
// back to one. Writing thirteen of them would be a second reading of every
// protocol, and a field one of them forgot would produce a link that connects
// somewhere the server does not — the worst possible failure for a value whose
// whole purpose is to be pasted somewhere else.
//
// So this does not serialise. It edits the link the panel actually sent, in
// place, replacing only the parts an edit can change: the credential, the host,
// the port and the name. Everything else — the query, its ordering, its unknown
// tokens, its spelling of `sni` versus `peer` — is carried through byte for
// byte, because it is not this code's business to have an opinion about it.
//
// The one query token it does touch is a credential that lives there rather than
// in the userinfo: ssh keeps its private key in `private_key`, so the ssh path
// rewrites that one value (rewriteSSH) while still carrying the rest of the query
// verbatim. The rule is unchanged — the credential the editor corrects is the
// credential the link gets — only where the protocol keeps it differs.
//
// The guarantee is checked rather than asserted: RewriteURI's tests parse the
// result and compare it, field by field, against the server that produced it.

// RewriteURI returns raw with its endpoint, credential and name replaced by the
// server's. It reports false when the link's shape is one it will not edit
// blind, which the caller must treat as "there is no link for this server any
// more" rather than as "the old one still describes it".
func RewriteURI(raw string, s *Server) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || s == nil {
		return "", false
	}
	switch s.Protocol {
	case Shadowsocks:
		return rewriteShadowsocks(raw, s)
	case SSH:
		return rewriteSSH(raw, s)
	case VMess:
		if body := afterScheme(raw); body != "" && !strings.Contains(cutAt(body, "?#"), "@") {
			return rewriteVMessJSON(raw, s)
		}
	}
	return rewriteStandard(raw, s)
}

// afterScheme is everything past "scheme://", or "" when there is no scheme.
func afterScheme(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		return raw[i+3:]
	}
	return ""
}

// cutAt truncates at the first of the given delimiters.
func cutAt(s, delims string) string {
	if i := strings.IndexAny(s, delims); i >= 0 {
		return s[:i]
	}
	return s
}

// rewriteStandard handles the shape almost every protocol uses:
// scheme://credential@host:port?query#name. Only the userinfo, the authority
// and the fragment are touched.
func rewriteStandard(raw string, s *Server) (string, bool) {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || scheme == "" {
		return "", false
	}
	body, fragment := rest, ""
	if i := strings.Index(rest, "#"); i >= 0 {
		body, fragment = rest[:i], rest[i:]
	}
	authority, query := body, ""
	if i := strings.IndexAny(body, "?"); i >= 0 {
		authority, query = body[:i], body[i:]
	}
	_ = authority // the old authority is replaced wholesale
	_ = fragment  // the old name likewise

	userinfo, ok := credentialFor(s)
	if !ok {
		return "", false
	}
	out := scheme + "://"
	if userinfo != "" {
		out += userinfo + "@"
	}
	out += hostPortLiteral(s.Host, s.Port) + query
	if s.Name != "" {
		out += "#" + url.PathEscape(s.Name)
	}
	return out, true
}

// rewriteSSH edits an ssh link. Its credential is split — the user and password
// are userinfo, but the private key rides in the query as `private_key`. The
// standard rewrite touches only the header, so a corrected key would never reach
// the link; here the one query parameter that is the credential is rewritten
// too, while every other parameter is still carried byte for byte. This is the
// same principle as wireguard, whose key is userinfo: the credential the editor
// exists to correct is the credential the link gets, wherever the protocol keeps
// it.
func rewriteSSH(raw string, s *Server) (string, bool) {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || scheme == "" {
		return "", false
	}
	// Only the query is read from the old link; the authority and the name are
	// replaced from the server.
	body := cutAt(rest, "#")
	query := ""
	if _, after, ok := strings.Cut(body, "?"); ok {
		query = after
	}
	userinfo, ok := credentialFor(s)
	if !ok {
		return "", false
	}
	out := scheme + "://"
	if userinfo != "" {
		out += userinfo + "@"
	}
	out += hostPortLiteral(s.Host, s.Port)
	if q := replaceQueryValue(query, s.PrivateKey, "private_key", "privateKey"); q != "" {
		out += "?" + q
	}
	if s.Name != "" {
		out += "#" + url.PathEscape(s.Name)
	}
	return out, true
}

// replaceQueryValue rewrites the value of the first parameter whose key is one
// of names, percent-encoding the new value, and carries every other parameter —
// its order, its spelling, its own escaping — unchanged. A query with none of
// the names is returned untouched.
func replaceQueryValue(rawQuery, value string, names ...string) string {
	if rawQuery == "" {
		return ""
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	parts := strings.Split(rawQuery, "&")
	for i, p := range parts {
		key, _, hasEq := strings.Cut(p, "=")
		if !hasEq || !want[unescape(key)] {
			continue
		}
		parts[i] = key + "=" + url.QueryEscape(value)
		break
	}
	return strings.Join(parts, "&")
}

// credentialFor is the userinfo a protocol carries, percent-escaped. A protocol
// whose credential this does not know is refused rather than guessed at: a link
// with the wrong userinfo is worse than no link.
func credentialFor(s *Server) (string, bool) {
	esc := func(v string) string { return url.PathEscape(v) }
	pair := func(a, b string) string {
		if b == "" {
			return esc(a)
		}
		return esc(a) + ":" + esc(b)
	}
	switch s.Protocol {
	case VLESS, VMess:
		return esc(s.UUID), s.UUID != ""
	case TUIC:
		return pair(s.UUID, s.Password), s.UUID != ""
	case Trojan, Hysteria2, Hysteria, AnyTLS, ShadowTLS:
		return esc(s.Password), s.Password != ""
	case SSH, SOCKS, HTTP:
		// These may be anonymous, which is a userinfo of nothing at all.
		if s.User == "" && s.Password == "" {
			return "", true
		}
		return pair(s.User, s.Password), true
	case WireGuard:
		// A wireguard link's userinfo is its private key. The peer key, the
		// local address and the rest are query parameters, and stay where the
		// panel put them.
		return esc(s.PrivateKey), s.PrivateKey != ""
	}
	return "", false
}

// hostPortLiteral writes an authority, bracketing an IPv6 literal.
func hostPortLiteral(host string, port int) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return host + ":" + strconv.Itoa(port)
}

// rewriteShadowsocks edits an ss link. Its userinfo is `method:password`, in
// one of three spellings, and the one the panel used is the one written back:
// a client that only reads base64 should not be handed a plain link because
// noctis edited a port.
func rewriteShadowsocks(raw string, s *Server) (string, bool) {
	if s.Method == "" || s.Password == "" {
		return "", false
	}
	body := afterScheme(raw)
	if body == "" {
		return "", false
	}
	body, _, _ = strings.Cut(body, "#")
	body, rawQuery, hasQuery := strings.Cut(body, "?")
	query := ""
	if hasQuery {
		query = "?" + rawQuery
	}
	userinfo := s.Method + ":" + s.Password
	out := "ss://"
	switch {
	case !strings.Contains(body, "@"):
		// The legacy whole-payload form: method:password@host:port, base64.
		out += encodeBase64(userinfo + "@" + hostPortLiteral(s.Host, s.Port))
	case isBase64Userinfo(body):
		out += encodeBase64(userinfo) + "@" + hostPortLiteral(s.Host, s.Port)
	default:
		out += url.PathEscape(s.Method) + ":" + url.PathEscape(s.Password) +
			"@" + hostPortLiteral(s.Host, s.Port)
	}
	out += query
	if s.Name != "" {
		out += "#" + url.PathEscape(s.Name)
	}
	return out, true
}

// isBase64Userinfo reports whether the part before the @ was base64 rather than
// a written-out method:password.
func isBase64Userinfo(body string) bool {
	userinfo, _, _ := strings.Cut(body, "@")
	if strings.Contains(userinfo, ":") {
		return false
	}
	_, ok := TryDecodeBase64(userinfo)
	return ok
}

// encodeBase64 writes the URL-safe unpadded form panels use.
func encodeBase64(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

// rewriteVMessJSON edits the v2rayN form: a base64 JSON object. The object is
// decoded, the four fields an edit can change are set, and it is re-encoded —
// so every key the panel put in it that noctis does not read survives.
func rewriteVMessJSON(raw string, s *Server) (string, bool) {
	if s.UUID == "" {
		return "", false
	}
	body := cutAt(afterScheme(raw), "?#")
	decoded, ok := TryDecodeBase64(body)
	if !ok {
		return "", false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(decoded), &fields); err != nil {
		return "", false
	}
	set := func(key string, value any) {
		b, err := json.Marshal(value)
		if err == nil {
			fields[key] = b
		}
	}
	set("add", s.Host)
	set("id", s.UUID)
	set("ps", s.Name)
	// Panels quote the port as often as not; whichever the original used is
	// what goes back, so a reader that only accepts one still reads it.
	if _, quoted := fields["port"]; quoted && strings.HasPrefix(string(fields["port"]), `"`) {
		set("port", strconv.Itoa(s.Port))
	} else {
		set("port", s.Port)
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return "", false
	}
	return "vmess://" + encodeBase64(string(out)), true
}
