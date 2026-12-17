package domain

import (
	"regexp"
	"strings"
)

// Credentials names the secret-bearing fields of a server, keyed by a label
// that means something to a person reading a redacted view.
//
// It is a function of the protocol rather than a list of field names, because
// the same struct field is a secret in one protocol and not in another: `user`
// is a login for SSH and a proxy account for SOCKS, but `uuid` is the whole
// credential for VLESS and half of one for TUIC.
func Credentials(s *Server) map[string]string {
	out := map[string]string{}
	add := func(label, value string) {
		if value != "" {
			out[label] = value
		}
	}
	switch s.Protocol {
	case VLESS:
		add("uuid", s.UUID)
	case VMess:
		add("uuid", s.UUID)
	case Trojan, AnyTLS, ShadowTLS:
		add("password", s.Password)
	case Shadowsocks:
		add("password", s.Password)
		add("pluginOpts", s.PluginOpts) // obfs plugins carry keys in here
	case SSR:
		add("password", s.Password)
	case Snell:
		add("psk", s.PSK)
	case Mieru:
		add("user", s.User)
		add("password", s.Password)
	case Hysteria:
		add("auth", s.AuthPayload)
		add("obfs", s.Obfs) // hysteria 1's obfs string is a shared secret
	case Hysteria2:
		add("password", s.Password)
		add("obfsPassword", s.ObfsPassword)
	case TUIC:
		add("uuid", s.UUID)
		add("password", s.Password)
	case WireGuard:
		add("privateKey", s.PrivateKey)
		add("preSharedKey", s.PreSharedKey)
	case SSH:
		add("user", s.User)
		add("password", s.Password)
		add("privateKey", s.PrivateKey)
	case SOCKS, HTTP:
		add("user", s.User)
		add("password", s.Password)
	case Naive:
		add("username", s.Username)
		add("password", s.Password)
		// A header can carry a credential (Proxy-Authorization), so the values
		// are secrets; the names are not.
		for name, value := range s.ExtraHeaders {
			add("header:"+name, value)
		}
	case OpenVPN:
		add("username", s.Username)
		add("password", s.Password)
		add("key", s.Key)
		add("tlsCrypt", s.TLSCrypt)
	}
	// mKCP's seed encrypts the stream: a secret of the transport, whatever
	// protocol rides it.
	if s.Transport != nil {
		add("seed", s.Transport.Seed)
	}
	return out
}

// Redacted is what a secret is replaced with. A fixed marker rather than an
// empty string, so a redacted view cannot be mistaken for a server that has no
// credential — which is a real state for hysteria 1 and an anonymous SOCKS.
const Redacted = "‹redacted›"

// Redact copies a server with every credential replaced, including the raw URI
// the credentials came in. Use it for anything that leaves the process: a
// listing, a diagnostic bundle, a log line, an error message quoting a link.
//
// The peer public key and the endpoint are not secrets and stay: without them
// a redacted view cannot be matched against a server the user is looking at.
func Redact(s *Server) *Server {
	c := *s
	if c.Raw != "" {
		c.Raw = Redacted
	}
	// An OpenVPN profile keeps what mihomo cannot run verbatim, and that can be
	// a whole tls-auth or tls-crypt-v2 block with its key. A copy, so the
	// original server keeps its entries.
	if len(c.Unrunnable) > 0 {
		c.Unrunnable = make([]string, len(s.Unrunnable))
		for i, entry := range s.Unrunnable {
			c.Unrunnable[i] = RedactOVPNText(entry)
		}
	}
	if len(c.ExtraHeaders) > 0 {
		c.ExtraHeaders = make(map[string]string, len(s.ExtraHeaders))
		for name := range s.ExtraHeaders {
			c.ExtraHeaders[name] = Redacted
		}
	}
	for label := range Credentials(s) {
		switch label {
		case "uuid":
			c.UUID = Redacted
		case "password":
			c.Password = Redacted
		case "user":
			c.User = Redacted
		case "auth":
			c.AuthPayload = Redacted
		case "obfs":
			c.Obfs = Redacted
		case "obfsPassword":
			c.ObfsPassword = Redacted
		case "privateKey":
			c.PrivateKey = Redacted
		case "preSharedKey":
			c.PreSharedKey = Redacted
		case "pluginOpts":
			c.PluginOpts = Redacted
		case "psk":
			c.PSK = Redacted
		case "username":
			c.Username = Redacted
		case "key":
			c.Key = Redacted
		case "tlsCrypt":
			c.TLSCrypt = Redacted
		case "seed":
			// A copy, so the original server keeps its transport.
			t := *s.Transport
			t.Seed = Redacted
			c.Transport = &t
		}
	}
	return &c
}

// ContainsSecret reports whether text quotes any of this server's credentials.
// The redaction tests use it, and so does anything that has to prove a
// diagnostic bundle is safe to attach to an issue.
func ContainsSecret(s *Server, text string) bool {
	for _, value := range Credentials(s) {
		// A one-character credential would match everywhere and prove nothing.
		if len(value) >= 2 && strings.Contains(text, value) {
			return true
		}
	}
	return false
}

var (
	// A pasted .ovpn carries its certificates, keys and login in inline blocks.
	// The tls-crypt key has no PEM-looking tail, so whole blocks go, and any
	// stray PEM body after them.
	ovpnSecretOpenRe = regexp.MustCompile(`(?i)<(ca|cert|key|tls-crypt|tls-auth|tls-crypt-v2)>`)
	ovpnLoginRe      = regexp.MustCompile(`(?i)<auth-user-pass>([\s\S]*?)(</auth-user-pass>|$)`)
	// A PEM that never ends is masked to the end of the text.
	pemBodyRe = regexp.MustCompile(`-----BEGIN [^\r\n]+?-----[\s\S]*?(?:-----END [^\r\n]+?-----|$)`)
)

// RedactOVPNText masks what a pasted .ovpn (or a diagnostic quoting one) holds:
// the body of every certificate and key block, the password of an inline login
// and any PEM body outside a block. The login's username and every directive
// stay, so the text is still readable. It mirrors the OpenVPN part of redact()
// in the extension's diagnostics.ts.
func RedactOVPNText(text string) string {
	var out strings.Builder
	copied := 0
	for {
		blk, ok := nextOvpnBlock(text, copied, ovpnSecretOpenRe)
		if !ok {
			break
		}
		out.WriteString(text[copied:blk.bodyStart] + Redacted + text[blk.bodyEnd:blk.end])
		copied = blk.end
	}
	out.WriteString(text[copied:])
	masked := ovpnLoginRe.ReplaceAllStringFunc(out.String(), func(m string) string {
		parts := ovpnLoginRe.FindStringSubmatch(m)
		seenUser := false
		lines := strings.Split(parts[1], "\n")
		for i, l := range lines {
			if strings.TrimSpace(l) == "" {
				continue
			}
			if !seenUser {
				seenUser = true
				continue
			}
			lines[i] = Redacted
		}
		return "<auth-user-pass>" + strings.Join(lines, "\n") + parts[2]
	})
	return pemBodyRe.ReplaceAllString(masked, Redacted)
}
