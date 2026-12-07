package domain

import "strings"

// parseSecurity reads the TLS layer out of a share link's query string.
func parseSecurity(q query) (*Security, error) {
	switch strings.ToLower(q.get("security")) {
	case "", "none":
		return &Security{Kind: SecurityNone}, nil
	case "tls":
		return tlsFrom(q, "sni"), nil
	case "reality":
		sni := q.get("sni")
		pbk := q.get("pbk")
		// Both are structural: REALITY without a target name or a server public
		// key cannot be dialled, and a config built from it fails at connect
		// time with an error that points at the core, not at the link.
		if sni == "" {
			return nil, parseErr("reality requires sni")
		}
		if pbk == "" {
			return nil, parseErr("reality requires pbk")
		}
		return &Security{
			Kind:        SecurityReality,
			ServerName:  sni,
			PublicKey:   pbk,
			ShortID:     q.get("sid"),
			Fingerprint: q.get("fp"),
			SpiderX:     q.get("spx"),
		}, nil
	default:
		return &Security{Kind: SecurityUnsupported, Type: strings.ToLower(q.get("security"))}, nil
	}
}

// tlsFrom builds a plain TLS layer from whichever spellings a panel used.
// sniKeys lets the QUIC protocols accept `peer`, which their share links have
// used since hysteria 1.
func tlsFrom(q query, sniKeys ...string) *Security {
	sec := &Security{Kind: SecurityTLS}
	sec.ServerName = q.get(sniKeys...)
	sec.ALPN = splitList(q.get("alpn"))
	sec.Fingerprint = q.get("fp")
	sec.AllowInsecure = q.boolish("allowInsecure", "insecure", "allow_insecure")
	return sec
}
