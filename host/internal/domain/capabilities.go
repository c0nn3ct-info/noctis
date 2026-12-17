package domain

import "fmt"

// Core is a proxy engine noctis can drive.
type Core string

const (
	CoreSingBox Core = "sing-box"
	CoreXray    Core = "xray"
	CoreMihomo  Core = "mihomo"
)

// Cores is the priority order `auto` follows and the order results are
// reported in.
var Cores = []Core{CoreSingBox, CoreXray, CoreMihomo}

// visionFlows is the only VLESS flow current cores still implement; the older
// XTLS flows were removed everywhere, so a server asking for one is unbuildable
// rather than merely unusual.
var visionFlows = map[string]bool{"xtls-rprx-vision": true}

// supportedVMessCiphers are the ciphers every core accepts. aes-128-cfb is
// deliberately absent: it is deprecated and rejected by current cores.
var supportedVMessCiphers = map[string]bool{
	"auto": true, "none": true, "zero": true,
	"aes-128-gcm": true, "chacha20-poly1305": true,
}

// coreProtocols is which protocols each core's config builder can emit.
//
//	shadowtls  sing-box only (mihomo has it only as a shadowsocks plugin)
//	hysteria/hysteria2/tuic/anytls/ssh  sing-box and mihomo; xray has none
//	ssr  mihomo only (sing-box removed it in 1.6; xray never had it)
//	snell  mihomo only (sing-box and xray have no outbound for it)
//	mieru  mihomo only (sing-box and xray have no outbound for it)
//	openvpn  mihomo only (sing-box and xray have no outbound for it)
//	naive  sing-box only (1.13+, cronet library beside it; the version and the
//	  library are checked where the core is known)
var coreProtocols = map[Core]map[Protocol]bool{
	CoreSingBox: set(VLESS, VMess, Trojan, Shadowsocks, Hysteria, Hysteria2, TUIC,
		WireGuard, AnyTLS, ShadowTLS, SSH, SOCKS, HTTP, Naive),
	CoreXray: set(VLESS, VMess, Trojan, Shadowsocks, SOCKS, HTTP, WireGuard),
	CoreMihomo: set(VLESS, VMess, Trojan, Shadowsocks, SSR, Snell, Mieru, OpenVPN, Hysteria, Hysteria2, TUIC,
		WireGuard, AnyTLS, SSH, SOCKS, HTTP),
}

// NaiveInsecureReason is why a NaïveProxy server that asks to skip the
// certificate check has no core: cronet verifies the certificate against the
// system roots and has no switch to turn that off. The text matches the
// extension's.
const NaiveInsecureReason = "NaïveProxy cannot skip certificate checks; sing-box verifies the server certificate"

func naiveInsecure(s *Server) bool {
	return s.Protocol == Naive && s.Security != nil && s.Security.AllowInsecure
}

func set(ps ...Protocol) map[Protocol]bool {
	m := make(map[Protocol]bool, len(ps))
	for _, p := range ps {
		m[p] = true
	}
	return m
}

// transportOK reports whether a core's builder can emit this transport. xhttp
// is xray's transport and nobody else emits it; v2ray QUIC is sing-box only
// (xray dropped it in 24.9.7, mihomo never had it); mKCP is xray only (sing-box
// has no kcp transport, and mihomo takes any `network` silently without
// dialling it, so it is not counted); a tcp http-header obfuscation and the
// tokens we merely recognise are emitted by no core at all.
func transportOK(core Core, t *Transport) bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case TransportTCP:
		return t.HeaderType != "http"
	case TransportWS, TransportGRPC, TransportHTTPUpgrade, TransportHTTP:
		return true
	case TransportXHTTP:
		return core == CoreXray
	case TransportQUIC:
		return core == CoreSingBox
	case TransportKCP:
		return core == CoreXray
	default:
		return false
	}
}

// quicTLSOK: sing-box's QUIC transport runs inside a TLS 1.3 handshake; without
// TLS (or with REALITY, which is TCP-only) there is nothing to carry it.
func quicTLSOK(s *Server) bool {
	return s.Transport == nil || s.Transport.Kind != TransportQUIC ||
		(s.Security != nil && s.Security.Kind == SecurityTLS)
}

func coreSupports(core Core, s *Server) bool {
	if !coreProtocols[core][s.Protocol] {
		return false
	}
	if !transportOK(core, s.Transport) {
		return false
	}
	if s.Security != nil && s.Security.Kind == SecurityUnsupported {
		return false
	}
	if !quicTLSOK(s) {
		return false
	}
	if s.Protocol == VLESS && s.Flow != "" && !visionFlows[s.Flow] {
		return false
	}
	if s.Protocol == VMess && s.Cipher != "" && !supportedVMessCiphers[s.Cipher] {
		return false
	}
	// AmneziaWG's obfuscation (junk-packet and header fields) only exists in
	// mihomo's wireguard builder. A plain WireGuard server stays on every core
	// whose protocol list includes wireguard.
	if s.Protocol == WireGuard && s.Amnezia != nil && core != CoreMihomo {
		return false
	}
	// A profile mihomo cannot run (a tls-auth key, a certificate file, a cipher
	// outside its list) is as unrunnable as one with no outbound at all.
	if s.Protocol == OpenVPN && len(openVPNReasons(s)) > 0 {
		return false
	}
	if naiveInsecure(s) {
		return false
	}
	return true
}

// SupportedBy lists the cores that can drive this server, in priority order.
func SupportedBy(s *Server) []Core {
	var out []Core
	for _, c := range Cores {
		if coreSupports(c, s) {
			out = append(out, c)
		}
	}
	return out
}

// UnsupportedReasons explains why no core can drive this server. Empty when at
// least one can.
//
// With a core named, it explains why that core cannot, and is empty when it
// can — or when it simply has no outbound for the protocol, which the caller
// words itself ("X can run it"). Only the first named core is read.
//
// Every reason names the specific feature. "Unsupported" on its own sends the
// user looking through a config they cannot read.
func UnsupportedReasons(s *Server, named ...Core) []string {
	if len(named) > 0 {
		if coreSupports(named[0], s) {
			return nil
		}
	} else if len(SupportedBy(s)) > 0 {
		return nil
	}
	var reasons []string
	if t := s.Transport; t != nil {
		switch {
		case t.Kind == TransportUnsupported:
			reasons = append(reasons, fmt.Sprintf("transport %q not supported by any core", t.Type))
		case t.Kind == TransportTCP && t.HeaderType == "http":
			reasons = append(reasons, "tcp + headerType=http not supported")
		}
	}
	if !quicTLSOK(s) {
		reasons = append(reasons, "QUIC transport needs TLS")
	}
	if sec := s.Security; sec != nil && sec.Kind == SecurityUnsupported {
		reasons = append(reasons, fmt.Sprintf("security %q not supported", sec.Type))
	}
	if s.Protocol == VLESS && s.Flow != "" && !visionFlows[s.Flow] {
		reasons = append(reasons, fmt.Sprintf("vless flow %q not supported", s.Flow))
	}
	if s.Protocol == VMess && s.Cipher != "" && !supportedVMessCiphers[s.Cipher] {
		reasons = append(reasons, fmt.Sprintf("vmess cipher %q not supported", s.Cipher))
	}
	// Only when a core was named: mihomo does support AmneziaWG, so without a
	// core the other reasons explain why no core can run the server.
	if len(named) > 0 && named[0] != CoreMihomo && s.Protocol == WireGuard && s.Amnezia != nil {
		reasons = append(reasons, "AmneziaWG obfuscation needs mihomo")
	}
	if s.Protocol == OpenVPN {
		reasons = append(reasons, openVPNReasons(s)...)
	}
	if naiveInsecure(s) {
		reasons = append(reasons, NaiveInsecureReason)
	}
	if len(reasons) == 0 {
		// A named core that simply has no outbound for the protocol is
		// described by the caller as "does not implement what this server
		// needs; X can run it", which is more helpful than a generic line.
		if len(named) > 0 {
			return nil
		}
		reasons = append(reasons, "no available core supports this server")
	}
	return reasons
}

// SelectCore picks the core to run a server on: the user's preference when it
// can drive the server and is installed, otherwise the highest-ranked core that
// can. An empty preference means the default; "auto" means no preference.
//
// Returns false when nothing installed can carry it — which is a different
// answer from "unsupported", and the caller must say which.
func SelectCore(s *Server, preferred Core, installed []Core) (Core, bool) {
	have := make(map[Core]bool, len(installed))
	for _, c := range installed {
		have[c] = true
	}
	var candidates []Core
	for _, c := range SupportedBy(s) {
		if have[c] {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return "", false
	}
	if preferred == "" {
		preferred = CoreSingBox
	}
	if preferred != "auto" {
		for _, c := range candidates {
			if c == preferred {
				return c, true
			}
		}
	}
	// SupportedBy walks Cores in priority order, so the first survivor is the
	// highest-ranked one.
	return candidates[0], true
}

// NeedsLegacySingBox reports whether a sing-box of this version needs the
// pre-1.12 config schema. An unreadable or missing version reads as modern,
// which is the new-helper default; the schema retry corrects an old build.
func NeedsLegacySingBox(version string) bool {
	major, minor, ok := Semver2(version)
	if !ok {
		return false
	}
	return major < 1 || (major == 1 && minor < 12)
}
