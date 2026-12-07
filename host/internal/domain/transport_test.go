package domain

import (
	"reflect"
	"testing"
)

func TestParseTransportFromQuery(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  Transport
	}{
		{"absent means tcp", "", Transport{Kind: TransportTCP}},
		{"raw is xray's name for tcp", "type=raw", Transport{Kind: TransportTCP}},
		{"tcp header type", "type=tcp&headerType=none", Transport{Kind: TransportTCP, HeaderType: "none"}},
		{"an unknown header type is dropped", "type=tcp&headerType=dns", Transport{Kind: TransportTCP}},
		{"ws defaults its path", "type=ws", Transport{Kind: TransportWS, Path: "/"}},
		{"ws host", "type=ws&path=/a&host=h", Transport{Kind: TransportWS, Path: "/a", Host: []string{"h"}}},
		{"grpc", "type=grpc&serviceName=s&mode=gun", Transport{Kind: TransportGRPC, ServiceName: "s", Mode: "gun"}},
		{"an unknown grpc mode is dropped", "type=grpc&mode=weird", Transport{Kind: TransportGRPC}},
		{"httpupgrade", "type=httpupgrade&host=h", Transport{Kind: TransportHTTPUpgrade, Path: "/", Host: []string{"h"}}},
		{"h2 carries several hosts", "type=h2&path=/p&host=a,b", Transport{Kind: TransportHTTP, Path: "/p", Host: []string{"a", "b"}}},
		{"http is the same transport as h2", "type=http", Transport{Kind: TransportHTTP}},
		{"xhttp", "type=xhttp&path=/x&host=h&mode=packet-up", Transport{Kind: TransportXHTTP, Path: "/x", Host: []string{"h"}, Mode: "packet-up"}},
		{"splithttp is xhttp's old name", "type=splithttp", Transport{Kind: TransportXHTTP}},
		{"a recognised token no core implements", "type=kcp", Transport{Kind: TransportUnsupported, Type: "kcp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTransport(parseQuery(tc.query))
			if !reflect.DeepEqual(*got, tc.want) {
				t.Errorf("got %+v, want %+v", *got, tc.want)
			}
		})
	}
}

// The xhttp `extra` blob carries the xhttpSettings keys with no parameter of
// their own. Some panels put the download half of an asymmetric setup in it, so
// dropping it leaves a tunnel that connects and then stalls.
func TestParseXHTTPExtra(t *testing.T) {
	s := mustParse(t, `vless://u@h.example:443?type=xhttp&extra=%7B%22xmux%22%3A%7B%22maxConcurrency%22%3A8%7D%7D`)
	extra := s.Transport.Extra
	if extra == nil {
		t.Fatal("extra was dropped")
	}
	xmux, ok := extra["xmux"].(map[string]any)
	if !ok || xmux["maxConcurrency"] != float64(8) {
		t.Errorf("extra = %v", extra)
	}
	// A malformed or empty blob is ignored, not fatal.
	for _, raw := range []string{"", "not json", "[1,2]", "{}", "null"} {
		if got := parseXHTTPExtra(raw); got != nil {
			t.Errorf("parseXHTTPExtra(%q) = %v, want nil", raw, got)
		}
	}
}

func TestParseSecurityUnsupported(t *testing.T) {
	sec, err := parseSecurity(parseQuery("security=xtls"))
	if err != nil {
		t.Fatal(err)
	}
	if sec.Kind != SecurityUnsupported || sec.Type != "xtls" {
		t.Errorf("got %+v", sec)
	}
}

// A parser must pass a security failure up rather than building a server that
// cannot connect.
func TestSecurityErrorsPropagate(t *testing.T) {
	for _, uri := range []string{
		"vless://u@h.example:443?security=reality",
		"trojan://pw@h.example:443?security=reality",
		"vmess://u@h.example:443?security=reality",
	} {
		wantErr(t, uri, "reality requires")
	}
}

// A malformed header must fail in every parser that has one, not only in the
// first one a test happened to use.
func TestHeaderErrorsPropagate(t *testing.T) {
	for _, uri := range []string{
		"vless://u@h.example", "trojan://pw@h.example", "vmess://u@h.example",
		"hysteria://h.example", "tuic://u:p@h.example", "wg://k@h.example",
		"anytls://pw@h.example", "shadowtls://pw@h.example", "ssh://u@h.example",
		"socks5://h.example", "http://h.example", "https://h.example",
	} {
		wantErr(t, uri, "missing port")
	}
}

func TestFirstHost(t *testing.T) {
	if got := (*Transport)(nil).FirstHost(); got != "" {
		t.Errorf("nil transport = %q", got)
	}
	if got := (&Transport{}).FirstHost(); got != "" {
		t.Errorf("no hosts = %q", got)
	}
	if got := (&Transport{Host: []string{"a", "b"}}).FirstHost(); got != "a" {
		t.Errorf("got %q", got)
	}
}
