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
	default:
		return &Transport{Kind: TransportUnsupported, Type: strings.ToLower(q.get("type"))}
	}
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
