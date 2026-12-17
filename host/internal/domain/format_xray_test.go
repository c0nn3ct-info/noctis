package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// xrayConfig is the shape reported in issue #11: a complete xray config per
// server, display name in `remarks`, plumbing outbounds beside the proxy.
func xrayConfig(remarks, host string) string {
	return `{
	  "dns": {"servers": ["1.1.1.1"]},
	  "routing": {"domainStrategy": "IPIfNonMatch", "rules": []},
	  "inbounds": [{"tag": "socks", "port": 10808, "protocol": "socks"}],
	  "remarks": ` + strconvQuote(remarks) + `,
	  "outbounds": [
	    {"tag": "proxy", "protocol": "vless",
	     "settings": {"vnext": [{"address": ` + strconvQuote(host) + `, "port": 443,
	       "users": [{"id": "11111111-2222-3333-4444-555555555555", "encryption": "none", "flow": "xtls-rprx-vision"}]}]},
	     "streamSettings": {"network": "tcp", "security": "reality",
	       "realitySettings": {"serverName": "yahoo.com", "publicKey": "PUBKEY", "shortId": "5a", "fingerprint": "chrome", "spiderX": "/"}}},
	    {"tag": "direct", "protocol": "freedom", "settings": {}},
	    {"tag": "block", "protocol": "blackhole", "settings": {"response": {"type": "http"}}}
	  ]
	}`
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func xrayDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestXrayArrayOfConfigs(t *testing.T) {
	p := parseXrayJSON(`[` + xrayConfig("DE Germany #1", "de1.example.com") + `,` + xrayConfig("NL #2", "nl2.example.com") + `]`)
	if p == nil || !equalStrings(names(p.Servers), []string{"DE Germany #1", "NL #2"}) {
		t.Fatalf("got %v", p)
	}
	first := p.Servers[0]
	if first.Protocol != VLESS || first.Host != "de1.example.com" || first.Port != 443 || first.UUID != "11111111-2222-3333-4444-555555555555" || first.Flow != "xtls-rprx-vision" || first.Encryption != "none" {
		t.Errorf("got %+v", first)
	}
	sec := first.Security
	if sec.Kind != SecurityReality || sec.ServerName != "yahoo.com" || sec.PublicKey != "PUBKEY" || sec.ShortID != "5a" || sec.Fingerprint != "chrome" || sec.SpiderX != "/" {
		t.Errorf("security = %+v", sec)
	}
	if first.Transport.Kind != TransportTCP {
		t.Errorf("transport = %+v", first.Transport)
	}
	// Raw is the outbound's JSON, and it holds the credential.
	if !strings.HasPrefix(first.Raw, "{") || !strings.Contains(first.Raw, "11111111-2222") {
		t.Errorf("raw = %q", first.Raw)
	}
}

func TestXrayPrefersProxyTag(t *testing.T) {
	doc := xrayDoc(t, xrayConfig("X", "h.example.com"))
	outbounds := doc["outbounds"].([]any)
	for i, j := 0, len(outbounds)-1; i < j; i, j = i+1, j-1 {
		outbounds[i], outbounds[j] = outbounds[j], outbounds[i]
	}
	p := parseXrayJSON(`[` + mustJSON(t, doc) + `]`)
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Protocol != VLESS {
		t.Fatalf("got %v", p)
	}
	// Untagged as proxy: the first dialable outbound wins.
	doc = xrayDoc(t, xrayConfig("X", "h.example.com"))
	doc["outbounds"].([]any)[0].(map[string]any)["tag"] = "out-1"
	if p := parseXrayJSON(`[` + mustJSON(t, doc) + `]`); p == nil || p.Servers[0].Host != "h.example.com" {
		t.Errorf("got %v", p)
	}
}

func TestXrayDocumentShapes(t *testing.T) {
	if p := parseXrayJSON(xrayConfig("solo", "solo.example.com")); p == nil || !equalStrings(names(p.Servers), []string{"solo"}) {
		t.Errorf("single config: %v", p)
	}
	bare := xrayDoc(t, xrayConfig("x", "h.example.com"))["outbounds"]
	if p := parseXrayJSON(mustJSON(t, bare)); p == nil || len(p.Servers) != 1 || p.Servers[0].Name != "proxy" {
		t.Errorf("bare outbound array: %v", p)
	}
	for _, k := range []string{"configs", "items"} {
		if p := parseXrayJSON(`{"` + k + `": [` + xrayConfig("W", "w.example.com") + `]}`); p == nil || p.Servers[0].Name != "W" {
			t.Errorf("wrapper %s: %v", k, p)
		}
	}
	// `name` when `remarks` is absent; non-object entries skipped.
	named := xrayDoc(t, xrayConfig("x", "h.example.com"))
	delete(named, "remarks")
	named["name"] = "from-name"
	if p := parseXrayJSON(`[1, "text", null, ` + mustJSON(t, named) + `]`); p == nil || !equalStrings(names(p.Servers), []string{"from-name"}) {
		t.Errorf("got %v", p)
	}
	for _, raw := range []string{"[]", `{"outbounds":[{"protocol":"freedom"}]}`, "not json", "{bad json",
		`[{"server":"h.example.com","server_port":8388,"method":"aes-256-gcm","password":"pw"}]`} {
		if parseXrayJSON(raw) != nil {
			t.Errorf("%q matched", raw)
		}
	}
	// A config with only plumbing, and one whose proxy is incomplete, each
	// get a report line.
	p := parseXrayJSON(`[{"outbounds":[{"protocol":"freedom"}]}, {"outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"h","port":443,"users":[]}]}}]}, ` + xrayConfig("ok", "ok.example") + `]`)
	if p == nil || len(p.Servers) != 1 || len(p.Skipped) != 2 {
		t.Fatalf("got %+v", p)
	}
	if !strings.Contains(p.Skipped[0], "config 1: no dialable outbound") || !strings.Contains(p.Skipped[1], "config 2: outbound is incomplete") {
		t.Errorf("skipped = %v", p.Skipped)
	}
}

func TestXrayDedupesRepeatedEntries(t *testing.T) {
	p := ParsePayload(`[` + xrayConfig("DE", "de1.example.com") + `,` + xrayConfig("DE", "de1.example.com") + `]`)
	if len(p.Servers) != 1 {
		t.Errorf("got %v", names(p.Servers))
	}
}

func TestXrayWSTLS(t *testing.T) {
	p := parseXrayJSON(`[{"remarks":"WS","outbounds":[{"tag":"proxy","protocol":"vmess",
	  "settings":{"vnext":[{"address":"h.example.com","port":8443,"users":[{"id":"11111111-2222-3333-4444-555555555555","alterId":0,"security":"auto"}]}]},
	  "streamSettings":{"network":"ws","security":"tls","wsSettings":{"path":"/ray","host":"cdn.example.com"},"tlsSettings":{"serverName":"cdn.example.com","fingerprint":"chrome"}}}]}]`)
	s := p.Servers[0]
	if s.Protocol != VMess || s.Cipher != "auto" || s.Transport.Kind != TransportWS || s.Transport.Path != "/ray" || s.Transport.FirstHost() != "cdn.example.com" {
		t.Errorf("got %+v %+v", s, s.Transport)
	}
	if s.Security.Kind != SecurityTLS || s.Security.ServerName != "cdn.example.com" || s.Security.Fingerprint != "chrome" {
		t.Errorf("security = %+v", s.Security)
	}
}

func TestXrayUnknownTransportIsFlagged(t *testing.T) {
	doc := xrayDoc(t, xrayConfig("Meek", "h.example.com"))
	doc["outbounds"].([]any)[0].(map[string]any)["streamSettings"] = map[string]any{"network": "meek", "security": "none"}
	s := parseXrayJSON(`[` + mustJSON(t, doc) + `]`).Servers[0]
	if s.Transport.Kind != TransportUnsupported || s.Transport.Type != "meek" {
		t.Errorf("transport = %+v", s.Transport)
	}
}

// kcpStream parses an xray config whose proxy outbound has the given stream
// settings and returns the transport read from them.
func kcpStream(t *testing.T, ss map[string]any) *Transport {
	t.Helper()
	doc := xrayDoc(t, xrayConfig("KCP", "h.example.com"))
	ss["security"] = "none"
	doc["outbounds"].([]any)[0].(map[string]any)["streamSettings"] = ss
	return parseXrayJSON(`[` + mustJSON(t, doc) + `]`).Servers[0].Transport
}

func TestXrayKCPKcpSettings(t *testing.T) {
	cases := []struct {
		name string
		ss   map[string]any
		want Transport
	}{
		{"bare kcp", map[string]any{"network": "kcp"}, Transport{Kind: TransportKCP}},
		{"mkcp with seed and header", map[string]any{"network": "mkcp", "kcpSettings": map[string]any{"seed": "s1", "header": map[string]any{"type": "wechat-video"}}},
			Transport{Kind: TransportKCP, Seed: "s1", HeaderType: "wechat-video"}},
		{"header none", map[string]any{"network": "kcp", "kcpSettings": map[string]any{"header": map[string]any{"type": "none"}}}, Transport{Kind: TransportKCP}},
		{"dns header with a domain", map[string]any{"network": "kcp", "kcpSettings": map[string]any{"header": map[string]any{"type": "dns", "domain": "d.example.com"}}},
			Transport{Kind: TransportKCP, HeaderType: "dns", Domain: "d.example.com"}},
		{"header outside the list", map[string]any{"network": "kcp", "kcpSettings": map[string]any{"header": map[string]any{"type": "http"}}},
			Transport{Kind: TransportUnsupported, Type: "kcp+http"}},
	}
	for _, tc := range cases {
		if got := kcpStream(t, tc.ss); !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, *got, tc.want)
		}
	}
}

func TestXrayKCPFinalmask(t *testing.T) {
	mask := func(typ string, settings ...map[string]any) map[string]any {
		m := map[string]any{"type": typ}
		if len(settings) > 0 {
			m["settings"] = settings[0]
		}
		return m
	}
	fm := func(udp ...any) map[string]any {
		return map[string]any{"network": "kcp", "finalmask": map[string]any{"udp": udp}}
	}
	pw := func(p any) map[string]any { return map[string]any{"password": p} }
	cases := []struct {
		name string
		ss   map[string]any
		want Transport
	}{
		{"original", fm(mask("mkcp-original")), Transport{Kind: TransportKCP}},
		{"aes", fm(mask("mkcp-aes128gcm", pw("s1"))), Transport{Kind: TransportKCP, Seed: "s1"}},
		{"wechat then aes", fm(mask("header-wechat"), mask("mkcp-aes128gcm", pw("s1"))), Transport{Kind: TransportKCP, Seed: "s1", HeaderType: "wechat-video"}},
		{"srtp", fm(mask("header-srtp"), mask("mkcp-original")), Transport{Kind: TransportKCP, HeaderType: "srtp"}},
		{"utp", fm(mask("header-utp"), mask("mkcp-original")), Transport{Kind: TransportKCP, HeaderType: "utp"}},
		{"dtls", fm(mask("header-dtls"), mask("mkcp-original")), Transport{Kind: TransportKCP, HeaderType: "dtls"}},
		{"wireguard", fm(mask("header-wireguard"), mask("mkcp-original")), Transport{Kind: TransportKCP, HeaderType: "wireguard"}},
		{"dns with a domain", fm(mask("header-dns", map[string]any{"domain": "d.example.com"}), mask("mkcp-original")),
			Transport{Kind: TransportKCP, HeaderType: "dns", Domain: "d.example.com"}},
		{"dns without one", fm(mask("header-dns"), mask("mkcp-original")), Transport{Kind: TransportKCP, HeaderType: "dns"}},
		{"finalmask wins over kcpSettings", map[string]any{"network": "kcp", "finalmask": map[string]any{"udp": []any{mask("mkcp-original")}},
			"kcpSettings": map[string]any{"seed": "stale", "header": map[string]any{"type": "srtp"}}}, Transport{Kind: TransportKCP}},
	}
	for _, tc := range cases {
		if got := kcpStream(t, tc.ss); !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, *got, tc.want)
		}
	}
}

// A mask list the table cannot express stays listed as unsupported rather than
// being dialled as a different tunnel.
func TestXrayKCPFinalmaskTheTableCannotExpress(t *testing.T) {
	mask := func(typ string, settings ...map[string]any) map[string]any {
		m := map[string]any{"type": typ}
		if len(settings) > 0 {
			m["settings"] = settings[0]
		}
		return m
	}
	fm := func(udp ...any) map[string]any {
		return map[string]any{"network": "kcp", "finalmask": map[string]any{"udp": udp}}
	}
	cases := map[string]map[string]any{
		"header-custom":                fm(mask("header-custom"), mask("mkcp-original")),
		"two headers":                  fm(mask("header-srtp"), mask("header-utp"), mask("mkcp-original")),
		"a header alone":               fm(mask("header-srtp")),
		"an empty list":                fm(),
		"an empty finalmask":           {"network": "kcp", "finalmask": map[string]any{}},
		"tcp masks only":               {"network": "kcp", "finalmask": map[string]any{"tcp": []any{}}},
		"the mkcp mask first":          fm(mask("mkcp-original"), mask("header-srtp")),
		"two mkcp masks":               fm(mask("mkcp-original"), mask("mkcp-original")),
		"aes without settings":         fm(mask("mkcp-aes128gcm")),
		"aes with an empty password":   fm(mask("mkcp-aes128gcm", map[string]any{"password": ""})),
		"aes with a numeric password":  fm(mask("header-srtp"), mask("mkcp-aes128gcm", map[string]any{"password": 3})),
		"a mask that is not an object": fm("nonsense"),
		"a null head":                  fm(nil, mask("mkcp-original")),
	}
	for name, ss := range cases {
		got := kcpStream(t, ss)
		if got.Kind != TransportUnsupported || got.Type != "kcp+finalmask" {
			t.Errorf("%s: got %+v", name, *got)
		}
	}
}

func TestXrayQUICStreamSettings(t *testing.T) {
	quic := func(settings map[string]any) *Transport {
		doc := xrayDoc(t, xrayConfig("QUIC", "h.example.com"))
		ss := map[string]any{"network": "quic", "security": "tls"}
		if settings != nil {
			ss["quicSettings"] = settings
		}
		doc["outbounds"].([]any)[0].(map[string]any)["streamSettings"] = ss
		return parseXrayJSON(`[` + mustJSON(t, doc) + `]`).Servers[0].Transport
	}
	for name, got := range map[string]*Transport{
		"absent":   quic(nil),
		"defaults": quic(map[string]any{"security": "none", "key": "", "header": map[string]any{"type": "none"}}),
	} {
		if got.Kind != TransportQUIC {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for want, settings := range map[string]map[string]any{
		"quic+security": {"security": "aes-128-gcm", "key": "k"},
		"quic+key":      {"key": "k"},
		"quic+header":   {"header": map[string]any{"type": "srtp"}},
	} {
		if got := quic(settings); got.Kind != TransportUnsupported || got.Type != want {
			t.Errorf("%s: %+v", want, got)
		}
	}
}

func TestXrayTrojanShadowsocks(t *testing.T) {
	p := parseXrayJSON(`[
	  {"remarks":"TR","outbounds":[{"tag":"proxy","protocol":"trojan","settings":{"servers":[{"address":"tr.example.com","port":443,"password":"secret"}]},
	    "streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"tr.example.com"}}}]},
	  {"remarks":"SS","outbounds":[{"tag":"proxy","protocol":"shadowsocks","settings":{"servers":[{"address":"ss.example.com","port":8388,"method":"aes-256-gcm","password":"pw"}]}}]}
	]`)
	if p == nil || len(p.Servers) != 2 || p.Servers[0].Protocol != Trojan || p.Servers[1].Protocol != Shadowsocks {
		t.Fatalf("got %v", p)
	}
}

func TestXrayOutboundSOCKSHTTP(t *testing.T) {
	s := XrayOutboundToServer(xrayDoc(t, `{"protocol":"socks","settings":{"servers":[{"address":"s.example","port":1080,"users":[{"user":"u","pass":"p"}]}]}}`), "")
	if s == nil || s.Protocol != SOCKS || s.Host != "s.example" || s.Port != 1080 || s.User != "u" || s.Password != "p" {
		t.Errorf("got %+v", s)
	}
	bare := XrayOutboundToServer(xrayDoc(t, `{"protocol":"socks","settings":{"servers":[{"address":"s.example","port":1080}]}}`), "")
	if bare.User != "" || bare.Password != "" {
		t.Errorf("bare socks: %+v", bare)
	}
	h := XrayOutboundToServer(xrayDoc(t, `{"protocol":"http","settings":{"servers":[{"address":"p.example","port":3128,"users":[{"user":"u","pass":"p"}]}]},
	  "streamSettings":{"security":"tls","tlsSettings":{"serverName":"p.example"}}}`), "")
	if h.Protocol != HTTP || h.User != "u" || h.Security.Kind != SecurityTLS || h.Security.ServerName != "p.example" || h.Transport.Kind != TransportTCP {
		t.Errorf("got %+v %+v", h, h.Security)
	}
	if plain := XrayOutboundToServer(xrayDoc(t, `{"protocol":"http","settings":{"servers":[{"address":"p.example","port":3128}]}}`), ""); plain.Security != nil || plain.Transport.Kind != TransportTCP {
		t.Errorf("plain http: %+v", plain)
	}
}

func TestXrayOutboundRejects(t *testing.T) {
	for _, raw := range []string{
		`{"protocol":"freedom"}`, `{}`, `{"protocol":"vless"}`,
		`{"protocol":"vless","settings":{"vnext":[[]]}}`,
		`{"protocol":"vless","settings":{"vnext":[{"port":443}]}}`,
		`{"protocol":"vless","settings":{"vnext":[{"address":"h","port":"abc"}]}}`,
		`{"protocol":"vless","settings":{"vnext":[{"address":"h.example","port":443,"users":[]}]}}`,
		`{"protocol":"vmess","settings":{"vnext":[{"address":"h","port":443}]}}`,
		`{"protocol":"trojan","settings":{"servers":[{"address":"h","port":443}]}}`,
		`{"protocol":"shadowsocks","settings":{"servers":[{"address":"h","port":1,"password":"p"}]}}`,
		`{"protocol":"shadowsocks","settings":{"servers":[{"address":"h","port":1,"method":"rc4"}]}}`,
		`{"protocol":"freedom","settings":{"servers":[{"address":"de1.example.com","port":443}]}}`,
	} {
		if s := XrayOutboundToServer(xrayDoc(t, raw), ""); s != nil {
			t.Errorf("%s -> %+v, want nil", raw, s)
		}
	}
}

func TestXrayVMessVariants(t *testing.T) {
	s := XrayOutboundToServer(xrayDoc(t, `{"protocol":"vmess","tag":"vm","settings":{"vnext":[{"address":"h.example","port":"443","users":[{"id":"u-1","alterid":4,"security":"auto"}]}]}}`), "")
	if s.Port != 443 || s.AlterID != 4 || s.Cipher != "auto" || s.Name != "vm" {
		t.Errorf("got %+v", s)
	}
	bad := XrayOutboundToServer(xrayDoc(t, `{"protocol":"vmess","settings":{"vnext":[{"address":"h.example","port":443,"users":[{"id":"u-1","security":"bogus"}]}]}}`), "")
	if bad.Cipher != "" || bad.AlterID != 0 {
		t.Errorf("got %+v", bad)
	}
}

func TestXraySecurityDialects(t *testing.T) {
	sec := func(stream string) *Security {
		return XrayOutboundToServer(xrayDoc(t, `{"protocol":"vless","settings":{"vnext":[{"address":"h.example","port":443,"users":[{"id":"u-1"}]}]},"streamSettings":`+stream+`}`), "").Security
	}
	xtls := sec(`{"security":"xtls","xtlsSettings":{"serverName":"x.example","alpn":"h2","fingerprint":"chrome","allowInsecure":true}}`)
	if xtls.Kind != SecurityTLS || xtls.ServerName != "x.example" || !equalStrings(xtls.ALPN, []string{"h2"}) || xtls.Fingerprint != "chrome" || !xtls.AllowInsecure {
		t.Errorf("xtls = %+v", xtls)
	}
	if none := sec(`{"network":"ws"}`); none.Kind != SecurityNone {
		t.Errorf("absent = %+v", none)
	}
	if bare := sec(`{"security":"tls"}`); bare.Kind != SecurityTLS || bare.ServerName != "" {
		t.Errorf("bare tls = %+v", bare)
	}
	if odd := sec(`{"security":"weird"}`); odd.Kind != SecurityUnsupported || odd.Type != "weird" {
		t.Errorf("unknown = %+v", odd)
	}
	aliases := sec(`{"security":"reality","realitySettings":{"sni":"r.example","pbk":"K","sid":"5a","fp":"chrome","spx":"/x"}}`)
	if aliases.ServerName != "r.example" || aliases.PublicKey != "K" || aliases.ShortID != "5a" || aliases.Fingerprint != "chrome" || aliases.SpiderX != "/x" {
		t.Errorf("aliases = %+v", aliases)
	}
	if fb := sec(`{"security":"reality"}`); fb.ServerName != "h.example" || fb.PublicKey != "" {
		t.Errorf("fallback = %+v", fb)
	}
}

func TestXrayTransportDialects(t *testing.T) {
	tr := func(stream string) *Transport {
		return XrayOutboundToServer(xrayDoc(t, `{"protocol":"vless","settings":{"vnext":[{"address":"h.example","port":443,"users":[{"id":"u-1"}]}]},"streamSettings":`+stream+`}`), "").Transport
	}
	if got := tr(`{"network":"raw","rawSettings":{"header":{"type":"http"}}}`); got.Kind != TransportTCP || got.HeaderType != "http" {
		t.Errorf("raw http: %+v", got)
	}
	if got := tr(`{"network":"tcp","tcpSettings":{"header":{"type":"none"}}}`); got.HeaderType != "" {
		t.Errorf("tcp none: %+v", got)
	}
	if got := tr(`{}`); got.Kind != TransportTCP {
		t.Errorf("absent network: %+v", got)
	}
	if got := tr(`{"network":"httpupgrade","httpupgradeSettings":{"path":"/up","host":"cdn.example"}}`); got.Kind != TransportHTTPUpgrade || got.Path != "/up" || got.FirstHost() != "cdn.example" {
		t.Errorf("httpupgrade: %+v", got)
	}
	if got := tr(`{"network":"httpupgrade"}`); got.Path != "/" || got.Host != nil {
		t.Errorf("bare httpupgrade: %+v", got)
	}
	if got := tr(`{"network":"h2","httpSettings":{"path":"/h2","host":["a.example"]}}`); got.Kind != TransportHTTP || got.Path != "/h2" || !equalStrings(got.Host, []string{"a.example"}) {
		t.Errorf("h2: %+v", got)
	}
	if got := tr(`{"network":"http"}`); got.Kind != TransportHTTP || got.Host != nil {
		t.Errorf("bare http: %+v", got)
	}
	if got := tr(`{"network":"xhttp","xhttpSettings":{"path":"/x","host":"x.example","mode":"auto"}}`); got.Kind != TransportXHTTP || got.Path != "/x" || got.FirstHost() != "x.example" || got.Mode != "auto" || got.Extra != nil {
		t.Errorf("xhttp: %+v", got)
	}
	if got := tr(`{"network":"splithttp"}`); got.Kind != TransportXHTTP || got.Path != "" {
		t.Errorf("splithttp: %+v", got)
	}
	extra := tr(`{"network":"xhttp","xhttpSettings":{"path":"/x","xmux":{"maxConnections":4},"xPaddingBytes":"100-1000"}}`)
	if len(extra.Extra) != 2 || extra.Extra["xPaddingBytes"] != "100-1000" {
		t.Errorf("extra = %+v", extra.Extra)
	}
	if got := tr(`{"network":"ws","wsSettings":{"headers":{"Host":"upper.example"}}}`); got.FirstHost() != "upper.example" || got.Path != "/" {
		t.Errorf("ws Host: %+v", got)
	}
	if got := tr(`{"network":"ws","wsSettings":{"headers":{"host":"lower.example"}}}`); got.FirstHost() != "lower.example" {
		t.Errorf("ws host: %+v", got)
	}
	if got := tr(`{"network":"ws"}`); got.Host != nil {
		t.Errorf("bare ws: %+v", got)
	}
	if got := tr(`{"network":"grpc","grpcSettings":{"serviceName":"svc","multiMode":true}}`); got.Kind != TransportGRPC || got.ServiceName != "svc" || got.Mode != "multi" {
		t.Errorf("grpc: %+v", got)
	}
	if got := tr(`{"network":"grpc"}`); got.ServiceName != "" || got.Mode != "" {
		t.Errorf("bare grpc: %+v", got)
	}
}

func TestXrayWireGuard(t *testing.T) {
	s := XrayOutboundToServer(xrayDoc(t, `{"protocol":"wireguard","tag":"wg","settings":{"secretKey":"PRIV","address":["10.0.0.2/32"],
	  "peers":[{"publicKey":"PEER","endpoint":"wg.example:51820","preSharedKey":"PSK"}],"mtu":1420,"reserved":[1,"x",2]}}`), "")
	if s == nil || s.Protocol != WireGuard || s.Name != "wg" || s.Host != "wg.example" || s.Port != 51820 || s.PrivateKey != "PRIV" ||
		s.PeerPublicKey != "PEER" || !equalStrings(s.LocalAddress, []string{"10.0.0.2/32"}) || s.PreSharedKey != "PSK" || s.MTU != 1420 || len(s.Reserved) != 2 {
		t.Errorf("got %+v", s)
	}
	v6 := XrayOutboundToServer(xrayDoc(t, `{"protocol":"wireguard","settings":{"privateKey":"PRIV","address":"10.0.0.2/32",
	  "peers":[{"publicKey":"PEER","endpoint":"[2001:db8::1]:51820"}],"reserved":["x"]}}`), "")
	if v6.Host != "2001:db8::1" || v6.Port != 51820 || v6.Name != "[2001:db8::1]:51820" || v6.PreSharedKey != "" || v6.Reserved != nil {
		t.Errorf("v6 = %+v", v6)
	}
	good := `{"protocol":"wireguard","settings":{"secretKey":"PRIV","address":["10.0.0.2/32"],"peers":[{"publicKey":"PEER","endpoint":"wg.example:51820"}]}}`
	if XrayOutboundToServer(xrayDoc(t, good), "") == nil {
		t.Fatal("the good one failed")
	}
	for _, raw := range []string{
		`{"protocol":"wireguard","settings":{"address":["10.0.0.2/32"],"peers":[{"publicKey":"PEER","endpoint":"wg.example:51820"}]}}`,
		`{"protocol":"wireguard","settings":{"secretKey":"PRIV","address":["10.0.0.2/32"],"peers":[{"endpoint":"w:1"}]}}`,
		`{"protocol":"wireguard","settings":{"secretKey":"PRIV","address":["10.0.0.2/32"],"peers":[{"publicKey":"PEER"}]}}`,
		`{"protocol":"wireguard","settings":{"secretKey":"PRIV","address":["10.0.0.2/32"],"peers":[{"publicKey":"PEER","endpoint":"no-port"}]}}`,
		`{"protocol":"wireguard","settings":{"secretKey":"PRIV","address":[],"peers":[{"publicKey":"PEER","endpoint":"wg.example:51820"}]}}`,
		`{"protocol":"wireguard","settings":{"secretKey":"PRIV","peers":[{"publicKey":"PEER","endpoint":"wg.example:51820"}]}}`,
	} {
		if s := XrayOutboundToServer(xrayDoc(t, raw), ""); s != nil {
			t.Errorf("%s accepted: %+v", raw, s)
		}
	}
}

// Panels that ship one config per country build each as a balancer over
// several entry points, and xray has no `final`: unmatched traffic goes to the
// first outbound, which in these configs is the balancer's fallback.
func TestXrayBalancer(t *testing.T) {
	candidate := func(tag, host string) string {
		return `{"tag":"` + tag + `","protocol":"vless","settings":{"vnext":[{"address":"` + host + `","port":443,"users":[{"id":"11111111-2222-3333-4444-555555555555"}]}]},"streamSettings":{"network":"tcp","security":"none"}}`
	}
	config := func(rules, balancers string) string {
		return `[{"remarks":"NL","inbounds":[{"tag":"socks","protocol":"socks","port":10808},{"tag":"http","protocol":"http","port":10809}],
		  "outbounds":[` + candidate("cand-01", "fallback.example") + `,` + candidate("cand-02", "preferred.example") + `,` + candidate("cand-03", "costly.example") + `,{"tag":"direct","protocol":"freedom"}],
		  "routing":{"rules":` + rules + `,"balancers":` + balancers + `}}]`
	}
	const catchAll = `{"type":"field","inboundTag":["socks","http"],"network":"tcp,udp","balancerTag":"bal"}`
	host := func(raw string) string {
		p := parseXrayJSON(raw)
		if p == nil || len(p.Servers) != 1 {
			t.Fatalf("got %v", p)
		}
		return p.Servers[0].Host
	}

	if got := host(config(`[{"type":"field","domain":["domain:2ip.ru"],"balancerTag":"bal"},`+catchAll+`]`,
		`[{"tag":"bal","selector":["cand-02","cand-03"],"fallbackTag":"cand-01","strategy":{"type":"leastLoad","settings":{"costs":[{"match":"cand-02","value":0},{"match":"cand-03","value":400000}]}}}]`)); got != "preferred.example" {
		t.Errorf("leastLoad pick = %q", got)
	}
	if got := host(config(`[`+catchAll+`]`, `[{"tag":"bal","selector":["cand-03","cand-02"],"fallbackTag":"cand-01"}]`)); got != "costly.example" {
		t.Errorf("selector order pick = %q", got)
	}
	// A regexp cost is skipped rather than guessed at.
	if got := host(config(`[`+catchAll+`]`, `[{"tag":"bal","selector":["cand-03","cand-02"],"strategy":{"settings":{"costs":[{"match":"cand-0","value":-1,"regexp":true},{"match":"cand-02","value":-5}]}}}]`)); got != "preferred.example" {
		t.Errorf("regexp cost pick = %q", got)
	}
	if got := host(config(`[{"type":"field","network":"tcp,udp","outboundTag":"cand-03"}]`, `[]`)); got != "costly.example" {
		t.Errorf("named catch-all = %q", got)
	}
	// An empty matcher is no matcher: the rule still catches everything.
	if got := host(config(`[{"type":"field","ip":"","domain":[],"outboundTag":"cand-03"}]`, `[]`)); got != "costly.example" {
		t.Errorf("empty matchers = %q", got)
	}
	for name, raw := range map[string]string{
		"narrow rule":         config(`[{"type":"field","domain":["example.com"],"balancerTag":"bal"}]`, `[]`),
		"dangling balancer":   config(`[`+catchAll+`]`, `[]`),
		"empty selector":      config(`[`+catchAll+`]`, `[{"tag":"bal","selector":["cand-99"]}]`),
		"foreign inbound":     config(`[{"type":"field","inboundTag":["tun-in"],"network":"tcp,udp","outboundTag":"cand-03"}]`, `[]`),
		"udp only":            config(`[{"type":"field","network":"udp","outboundTag":"cand-03"}]`, `[]`),
		"named but absent":    config(`[{"type":"field","outboundTag":"cand-99"}]`, `[]`),
		"string matcher":      config(`[{"type":"field","domain":"example.com","outboundTag":"cand-03"}]`, `[]`),
		"scalar matcher":      config(`[{"type":"field","port":443,"outboundTag":"cand-03"}]`, `[]`),
		"non-object rule":     config(`[42]`, `[]`),
		"non-object balancer": config(`[`+catchAll+`]`, `[7]`),
	} {
		if got := host(raw); got != "fallback.example" {
			t.Errorf("%s: pick = %q, want the first outbound", name, got)
		}
	}
	// Two outbounds sharing a tag: the first keeps the name.
	dup := `[{"outbounds":[` + candidate("same", "first.example") + `,` + candidate("same", "second.example") + `],"routing":{"rules":[{"outboundTag":"same"}]}}]`
	if got := host(dup); got != "first.example" {
		t.Errorf("duplicate tag pick = %q", got)
	}
	// Junk, protocol-less and untagged entries do not derail the pick.
	junk := xrayDoc(t, xrayConfig("J", "h.example.com"))
	outbounds := junk["outbounds"].([]any)
	delete(outbounds[0].(map[string]any), "tag")
	junk["outbounds"] = append([]any{42, map[string]any{"tag": "no-protocol-key"}}, outbounds...)
	if got := host(`[` + mustJSON(t, junk) + `]`); got != "h.example.com" {
		t.Errorf("junk pick = %q", got)
	}
}
