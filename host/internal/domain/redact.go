package domain

import "strings"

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
