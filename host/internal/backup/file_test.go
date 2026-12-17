package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
)

const (
	linkNL  = "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=ws&path=%2Fws&host=cdn.example&security=tls&sni=nl.example#Amsterdam"
	linkHY2 = "hysteria2://pw@hy.example:443?obfs=salamander&obfs-password=ob&sni=hy.example#HY"
	linkSK  = "socks5://u:p@1.2.3.4:1080#SK"
	linkSTL = "shadowtls://pw@st.example:443?version=2&sni=st.example#STL"
)

var at = time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)

func srv(t *testing.T, uri string) *domain.Server {
	t.Helper()
	s, err := domain.ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fullState(t *testing.T) *store.State {
	t.Helper()
	st := store.NewState()
	nl, hy, sk, stl := srv(t, linkNL), srv(t, linkHY2), srv(t, linkSK), srv(t, linkSTL)
	nl.Source = domain.SourceSubscription
	st.Servers = append(st.Servers, nl, hy, sk, stl)
	st.Subscriptions = append(st.Subscriptions, &store.Subscription{
		ID: "11111111-1111-4111-8111-111111111111", Name: "Panel", URL: "https://panel.example/sub", IntervalMs: 3_600_000,
		ServerIDs: []string{nl.ID}, ProfileTitle: "Happ RU", LastSucceededAt: 1_700_000_000, LastAttemptAt: 1_700_000_000,
		Usage:   &domain.Usage{Upload: 1, Download: 2, Total: 3, Expire: 1_800_000_000},
		Routing: &domain.Routing{SourceSubscriptionID: "11111111-1111-4111-8111-111111111111", ProxyDomains: []string{"a.example"}, DirectDomains: []string{}, BlockDomains: []string{}},
	})
	st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{
		ID: "22222222-2222-4222-8222-222222222222", Name: "Happ RU", Source: "imported", SourceSubscriptionID: "11111111-1111-4111-8111-111111111111",
		Routing:   domain.Routing{SourceSubscriptionID: "11111111-1111-4111-8111-111111111111", ProxyDomains: []string{"a.example"}, DirectDomains: []string{}, BlockDomains: []string{}},
		CreatedAt: 1_700_000_000, UpdatedAt: 1_700_000_100,
	}, &store.RoutingProfile{
		ID: "33333333-3333-4333-8333-333333333333", Name: "Work", Source: "user", ForkedFromProfileID: "22222222-2222-4222-8222-222222222222",
		Routing:   domain.Routing{ProxyDomains: []string{}, DirectDomains: []string{"intranet.local"}, BlockDomains: []string{}, Mode: domain.RoutingRules},
		CreatedAt: 1_700_000_200, UpdatedAt: 1_700_000_300,
	})
	st.Identity = store.Identity{ClientHWID: "hw-local", Source: "generated", EnrolledAt: 1}
	st.Preferences.PreferredCore = "xray"
	st.Preferences.Theme = "mono"
	st.ExchangeMetadata = map[string]any{"accent": "cyan"}
	return st
}

// The file is the extension's shape: milliseconds, a single ws host, the
// hysteria2 obfs object, the socks version string, and none of this store's own
// derived fields.
func TestExportIsTheExtensionsShape(t *testing.T) {
	data, err := Export(fullState(t), at)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["kind"] != Kind || doc["format"] != float64(1) || doc["schemaVersion"] != float64(3) || doc["exportedAt"] != "2026-09-06T12:00:00.000Z" || doc["clientHwid"] != "hw-local" {
		t.Errorf("header = %v", doc)
	}
	servers := doc["servers"].([]any)
	if len(servers) != 4 {
		t.Fatalf("%d servers", len(servers))
	}
	nl := servers[0].(map[string]any)
	if _, has := nl["source"]; has {
		t.Error("source leaked into the file")
	}
	if _, has := nl["fingerprint"]; has {
		t.Error("fingerprint leaked into the file")
	}
	if nl["transport"].(map[string]any)["host"] != "cdn.example" {
		t.Errorf("ws host = %v, want a string", nl["transport"].(map[string]any)["host"])
	}
	hy := servers[1].(map[string]any)
	if obfs, ok := hy["obfs"].(map[string]any); !ok || obfs["type"] != "salamander" || obfs["password"] != "ob" {
		t.Errorf("hysteria2 obfs = %v", hy["obfs"])
	}
	if _, has := hy["obfsPassword"]; has {
		t.Error("obfsPassword leaked into the file")
	}
	sk := servers[2].(map[string]any)
	if sk["version"] != "5" {
		t.Errorf("socks version = %v", sk["version"])
	}
	if _, has := sk["socksVersion"]; has {
		t.Error("socksVersion leaked into the file")
	}
	if stl := servers[3].(map[string]any); stl["version"] != float64(2) {
		t.Errorf("shadowtls version = %v", stl["version"])
	}
	sub := doc["subscriptions"].([]any)[0].(map[string]any)
	if sub["lastFetched"] != float64(1_700_000_000_000) || sub["usage"].(map[string]any)["expire"] != float64(1_800_000_000_000) {
		t.Errorf("subscription times = %v", sub)
	}
	prof := doc["routingProfiles"].([]any)[0].(map[string]any)
	if prof["createdAt"] != float64(1_700_000_000_000) || prof["updatedAt"] != float64(1_700_000_100_000) {
		t.Errorf("profile times = %v", prof)
	}
	settings := doc["settings"].(map[string]any)
	// mono is a terminal theme; the browser gets dark. The metadata a browser
	// left comes back out.
	if settings["theme"] != "dark" || settings["preferredCore"] != "xray" || settings["language"] != "auto" || settings["accent"] != "cyan" || settings["keepServerOnSubscriptionDrop"] != true {
		t.Errorf("settings = %v", settings)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Error("file should end with a newline")
	}
}

func TestExportEmptyStore(t *testing.T) {
	data, err := Export(store.NewState(), at)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"servers": []`) || !strings.Contains(string(data), `"clientHwid": ""`) {
		t.Errorf("empty export:\n%s", data)
	}
	// light stays light; an expiry of zero is null.
	st := store.NewState()
	st.Preferences.Theme = "light"
	st.Subscriptions = append(st.Subscriptions, &store.Subscription{ID: "s", URL: "https://x", Usage: &domain.Usage{Total: 5}})
	data, _ = Export(st, at)
	if !strings.Contains(string(data), `"theme": "light"`) || !strings.Contains(string(data), `"expire": null`) || !strings.Contains(string(data), `"serverIds": []`) {
		t.Errorf("export:\n%s", data)
	}
}

// What went out comes back in, tunnel for tunnel.
func TestExportParseRoundTrip(t *testing.T) {
	st := fullState(t)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	f := parsed.Backup
	if f == nil || len(f.Servers) != 4 || len(f.Subscriptions) != 1 || len(f.Profiles) != 2 || len(f.Invalid) != 0 {
		t.Fatalf("file = %+v", f)
	}
	for i, s := range f.Servers {
		if s.Fingerprint != st.Servers[i].Fingerprint || s.ID != st.Servers[i].ID {
			t.Errorf("server %d: fingerprint/id changed: %+v vs %+v", i, s, st.Servers[i])
		}
	}
	hy := f.Servers[1]
	if hy.Obfs != "salamander" || hy.ObfsPassword != "ob" {
		t.Errorf("hysteria2 obfs = %q/%q", hy.Obfs, hy.ObfsPassword)
	}
	if f.Servers[2].SocksVersion != "5" || f.Servers[3].Version != 2 {
		t.Errorf("versions: socks %q shadowtls %d", f.Servers[2].SocksVersion, f.Servers[3].Version)
	}
	if f.Servers[0].Transport.FirstHost() != "cdn.example" {
		t.Errorf("ws host = %v", f.Servers[0].Transport.Host)
	}
	sub := f.Subscriptions[0]
	if sub.LastSucceededAt != 1_700_000_000 || sub.LastAttemptAt != 1_700_000_000 || sub.Usage.Expire != 1_800_000_000 || sub.Usage.Total != 3 || sub.ProfileTitle != "Happ RU" || sub.Routing == nil {
		t.Errorf("subscription = %+v", sub)
	}
	if f.Profiles[0].CreatedAt != 1_700_000_000 || f.Profiles[0].UpdatedAt != 1_700_000_100 || f.Profiles[1].ForkedFromProfileID != "22222222-2222-4222-8222-222222222222" {
		t.Errorf("profiles = %+v %+v", f.Profiles[0], f.Profiles[1])
	}
	if f.ClientHWID != "hw-local" || f.Settings["preferredCore"] != "xray" || f.Settings["accent"] != "cyan" || f.Format != 1 {
		t.Errorf("header: %+v", f)
	}
}

func TestParseRejects(t *testing.T) {
	for _, raw := range []string{"", "[1, 2]", `"a string"`, "vless://a", "{ not json", `{"route": {}}`, `{"kind":"noctis-routing-profile"}`,
		`{"kind":"noctis-routing-profile","routing":{"proxyDomains":"x"}}`, strings.Repeat("[", 70)} {
		if _, err := Parse([]byte(raw)); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q: err = %v", raw, err)
		}
	}
	_, err := Parse([]byte(`{"kind":"noctis-backup","format":2,"servers":[{"id":"a","raw":"vless://a"}]}`))
	if !errors.Is(err, ErrFutureFormat) || !strings.Contains(err.Error(), "format 2") {
		t.Errorf("future format: err = %v", err)
	}
}

// The extension's own tests' minimal entries read; what is not an entry is
// named and counted.
func TestParseExtensionShapes(t *testing.T) {
	doc := `{"kind":"noctis-backup","format":1,
	  "servers":[{"id":"a","protocol":"vless","name":"a","host":"example.com","port":443,"raw":"vless://a"},{"id":"b"},"nope",
	             {"id":"c","protocol":"weird","name":"c","host":"h","port":1,"raw":"x"},
	             {"id":"d","protocol":"vless","name":"d","host":"h","port":99999,"raw":"x"},
	             {"id":"e","protocol":"trojan","name":"Limit of devices reached","host":"0.0.0.0","port":1,"raw":"x"},
	             {"id":"f","protocol":"hysteria2","name":"f","host":"h","port":443,"raw":"x","obfs":{"type":"salamander","password":"ob"},"password":"pw"},
	             {"id":"g","protocol":"socks","name":"g","host":"h","port":1080,"raw":"x","version":"4a"},
	             {"id":"h","protocol":"vless","name":"h","host":"h","port":443,"raw":"x","transport":{"kind":"ws","path":"/","host":"cdn"}},
	             {"id":"i","protocol":"vless","name":"i","host":"h","port":443,"raw":"x","port":"443"}],
	  "subscriptions":[{"id":"s1"},{"id":"s2","url":"https://p/sub","serverIds":["a"],"lastFetched":1700000000000,"intervalMs":100,"usage":{"upload":1,"download":2,"total":3,"expire":null}},{"id":"s3","url":"https://q/sub","intervalMs":"x"},{"id":"s4","url":"https://r/sub"}],
	  "routingProfiles":[{"id":"p1","name":"x"},{"id":"p2","name":"Work","source":"bogus","routing":{"proxyDomains":["a"]},"createdAt":1000},{"id":"p3","name":"y","routing":{"mode":5}},{"id":"p4","name":"z","routing":{},"createdAt":"x"}],
	  "settings":{"theme":"dark","bindInterface":"eth0","accent":"storm"},
	  "clientHwid":"HW-1"}`
	parsed, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	f := parsed.Backup
	if len(f.Servers) != 4 || f.InvalidCounts.Servers != 6 {
		t.Errorf("servers %d invalid %d: %v", len(f.Servers), f.InvalidCounts.Servers, f.Invalid)
	}
	if f.Servers[1].Obfs != "salamander" || f.Servers[1].ObfsPassword != "ob" || f.Servers[2].SocksVersion != "4a" || f.Servers[3].Transport.FirstHost() != "cdn" {
		t.Errorf("conversions: %+v %+v %+v", f.Servers[1], f.Servers[2], f.Servers[3].Transport)
	}
	if f.Servers[0].Source != domain.SourceManual || f.Servers[0].Fingerprint == "" {
		t.Errorf("server 0 = %+v", f.Servers[0])
	}
	if len(f.Subscriptions) != 2 || f.InvalidCounts.Subscriptions != 2 || f.Subscriptions[0].Name != "https://p/sub" || f.Subscriptions[0].Usage.Expire != 0 || f.Subscriptions[0].LastSucceededAt != 1_700_000_000 {
		t.Errorf("subscriptions %+v invalid %v", f.Subscriptions, f.Invalid)
	}
	if f.Subscriptions[1].ServerIDs == nil || len(f.Subscriptions[1].ServerIDs) != 0 {
		t.Errorf("a subscription without members should have an empty list: %+v", f.Subscriptions[1])
	}
	if len(f.Profiles) != 1 || f.InvalidCounts.Profiles != 3 || f.Profiles[0].Source != "user" || f.Profiles[0].CreatedAt != 1 || f.Profiles[0].Routing.DirectDomains == nil {
		t.Errorf("profiles %+v invalid %v", f.Profiles, f.Invalid)
	}
	for _, want := range []string{"server 2: not a server entry", "server 4: unknown protocol", "server 5: missing host or port", "server 6: a panel placeholder", "server 10: does not read as a server",
		"subscription 1: not a subscription entry", "subscription 3: does not read", "routing profile 1: not a routing profile entry", "routing profile 3: does not read", "routing profile 4: does not read as a routing profile"} {
		found := false
		for _, r := range f.Invalid {
			if strings.Contains(r, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %q in %v", want, f.Invalid)
		}
	}
	// Only carried settings are kept; the file's device id is read.
	if len(f.Settings) != 2 || f.Settings["theme"] != "dark" || f.Settings["accent"] != "storm" || f.ClientHWID != "HW-1" {
		t.Errorf("settings %v hwid %q", f.Settings, f.ClientHWID)
	}
	// No format: format 0, which is older than this and reads.
	old, err := Parse([]byte(`{"kind":"noctis-backup","servers":[]}`))
	if err != nil || old.Backup.Format != 0 || !old.Backup.Empty() {
		t.Errorf("old file: %+v %v", old, err)
	}
}

// The JSON names of the SSR fields are the extension's, so an SSR server
// travels through the backup file unchanged in both directions.
func TestSSRRoundTrip(t *testing.T) {
	s := srv(t, "ssr://cHJveHkuZXhhbXBsZS5jb206ODM4ODphdXRoX2FlczEyOF9tZDU6YWVzLTI1Ni1jZmI6dGxzMS4yX3RpY2tldF9hdXRoOmNHRnpjdy8_b2Jmc3BhcmFtPVkyUnVMbVY0WVcxd2JHVXVZMjl0JnByb3RvcGFyYW09TVRJek9tRmlZdyZyZW1hcmtzPVZHOXJlVzg")
	st := store.NewState()
	st.Servers = append(st.Servers, s)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"protocol": "ssr"`, `"ssrProtocol": "auth_aes128_md5"`, `"protocolParam": "123:abc"`, `"obfsParam": "cdn.example.com"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export lacks %s:\n%s", want, data)
		}
	}
	parsed, err := Parse(data)
	if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	back := parsed.Backup.Servers[0]
	if back.Protocol != domain.SSR || back.SSRProtocol != "auth_aes128_md5" || back.SSRProtocolParam != "123:abc" ||
		back.ObfsParam != "cdn.example.com" || back.Method != "aes-256-cfb" || back.Password != "pass" || back.Fingerprint != s.Fingerprint {
		t.Errorf("got %+v", back)
	}
}

// Snell has no share link: its raw text is one Clash entry as JSON. Its JSON
// names are the extension's, so it travels through a backup unchanged.
func TestSnellRoundTrip(t *testing.T) {
	p := domain.ParsePayload(`{"proxies":[{"name":"Snell","type":"snell","server":"proxy.example.com","port":443,"psk":"SECRETPSK","version":3,"obfs-opts":{"mode":"http","host":"bing.com"}}]}`)
	if p == nil || len(p.Servers) != 1 {
		t.Fatalf("parse: %+v", p)
	}
	s := p.Servers[0]
	st := store.NewState()
	st.Servers = append(st.Servers, s)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"protocol": "snell"`, `"psk": "SECRETPSK"`, `"version": 3`, `"obfs": "http"`, `"obfsHost": "bing.com"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export lacks %s:\n%s", want, data)
		}
	}
	parsed, err := Parse(data)
	if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	back := parsed.Backup.Servers[0]
	if back.Protocol != domain.Snell || back.PSK != "SECRETPSK" || back.Version != 3 || back.Obfs != "http" ||
		back.ObfsHost != "bing.com" || back.Fingerprint != s.Fingerprint {
		t.Errorf("got %+v", back)
	}
}

// A Mieru link crosses to the extension as the same JSON shape (its carrier is
// `mieruTransport`, since `transport` is the stream-layer object) and reads
// back with the same fingerprint.
func TestMieruRoundTrip(t *testing.T) {
	s, err := domain.ParseURI("mierus://baozi:SECRETPASS@proxy.example.com?handshake-mode=HANDSHAKE_NO_WAIT&multiplexing=MULTIPLEXING_HIGH&port=9998-9999&profile=default&protocol=UDP&traffic-pattern=CCoQAQ%3D%3D#Mieru")
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewState()
	st.Servers = append(st.Servers, s)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"protocol": "mieru"`, `"user": "baozi"`, `"password": "SECRETPASS"`, `"mieruTransport": "UDP"`,
		`"portRange": "9998-9999"`, `"multiplexing": "MULTIPLEXING_HIGH"`, `"handshakeMode": "HANDSHAKE_NO_WAIT"`,
		`"trafficPattern": "CCoQAQ=="`, `"profile": "default"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export lacks %s:\n%s", want, data)
		}
	}
	parsed, err := Parse(data)
	if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	back := parsed.Backup.Servers[0]
	if back.Protocol != domain.Mieru || back.User != "baozi" || back.MieruTransport != "UDP" || back.PortRange != "9998-9999" ||
		back.TrafficPattern != "CCoQAQ==" || back.Fingerprint != s.Fingerprint {
		t.Errorf("got %+v", back)
	}
}

// An AmneziaWG server read from a .conf crosses to the extension as the same
// JSON shape, amnezia numbers and strings included, and reads back with the
// same fingerprint.
func TestAmneziaBackupRoundTrip(t *testing.T) {
	const conf = `[Interface]
PrivateKey = PRIV
Address = 10.0.0.2/32
MTU = 1420
Jc = 4
S1 = 0
H2 = 100-200

[Peer]
PublicKey = PEER
Endpoint = vpn.example.com:51820
`
	p := domain.ParsePayload(conf)
	if p.Format != "wireguard-conf" || len(p.Servers) != 1 {
		t.Fatalf("parse conf: %+v", p)
	}
	s := p.Servers[0]
	s.Source = domain.SourceSubscription
	st := store.NewState()
	st.Servers = append(st.Servers, s)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"amnezia"`, `"jc": 4`, `"s1": 0`, `"h2": "100-200"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export lacks %s:\n%s", want, data)
		}
	}
	parsed, err := Parse(data)
	if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	back := parsed.Backup.Servers[0]
	if back.Amnezia == nil || back.Amnezia.JC == nil || *back.Amnezia.JC != 4 || back.Amnezia.S1 == nil || *back.Amnezia.S1 != 0 ||
		back.Amnezia.H2 == nil || *back.Amnezia.H2 != "100-200" || back.Amnezia.H1 != nil || back.Fingerprint != s.Fingerprint {
		t.Errorf("got %+v amnezia=%+v", back, back.Amnezia)
	}
}

// An OpenVPN server read from a .ovpn crosses to the extension under the keys
// of its OpenVpnServer, askCredentials included, and reads back unchanged.
func TestOpenVPNBackupRoundTrip(t *testing.T) {
	const ovpn = "client\nremote vpn.example.com 443 tcp\ncipher AES-256-GCM\nping 10\ntls-auth ta.key 1\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n" +
		"<ca>\n-----BEGIN CERTIFICATE-----\nZHVtbXktY2E=\n-----END CERTIFICATE-----\n</ca>\n"
	p := domain.ParsePayload(ovpn)
	if p.Format != "openvpn-conf" || len(p.Servers) != 1 {
		t.Fatalf("parse ovpn: %+v", p)
	}
	s := p.Servers[0]
	s.Source = domain.SourceManual
	st := store.NewState()
	st.Servers = append(st.Servers, s)
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"proto": "tcp"`, `"ca": "-----BEGIN CERTIFICATE`, `"cipher": "AES-256-GCM"`, `"ping": 10`, `"username": "user"`,
		`"password": "pass"`, `"askCredentials": false`, `"unrunnable": [`, `"tls-auth ta.key 1"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export lacks %s:\n%s", want, data)
		}
	}
	parsed, err := Parse(data)
	if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	back := parsed.Backup.Servers[0]
	if back.Protocol != domain.OpenVPN || back.Proto != "tcp" || back.Username != "user" || back.Password != "pass" || back.Ping != 10 ||
		!reflect.DeepEqual(back.Unrunnable, s.Unrunnable) || !reflect.DeepEqual(back.Unsupported, s.Unsupported) || back.Fingerprint != s.Fingerprint {
		t.Errorf("got %+v", back)
	}
}

// `ca` is a required string in the extension's OpenVpnServer, empty for a
// profile that names its CA as a file.
func TestOpenVPNBackupKeepsAnEmptyCA(t *testing.T) {
	p := domain.ParsePayload("client\nremote vpn.example.com 1194\nca ca.crt\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n")
	if len(p.Servers) != 1 || p.Servers[0].CA != "" {
		t.Fatalf("parse: %+v", p)
	}
	st := store.NewState()
	st.Servers = append(st.Servers, p.Servers[0])
	data, err := Export(st, at)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"ca": ""`) {
		t.Errorf("export lacks an empty ca:\n%s", data)
	}
}

func TestParseProfileFile(t *testing.T) {
	parsed, err := Parse([]byte(`{"kind":"noctis-routing-profile","format":1,"name":"  Work ","routing":{"proxyDomains":["a.example"],"sourceSubscriptionId":"s1","mode":"rules"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Profile == nil || parsed.Profile.Name != "Work" || parsed.Profile.Routing.SourceSubscriptionID != "" || parsed.Profile.Routing.Mode != domain.RoutingRules || parsed.Profile.Routing.BlockDomains == nil {
		t.Errorf("profile = %+v", parsed.Profile)
	}
	nameless, _ := Parse([]byte(`{"kind":"noctis-routing-profile","routing":{}}`))
	if nameless.Profile.Name != "" {
		t.Errorf("name = %q", nameless.Profile.Name)
	}
}

func TestFileName(t *testing.T) {
	if got := FileName(at); got != "noctis-backup-2026-09-06.json" {
		t.Errorf("got %q", got)
	}
}

// A server that cannot be rendered fails the export rather than writing a
// truncated file.
func TestExportEncodeFailure(t *testing.T) {
	st := store.NewState()
	s := srv(t, linkNL)
	s.Transport.Extra = map[string]any{"bad": make(chan int)}
	st.Servers = append(st.Servers, s)
	if _, err := Export(st, at); err == nil {
		t.Fatal("want an encode failure")
	}
}

// A NaïveProxy server crosses to the extension under the keys of its
// NaiveServer; `quic` is a required boolean there, so a TCP server writes it
// as false, and the headers read back as the same map.
func TestNaiveBackupRoundTrip(t *testing.T) {
	for _, link := range []string{
		"naive+quic://user:pass@proxy.example.com:8443?extra-headers=X-Custom%3A%20one&sni=front.example.com#Q",
		"naive+https://user:pass@proxy.example.com:443#T",
	} {
		s := domain.ParsePayload(link).Servers[0]
		s.Source = domain.SourceManual
		st := store.NewState()
		st.Servers = append(st.Servers, s)
		data, err := Export(st, at)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"protocol": "naive"`, `"username": "user"`, `"password": "pass"`, fmt.Sprintf(`"quic": %t`, s.QUIC)} {
			if !strings.Contains(string(data), want) {
				t.Errorf("export lacks %s:\n%s", want, data)
			}
		}
		parsed, err := Parse(data)
		if err != nil || parsed.Backup == nil || len(parsed.Backup.Servers) != 1 {
			t.Fatalf("parse: %v %+v", err, parsed)
		}
		back := parsed.Backup.Servers[0]
		if back.Protocol != domain.Naive || back.QUIC != s.QUIC || back.Username != "user" || !reflect.DeepEqual(back.ExtraHeaders, s.ExtraHeaders) ||
			back.Security == nil || back.Security.ServerName != s.Security.ServerName || back.Fingerprint != s.Fingerprint {
			t.Errorf("got %+v", back)
		}
	}
}
