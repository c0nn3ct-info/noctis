package privileged

import (
	"fmt"
	"net"
)

// The typed specs a client passes for each op. They are deliberately small and
// hold no paths, no argv and no URLs (§4.5): the broker re-validates every value
// and generates the real core config itself, so a compromised or buggy client
// cannot make it run an arbitrary binary or write an arbitrary file.

// ScopeSpec names what a lease is for, so the broker can refuse a proxy op under
// a tun scope and the reverse.
type ScopeSpec struct {
	Kind string `json:"kind"` // "proxy" | "tun"
}

// Validate checks the kind is one the broker knows.
func (s ScopeSpec) Validate() error {
	if s.Kind != "proxy" && s.Kind != "tun" {
		return fmt.Errorf("scope kind %q is not proxy or tun", s.Kind)
	}
	return nil
}

// ProxySpec is what proxy.apply points the machine's settings at: a loopback
// HTTP endpoint and the hosts to bypass. It is HTTP, not SOCKS, because that is
// what the OS proxy settings speak.
type ProxySpec struct {
	HTTPHost string   `json:"httpHost"`
	HTTPPort int      `json:"httpPort"`
	Bypass   []string `json:"bypass,omitempty"`
}

// Validate checks the endpoint is a loopback host and a real port. The broker
// only ever points the machine at its own listener, so a non-loopback host is a
// bug or an attack, not a valid request.
func (s ProxySpec) Validate() error {
	ip := net.ParseIP(s.HTTPHost)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("proxy host %q is not a loopback address", s.HTTPHost)
	}
	if s.HTTPPort < 1 || s.HTTPPort > 65535 {
		return fmt.Errorf("proxy port %d is out of range", s.HTTPPort)
	}
	return nil
}

// Upstream is a loopback SOCKS endpoint and the credentials it takes. It names
// both directions of mode 3: the session's own inbound the capture hands the
// machine's traffic to, and the broker's gateway the session's core dials out
// through. The host is always 127.0.0.1 and is never sent, so a spec cannot
// point the capture anywhere but this machine.
type Upstream struct {
	Port int    `json:"port"`
	User string `json:"user"`
	Pass string `json:"pass"`
}

// The credential length the broker accepts. Sixteen alphanumerics is the floor
// for a secret any local process could otherwise guess at; sixty-four keeps a
// hostile spec from being an allocation.
const (
	minCredential = 16
	maxCredential = 64
)

// Validate checks the port is real and both credentials are plain, bounded
// alphanumerics. They end up in a generated config and a journal, so nothing
// that could escape either is let through.
func (u Upstream) Validate() error {
	if u.Port < 1 || u.Port > 65535 {
		return fmt.Errorf("upstream port %d is out of range", u.Port)
	}
	if !alnum(u.User, minCredential, maxCredential) {
		return fmt.Errorf("upstream user is not %d–%d letters and digits", minCredential, maxCredential)
	}
	if !alnum(u.Pass, minCredential, maxCredential) {
		return fmt.Errorf("upstream password is not %d–%d letters and digits", minCredential, maxCredential)
	}
	return nil
}

// alnum reports whether s is between lo and hi ASCII letters and digits.
func alnum(s string, lo, hi int) bool {
	if len(s) < lo || len(s) > hi {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

// maxSession bounds a session id; a uuid is 36.
const maxSession = 64

// validSession checks a request's session id is one the broker can file: a
// uuid-shaped token, not a path or free text. It is part of the capture's
// durable record, so it is held to a shape rather than taken as given.
func validSession(s string) error {
	if s == "" {
		return fmt.Errorf("tun.start names no session")
	}
	if len(s) > maxSession {
		return fmt.Errorf("session id is longer than %d characters", maxSession)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-') {
			return fmt.Errorf("session id %q is not letters, digits and dashes", s)
		}
	}
	return nil
}

// CaptureStack is the sing-box TUN stack mode 3 uses on goos. Linux takes
// gvisor: with the system stack every captured TCP connection reaches the
// kernel as a new inbound connection on the TUN, which a host firewall that
// drops new inbound connections (ufw's default) refuses, and nothing works.
// gvisor keeps that TCP in userspace, so the kernel sees only outbound
// connections and their replies. Windows takes gvisor for the same reason:
// sing-tun's system stack there needs an inbound rule in Windows Firewall,
// which it adds for itself and ignores failing. macOS keeps the system stack.
func CaptureStack(goos string) string {
	if goos == "linux" || goos == "windows" {
		return "gvisor"
	}
	return "system"
}

// TUNSpec is what tun.start brings up: the capture's addresses and policy, the
// session's upstream the captured traffic is handed to, and the resolver the
// capture sends the queries it cannot answer itself to. The interface name is
// not the client's to choose — the kernel numbers a utun — so it comes back in
// TUNInfo instead. The route flags are the client's computed intent; the broker
// re-checks the addresses and applies its own strict_route decision.
type TUNSpec struct {
	Inet4       string   `json:"inet4"`
	Inet6       string   `json:"inet6,omitempty"`
	MTU         int      `json:"mtu"`
	Stack       string   `json:"stack"`
	AutoRoute   bool     `json:"autoRoute"`
	StrictRoute bool     `json:"strictRoute"`
	IPv6Policy  string   `json:"ipv6Policy"` // proxy | block
	LANPolicy   string   `json:"lanPolicy"`  // respect-rules | bypass
	Upstream    Upstream `json:"upstream"`
	// DNS is the resolver for queries other than A and AAAA, reached through
	// the upstream. An IP literal: a name would need resolving before the
	// capture that resolves names is up.
	DNS string `json:"dns"`
}

// Validate checks the addresses, the policy enums, the upstream and the
// resolver. The v6 address is optional (absent when IPv6 is blocked) but, when
// present, must parse as a CIDR.
func (s TUNSpec) Validate() error {
	if _, _, err := net.ParseCIDR(s.Inet4); err != nil {
		return fmt.Errorf("inet4 %q is not a CIDR", s.Inet4)
	}
	if s.Inet6 != "" {
		if _, _, err := net.ParseCIDR(s.Inet6); err != nil {
			return fmt.Errorf("inet6 %q is not a CIDR", s.Inet6)
		}
	}
	if s.MTU < 576 || s.MTU > 65535 {
		return fmt.Errorf("mtu %d is out of range", s.MTU)
	}
	switch s.Stack {
	case "system", "gvisor", "mixed":
	default:
		return fmt.Errorf("stack %q is not system, gvisor or mixed", s.Stack)
	}
	if s.IPv6Policy != "proxy" && s.IPv6Policy != "block" {
		return fmt.Errorf("ipv6 policy %q is not proxy or block", s.IPv6Policy)
	}
	if s.LANPolicy != "respect-rules" && s.LANPolicy != "bypass" {
		return fmt.Errorf("lan policy %q is not respect-rules or bypass", s.LANPolicy)
	}
	if err := s.Upstream.Validate(); err != nil {
		return err
	}
	if net.ParseIP(s.DNS) == nil {
		return fmt.Errorf("dns %q is not an IP address", s.DNS)
	}
	return nil
}

// WatchSpec is what tun.watch waits past: the generation the caller last saw.
type WatchSpec struct {
	SinceGen uint64 `json:"sinceGen"`
}
