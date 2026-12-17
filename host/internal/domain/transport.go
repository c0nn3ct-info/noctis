package domain

import (
	"encoding/json"
	"strings"
)

// parseTransport reads the stream layer out of a share link's query string.
//
// A transport token nobody implements is kept rather than rejected: the entry
// stays in the list where the user can see what it is and remove it, and
// UnsupportedReasons names the token in the message.
func parseTransport(q query) *Transport {
	switch strings.ToLower(orDefault(q.get("type"), "tcp")) {
	case "tcp", "raw":
		t := &Transport{Kind: TransportTCP}
		if h := q.get("headerType"); h == "http" || h == "none" {
			t.HeaderType = h
		}
		return t
	case "ws":
		t := &Transport{Kind: TransportWS, Path: orDefault(q.get("path"), "/")}
		if h := q.get("host"); h != "" {
			t.Host = []string{h}
		}
		return t
	case "grpc":
		t := &Transport{Kind: TransportGRPC, ServiceName: q.get("serviceName")}
		if m := q.get("mode"); m == "gun" || m == "multi" {
			t.Mode = m
		}
		return t
	case "httpupgrade":
		t := &Transport{Kind: TransportHTTPUpgrade, Path: orDefault(q.get("path"), "/")}
		if h := q.get("host"); h != "" {
			t.Host = []string{h}
		}
		return t
	case "http", "h2":
		// h2 is the one transport that genuinely carries several hosts.
		return &Transport{Kind: TransportHTTP, Path: q.get("path"), Host: splitList(q.get("host"))}
	case "xhttp", "splithttp":
		t := &Transport{Kind: TransportXHTTP, Path: q.get("path"), Mode: q.get("mode")}
		if h := q.get("host"); h != "" {
			t.Host = []string{h}
		}
		t.Extra = parseXHTTPExtra(q.get("extra"))
		return t
	case "quic":
		return quicTransport(q.get("quicSecurity"), q.get("key"), q.get("headerType"))
	case "kcp", "mkcp":
		return kcpTransport(q.get("seed"), q.get("headerType"), q.get("host"))
	default:
		return &Transport{Kind: TransportUnsupported, Type: strings.ToLower(q.get("type"))}
	}
}

// quicTransport reads the three options v2ray QUIC carries besides the plain
// stream: a QUIC-level cipher, a key and a header disguise. No core runs any of
// them, so a server that sets one stays listed as unsupported rather than being
// dialled without it. Empty and "none" are the defaults; the first option found,
// in that order, is the one named.
func quicTransport(security, key, header string) *Transport {
	set := func(v string) bool { return v != "" && !strings.EqualFold(v, "none") }
	switch {
	case set(security):
		return &Transport{Kind: TransportUnsupported, Type: "quic+security"}
	case key != "":
		return &Transport{Kind: TransportUnsupported, Type: "quic+key"}
	case set(header):
		return &Transport{Kind: TransportUnsupported, Type: "quic+header"}
	}
	return &Transport{Kind: TransportQUIC}
}

// KCPHeaderMasks maps mKCP's header disguises to the xray finalmask udp mask
// that carries each (xray 26.3 dropped kcpSettings.header). "none" has no mask,
// and the seed's mask comes after the header's: compile/xray.go builds the list
// and format_xray.go reads it back through this table.
var KCPHeaderMasks = map[string]string{
	"srtp":         "header-srtp",
	"utp":          "header-utp",
	"wechat-video": "header-wechat",
	"dtls":         "header-dtls",
	"wireguard":    "header-wireguard",
	"dns":          "header-dns",
}

// kcpTransport reads mKCP's seed, header disguise and, for the dns header, its
// domain. A header outside KCPHeaderMasks stays listed as unsupported, named
// after it, rather than being dialled without it. Empty and "none" are the
// defaults, so neither is stored; the domain means nothing to any other header.
func kcpTransport(seed, header, domain string) *Transport {
	h := strings.ToLower(header)
	if h == "none" {
		h = ""
	}
	if _, known := KCPHeaderMasks[h]; h != "" && !known {
		return &Transport{Kind: TransportUnsupported, Type: "kcp+" + h}
	}
	t := &Transport{Kind: TransportKCP, Seed: seed, HeaderType: h}
	if h == "dns" {
		t.Domain = domain
	}
	return t
}

// parseXHTTPExtra reads the xhttp share-link `extra` field: a JSON object with
// the xhttpSettings keys that have no query parameter of their own (xmux,
// downloadSettings, xPaddingBytes, headers).
//
// Some panels put the download half of an asymmetric setup in there, so
// dropping it leaves a tunnel that connects and then stalls. Anything that is
// not a JSON object is ignored — a malformed `extra` must not cost the user the
// whole entry.
func parseXHTTPExtra(raw string) map[string]any {
	if raw == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil
	}
	if len(obj) == 0 {
		return nil
	}
	return obj
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
