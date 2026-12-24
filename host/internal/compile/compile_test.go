package compile

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"noctis/internal/domain"
)

// update rewrites the golden files: `go test ./internal/compile -update`. The
// diff is then reviewed like any other change; a golden is never accepted by
// the test that produced it.
var update = flag.Bool("update", false, "rewrite the golden configs")

func srv(t *testing.T, uri string) *domain.Server {
	t.Helper()
	s, err := domain.ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fixtures are the servers the golden set is built from: one per protocol,
// each exercising the fields that make its config different.
var fixtures = map[string]string{
	"vless-reality":     "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?security=reality&sni=yahoo.com&pbk=PUBKEY&sid=5a&fp=chrome&flow=xtls-rprx-vision&spx=%2F#NL",
	"vless-ws-tls":      "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=ws&path=%2Fws&host=cdn.example&security=tls&sni=nl.example&alpn=h2,http%2F1.1&fp=firefox&allowInsecure=1#WS",
	"vless-grpc-multi":  "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=grpc&serviceName=svc&mode=multi&security=tls#GRPC",
	"vless-xhttp":       "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=xhttp&path=%2Fx&host=x.example&mode=auto&extra=%7B%22xmux%22%3A%7B%22maxConnections%22%3A4%7D%2C%22path%22%3A%22%2Fstale%22%7D&security=tls#XHTTP",
	"vless-httpupgrade": "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=httpupgrade&path=%2Fup&host=cdn.example#HU",
	"vless-h2":          "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=http&path=%2Fh2&host=a.example,b.example&security=tls#H2",
	"vless-quic":        "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@q.example:443?type=quic&security=tls&sni=q.example&fp=chrome&allowInsecure=1#QUIC",
	"vmess-quic":        "vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@q.example:443?type=quic&security=tls&sni=q.example&alpn=h2#VMQUIC",
	"trojan-quic":       "trojan://hunter2@q.example:443?type=quic&sni=q.example#TrojanQUIC",
	"vless-kcp":         "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:4443?type=kcp&seed=s3cret&headerType=wechat-video#KCP",
	"vmess-kcp":         "vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:4443?type=mkcp&seed=s3cret&scy=aes-128-gcm#VMKCP",
	"vless-kcp-plain":   "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:4443?type=kcp#KCPPlain",
	"vless-kcp-dns":     "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@k.example:4443?type=kcp&headerType=dns&host=d.example.com#KCPDNS",
	"vmess":             "vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@vm.example:443?type=ws&path=%2Fv&security=tls&scy=aes-128-gcm&aid=4#VM",
	"trojan":            "trojan://hunter2@de.example:443?sni=de.example#Frankfurt",
	"trojan-plain":      "trojan://hunter2@de.example:443?security=none#Plain",
	"shadowsocks":       "ss://aes-256-gcm:pw@1.2.3.4:8388?plugin=obfs-local%3Bobfs%3Dhttp#NYC",
	"mieru":             "mierus://user:pass@proxy.example.com?handshake-mode=HANDSHAKE_NO_WAIT&multiplexing=MULTIPLEXING_HIGH&port=6666&profile=default&protocol=TCP&traffic-pattern=CCoQARoECAEQCiIYCAMQASoIMDAwMTAyMDMqCDA0MDUwNjA3#Mieru",
	"mieru-range":       "mierus://user:pass@proxy.example.com?port=9998-9999&profile=default&protocol=UDP#MieruRange",
	"naive-https":       "naive+https://user:pass@proxy.example.com:443?extra-headers=X-Custom%3A%20one%0D%0Ax-lower%3A%20two&sni=front.example.com#Naive",
	"naive-quic":        "naive+quic://user:pass@proxy.example.com:8443?extra-headers=X-Custom%3A%20one&sni=front.example.com#NaiveQUIC",
	"ssr":               "ssr://cHJveHkuZXhhbXBsZS5jb206ODM4ODphdXRoX2FlczEyOF9tZDU6YWVzLTI1Ni1jZmI6dGxzMS4yX3RpY2tldF9hdXRoOmNHRnpjdy8_b2Jmc3BhcmFtPVkyUnVMbVY0WVcxd2JHVXVZMjl0JnByb3RvcGFyYW09TVRJek9tRmlZdyZyZW1hcmtzPVZHOXJlVzg",
	"hysteria2":         "hysteria2://pw@hy.example:443?obfs=salamander&obfs-password=ob&sni=hy.example&insecure=1&upmbps=100&downmbps=200#HY2",
	"hysteria":          "hysteria://h1.example:443?auth=secret&obfsParam=xplus&upmbps=50&downmbps=150&peer=h1.example#HY1",
	"tuic":              "tuic://d342d11e-d424-4583-b36e-524ab1f0afa4:pw@t.example:443?congestion_control=bbr&udp_relay_mode=native&sni=t.example#TUIC",
	"wireguard":         "wireguard://PRIV@wg.example:51820?publickey=PEER&presharedkey=PSK&address=10.0.0.2%2F32,fd00%3A%3A2%2F128&mtu=1420&reserved=1,2,3#WG",
	"wireguard-awg":     "wireguard://PRIV@vpn.example.com:51820?publickey=PEER&address=10.0.0.2%2F32&mtu=1420&jc=4&jmin=40&jmax=70&s1=0&h1=1&h2=100-200&i1=%3Cb%200xdeadbeef%3E&itime=30#AWG",
	"anytls":            "anytls://pw@a.example:443?sni=a.example#ANY",
	"shadowtls":         "shadowtls://pw@st.example:443?version=2&sni=st.example#STL",
	"ssh":               "ssh://root:pw@s.example:22#SSH",
	"socks":             "socks5://user:pass@1.2.3.4:1080#SK",
	"http":              "https://user:pass@p.example:8443#HTTPS",
}

// routing is the rule set the rules-mode goldens use: every bucket kind, a
// wildcard, an unknown geo category, prefixed codes and a non-default order.
func routing() *domain.Routing {
	return &domain.Routing{
		ProxyDomains: []string{"proxy.example", "rutracker.*"}, DirectDomains: []string{"intranet.local"}, BlockDomains: []string{"ads.example"},
		ProxyGeosite: []string{"geosite:youtube", "telegram", "win-spy"}, DirectGeosite: []string{"private"}, BlockGeosite: []string{"category-ads-all"},
		ProxyGeoIP: []string{"geoip:us"}, DirectGeoIP: []string{"ru", "private"}, BlockGeoIP: nil,
		RuleOrder: "block-proxy-direct",
	}
}

func mixed(port int) []Endpoint {
	return []Endpoint{{Tag: "mixed-in", Kind: EndpointMixed, Port: port}}
}

func socksHTTP() []Endpoint {
	return []Endpoint{{Tag: "socks-in", Kind: EndpointSOCKS, Port: 1080}, {Tag: "http-in", Kind: EndpointHTTP, Port: 1081}}
}

// variants are the option sets every fixture is compiled with, where the core
// can carry it.
var variants = []struct {
	name string
	opts Options
}{
	{"singbox", Options{Core: domain.CoreSingBox, CoreVersion: "1.13.21", Endpoints: mixed(1080)}},
	{"singbox-rules", Options{Core: domain.CoreSingBox, CoreVersion: "1.13.21", Endpoints: mixed(1080), Mode: domain.RoutingRules, Routing: routing(),
		BindInterface: "en0", ClashAPI: &ClashAPI{Addr: "127.0.0.1:9090", Secret: "s3cret"}, DNSRemote: "tls://9.9.9.9", LogLevel: "debug"}},
	{"singbox-legacy", Options{Core: domain.CoreSingBox, CoreVersion: "1.10.7", Endpoints: socksHTTP(), Mode: domain.RoutingRules, Routing: routing(), BindInterface: "en0"}},
	{"xray", Options{Core: domain.CoreXray, Endpoints: socksHTTP(), Mode: domain.RoutingRules, Routing: routing(), BindInterface: "en0", LogLevel: "info"}},
	{"xray-direct", Options{Core: domain.CoreXray, Endpoints: socksHTTP(), Mode: domain.RoutingDirect, LogLevel: "fatal"}},
	{"mihomo", Options{Core: domain.CoreMihomo, Endpoints: mixed(7890), Mode: domain.RoutingRules, Routing: routing(), BindInterface: "en0",
		ClashAPI: &ClashAPI{Addr: "127.0.0.1:9090", Secret: "s3cret"}, LogLevel: "trace"}},
}

func TestGolden(t *testing.T) {
	names := make([]string, 0, len(fixtures))
	for name := range fixtures {
		names = append(names, name)
	}
	for _, name := range names {
		s := srv(t, fixtures[name])
		for _, v := range variants {
			res, err := Build(s, v.opts)
			if err != nil {
				if errors.Is(err, ErrUnsupported) {
					continue
				}
				t.Fatalf("%s/%s: %v", name, v.name, err)
			}
			if res.Digest == "" || res.Core != v.opts.Core || len(res.Endpoints) != len(v.opts.Endpoints) {
				t.Errorf("%s/%s: result = %+v", name, v.name, res)
			}
			path := filepath.Join("testdata", name+"."+v.name+"."+res.Format)
			if *update {
				if err := os.WriteFile(path, res.Config, 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%s: %v (run with -update)", path, err)
			}
			if string(want) != string(res.Config) {
				t.Errorf("%s differs from the golden; run with -update and review the diff\n--- got\n%s", path, res.Config)
			}
			// Every config is well-formed in its format.
			if res.Format == "json" {
				var doc map[string]any
				if err := json.Unmarshal(res.Config, &doc); err != nil {
					t.Errorf("%s: not JSON: %v", path, err)
				}
			} else {
				var doc map[string]any
				if err := yaml.Unmarshal(res.Config, &doc); err != nil {
					t.Errorf("%s: not YAML: %v", path, err)
				}
			}
			// The credential is in there: a config without it is useless.
			if !domain.ContainsSecret(s, string(res.Config)) && len(domain.Credentials(s)) > 0 {
				t.Errorf("%s: no credential in the config", path)
			}
			// And the same build again is the same bytes.
			again, _ := Build(s, v.opts)
			if again.Digest != res.Digest {
				t.Errorf("%s: two builds differ", path)
			}
		}
	}
}

// Every protocol has at least one golden per core that can run it.
func TestGoldenCoverage(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, e := range entries {
		count[strings.SplitN(e.Name(), ".", 2)[0]]++
	}
	for name := range fixtures {
		if count[name] == 0 {
			t.Errorf("%s has no golden", name)
		}
	}
}

// sing-box's QUIC transport takes plain TLS: a uTLS fingerprint passes `check`
// and then fails every connection, and a server that offers no ALPN refuses the
// h3-only default. Both are measured facts, so the config says them.
func TestSingBoxQUICTLS(t *testing.T) {
	tlsOf := func(link string) map[string]any {
		t.Helper()
		out := (&builder{opts: Options{Core: domain.CoreSingBox}}).mustOutbound(t, srv(t, link))
		return out["tls"].(map[string]any)
	}
	for name, link := range map[string]string{
		"vless":  fixtures["vless-quic"],
		"vmess":  fixtures["vmess-quic"],
		"trojan": fixtures["trojan-quic"],
	} {
		if _, has := tlsOf(link)["utls"]; has {
			t.Errorf("%s over quic carries utls", name)
		}
	}
	if got := tlsOf(fixtures["trojan-quic"])["alpn"]; !reflect.DeepEqual(got, []string{"h3", "h2", "http/1.1"}) {
		t.Errorf("default alpn = %v", got)
	}
	if got := tlsOf(fixtures["vmess-quic"])["alpn"]; !reflect.DeepEqual(got, []string{"h2"}) {
		t.Errorf("server alpn = %v, want it kept as [h2]", got)
	}
	// Any other transport keeps its fingerprint and gets no ALPN of its own.
	ws := tlsOf("trojan://hunter2@de.example:443?type=ws&sni=de.example")
	if _, has := ws["utls"]; !has {
		t.Error("ws lost its utls")
	}
	if _, has := ws["alpn"]; has {
		t.Errorf("ws got an alpn: %v", ws["alpn"])
	}
}

// Hysteria, Hysteria 2 and TUIC dial over QUIC too, so the same rule holds:
// no uTLS fingerprint, even one the link names, and no ALPN of Noctis's own.
func TestSingBoxQUICProtocolsTakeNoUTLS(t *testing.T) {
	for _, name := range []string{"hysteria2", "hysteria", "tuic"} {
		for _, link := range []string{fixtures[name], strings.Replace(fixtures[name], "#", "&fp=chrome#", 1)} {
			out := (&builder{opts: Options{Core: domain.CoreSingBox}}).mustOutbound(t, srv(t, link))
			tls := out["tls"].(map[string]any)
			if _, has := tls["utls"]; has {
				t.Errorf("%s carries utls: %s", name, link)
			}
			if _, has := tls["alpn"]; has {
				t.Errorf("%s got an alpn it did not ask for: %v", name, tls["alpn"])
			}
		}
	}
}

func (b *builder) mustOutbound(t *testing.T, s *domain.Server) map[string]any {
	t.Helper()
	out, err := b.singBoxOutbound(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSupportAndVersionGate(t *testing.T) {
	hy := srv(t, fixtures["hysteria2"])
	_, err := Build(hy, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "sing-box, mihomo can run it") {
		t.Errorf("xray/hysteria2: %v", err)
	}
	meek := srv(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=meek#K")
	if _, err := Build(meek, Options{Endpoints: mixed(1)}); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), `transport "meek"`) {
		t.Errorf("meek: %v", err)
	}
	// sing-box needs a version to pick a schema.
	if _, err := Build(srv(t, fixtures["trojan"]), Options{Endpoints: mixed(1)}); !errors.Is(err, ErrVersionUnknown) {
		t.Errorf("no version: %v", err)
	}
	if _, err := Build(srv(t, fixtures["trojan"]), Options{Endpoints: mixed(1), CoreVersion: "dev"}); !errors.Is(err, ErrVersionUnknown) {
		t.Errorf("bad version: %v", err)
	}
	legacy, err := Build(srv(t, fixtures["trojan"]), Options{Endpoints: mixed(1), CoreVersion: "1.11.9"})
	if err != nil || legacy.Variant != VariantSingBoxLegacy {
		t.Errorf("1.11: %v %v", legacy, err)
	}
	modern, err := Build(srv(t, fixtures["trojan"]), Options{Endpoints: mixed(1), CoreVersion: "v1.12.0"})
	if err != nil || modern.Variant != VariantSingBox {
		t.Errorf("1.12: %v %v", modern, err)
	}
	if _, err := Build(srv(t, fixtures["trojan"]), Options{Core: "other", Endpoints: mixed(1)}); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("unknown core: %v", err)
	}
	// A builder failure on a server the matrix admits surfaces from Build.
	anyReality := &domain.Server{Protocol: domain.AnyTLS, Host: "h", Port: 1, Password: "p", Security: &domain.Security{Kind: domain.SecurityReality, ServerName: "s", PublicKey: "k"}}
	if _, err := Build(anyReality, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("anytls reality via Build: %v", err)
	}
}

func TestEndpointChecks(t *testing.T) {
	tr := srv(t, fixtures["trojan"])
	cases := map[string][]Endpoint{
		"none":    nil,
		"no tag":  {{Kind: EndpointSOCKS, Port: 1}},
		"dup tag": {{Tag: "a", Kind: EndpointSOCKS, Port: 1}, {Tag: "a", Kind: EndpointHTTP, Port: 2}},
		// The broker's capture owns the interface; no session config opens one.
		"tun on sing-box": {{Tag: "t", Kind: EndpointTUN, Inet4Address: "172.19.0.1/30"}},
		"tun on mihomo":   {{Tag: "t", Kind: EndpointTUN, Inet4Address: "172.19.0.1/30"}},
		"mixed on xray":   {{Tag: "m", Kind: EndpointMixed, Port: 1}},
		"port range":      {{Tag: "s", Kind: EndpointSOCKS, Port: 70000}},
	}
	for name, eps := range cases {
		core := domain.CoreSingBox
		switch name {
		case "mixed on xray":
			core = domain.CoreXray
		case "tun on mihomo":
			core = domain.CoreMihomo
		}
		if _, err := Build(tr, Options{Core: core, CoreVersion: "1.13.0", Endpoints: eps}); !errors.Is(err, ErrEndpoint) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// The listen address defaults to loopback.
	res, err := Build(tr, Options{Core: domain.CoreXray, Endpoints: []Endpoint{{Tag: "s", Kind: EndpointSOCKS, Port: 1080}}})
	if err != nil || res.Endpoints[0].Listen != DefaultListen || !strings.Contains(string(res.Config), `"listen": "127.0.0.1"`) {
		t.Errorf("listen default: %v %v", res, err)
	}
}

func TestWarnings(t *testing.T) {
	grpc := srv(t, fixtures["vless-grpc-multi"])
	res, _ := Build(grpc, Options{CoreVersion: "1.13.0", Endpoints: mixed(1)})
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `grpc mode "multi"`) {
		t.Errorf("sing-box grpc: %v", res.Warnings)
	}
	res, _ = Build(grpc, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if len(res.Warnings) != 0 || !strings.Contains(string(res.Config), `"multiMode": true`) {
		t.Errorf("xray grpc: %v\n%s", res.Warnings, res.Config)
	}
	reality := srv(t, fixtures["vless-reality"])
	res, _ = Build(reality, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "spiderX") {
		t.Errorf("mihomo spiderX: %v", res.Warnings)
	}
	res, _ = Build(reality, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if len(res.Warnings) != 0 || !strings.Contains(string(res.Config), `"spiderX": "/"`) {
		t.Errorf("xray spiderX: %v", res.Warnings)
	}
	// Stats where the core has none.
	api := &ClashAPI{Addr: "127.0.0.1:1", Secret: "x"}
	res, _ = Build(reality, Options{Core: domain.CoreXray, Endpoints: socksHTTP(), ClashAPI: api})
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "Clash API") {
		t.Errorf("xray api: %v", res.Warnings)
	}
	res, _ = Build(srv(t, fixtures["trojan"]), Options{CoreVersion: "1.10.7", Endpoints: mixed(1), ClashAPI: api})
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "older than 1.12") {
		t.Errorf("legacy api: %v", res.Warnings)
	}
	// An unknown geo category is dropped for sing-box, kept for the cores
	// that read geosite.dat.
	res, _ = Build(srv(t, fixtures["trojan"]), Options{CoreVersion: "1.13.0", Endpoints: mixed(1), Mode: domain.RoutingRules, Routing: routing()})
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, `geosite category "win-spy"`) || !strings.Contains(joined, `geoip category "private"`) || strings.Contains(string(res.Config), "win-spy") {
		t.Errorf("sing-box unknown geo: %v\n%s", res.Warnings, res.Config)
	}
	res, _ = Build(srv(t, fixtures["trojan"]), Options{Core: domain.CoreXray, Endpoints: socksHTTP(), Mode: domain.RoutingRules, Routing: routing()})
	if len(res.Warnings) != 0 || !strings.Contains(string(res.Config), "geosite:win-spy") {
		t.Errorf("xray keeps geo: %v", res.Warnings)
	}
}

func TestRulesShape(t *testing.T) {
	tr := srv(t, fixtures["trojan"])
	res, _ := Build(tr, Options{CoreVersion: "1.13.0", Endpoints: mixed(1), Mode: domain.RoutingRules, Routing: routing()})
	var doc struct {
		Route struct {
			Rules   []map[string]any `json:"rules"`
			RuleSet []map[string]any `json:"rule_set"`
			Final   string           `json:"final"`
		} `json:"route"`
	}
	if err := json.Unmarshal(res.Config, &doc); err != nil {
		t.Fatal(err)
	}
	// sniff, hijack-dns, then block-proxy-direct: the order the profile named.
	kinds := []string{}
	for _, r := range doc.Route.Rules {
		switch {
		case r["action"] == "sniff":
			kinds = append(kinds, "sniff")
		case r["action"] == "hijack-dns":
			kinds = append(kinds, "dns")
		case r["action"] == "reject":
			kinds = append(kinds, "block")
		case r["outbound"] == ProxyTag:
			kinds = append(kinds, "proxy")
		case r["outbound"] == "direct":
			kinds = append(kinds, "direct")
		}
	}
	want := "sniff dns block block proxy proxy proxy proxy direct direct direct"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("rule order:\n got %s\nwant %s", got, want)
	}
	if doc.Route.Final != "direct" || len(doc.Route.RuleSet) != 6 {
		t.Errorf("final %q rule sets %d", doc.Route.Final, len(doc.Route.RuleSet))
	}
	// A wildcard is a regex rule, not a suffix.
	if !strings.Contains(string(res.Config), `"^(?:.*\\.)?rutracker\\..*$"`) || strings.Contains(string(res.Config), `"rutracker.*"`) {
		t.Errorf("wildcard:\n%s", res.Config)
	}
	// Global mode: no imported rules, final is the proxy; direct: final direct.
	global, _ := Build(tr, Options{CoreVersion: "1.13.0", Endpoints: mixed(1), Routing: routing()})
	if !strings.Contains(string(global.Config), `"final": "proxy-out"`) || strings.Contains(string(global.Config), "rutracker") {
		t.Errorf("global:\n%s", global.Config)
	}
	direct, _ := Build(tr, Options{CoreVersion: "1.13.0", Endpoints: mixed(1), Mode: domain.RoutingDirect, Routing: routing()})
	if !strings.Contains(string(direct.Config), `"final": "direct"`) || strings.Contains(string(direct.Config), "rutracker") {
		t.Errorf("direct:\n%s", direct.Config)
	}
	// Rules mode with no profile falls through to direct, in every variant.
	for _, opts := range []Options{
		{CoreVersion: "1.13.0", Endpoints: mixed(1), Mode: domain.RoutingRules},
		{CoreVersion: "1.10.0", Endpoints: mixed(1), Mode: domain.RoutingRules},
		{Core: domain.CoreXray, Endpoints: socksHTTP(), Mode: domain.RoutingRules},
		{Core: domain.CoreMihomo, Endpoints: mixed(1), Mode: domain.RoutingRules},
	} {
		res, err := Build(tr, opts)
		if err != nil {
			t.Fatal(err)
		}
		cfg := string(res.Config)
		if !(strings.Contains(cfg, `"final": "direct"`) || strings.Contains(cfg, `"outboundTag": "direct"`) || strings.Contains(cfg, "MATCH,DIRECT")) {
			t.Errorf("%s rules without profile:\n%s", res.Variant, cfg)
		}
	}
	// A profile that sends the rest through the server ends that way in every
	// variant. Its `final` is not what says so: the extension's editor writes
	// "proxy" there for every profile, whatever the traffic does.
	rest := func(unmatched string) *domain.Routing {
		r := domain.NewRouting()
		r.Final, r.Unmatched = "proxy", unmatched
		return r
	}
	for _, c := range []struct {
		opts          Options
		proxy, direct string
	}{
		{Options{CoreVersion: "1.13.0", Endpoints: mixed(1)}, `"final": "proxy-out"`, `"final": "direct"`},
		{Options{CoreVersion: "1.10.0", Endpoints: mixed(1)}, `"final": "proxy-out"`, `"final": "direct"`},
		{Options{Core: domain.CoreXray, Endpoints: socksHTTP()}, `"outboundTag": "proxy-out"`, `"outboundTag": "direct"`},
		{Options{Core: domain.CoreMihomo, Endpoints: mixed(1)}, "MATCH,proxy-out", "MATCH,DIRECT"},
	} {
		for unmatched, want := range map[string]string{"proxy": c.proxy, "direct": c.direct, "": c.direct} {
			opts := c.opts
			opts.Mode, opts.Routing = domain.RoutingRules, rest(unmatched)
			res, err := Build(tr, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(res.Config), want) {
				t.Errorf("%s, unmatched %q: no %s in\n%s", res.Variant, unmatched, want, res.Config)
			}
		}
	}
	// A rule set that says nothing adds no rules at all.
	empty, _ := Build(tr, Options{Core: domain.CoreXray, Endpoints: socksHTTP(), Mode: domain.RoutingRules, Routing: domain.NewRouting()})
	if strings.Count(string(empty.Config), `"type": "field"`) != 1 {
		t.Errorf("empty routing:\n%s", empty.Config)
	}
}

func TestTypedDNSServer(t *testing.T) {
	cases := map[string]map[string]any{
		"1.1.1.1":                         {"type": "udp", "server": "1.1.1.1"},
		"https://1.1.1.1/dns-query":       {"type": "https", "server": "1.1.1.1"},
		"https://dns.example:8443/custom": {"type": "https", "server": "dns.example", "server_port": 8443, "path": "/custom"},
		"h3://dns.example/q":              {"type": "h3", "server": "dns.example", "path": "/q"},
		"tls://9.9.9.9":                   {"type": "tls", "server": "9.9.9.9"},
		"quic://dns.example/dns-query":    {"type": "quic", "server": "dns.example"},
		"weird://dns.example/x":           {"type": "https", "server": "dns.example", "path": "/x"},
		"tcp://dns.example:53/ignored":    {"type": "tcp", "server": "dns.example", "server_port": 53},
	}
	for in, want := range cases {
		got := typedDNSServer("remote", in, ProxyTag)
		if got["tag"] != "remote" || got["detour"] != ProxyTag {
			t.Errorf("%s: tag/detour %v", in, got)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %v, want %v", in, k, got[k], v)
			}
		}
		for _, k := range []string{"server_port", "path"} {
			if _, has := got[k]; has && want[k] == nil {
				t.Errorf("%s: unexpected %s = %v", in, k, got[k])
			}
		}
	}
}

func TestLogLevels(t *testing.T) {
	for in, want := range map[string]string{"trace": "debug", "debug": "debug", "info": "info", "warn": "warning", "error": "error", "fatal": "error", "": "warning"} {
		if got := mapLogLevel(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// The support check runs before any builder; these are the defensive branches
// the builders keep for the day something slips past it.
func TestBuilderDefensiveBranches(t *testing.T) {
	b := &builder{opts: Options{Core: domain.CoreXray}}
	bad := &domain.Server{Protocol: "nope", Host: "h", Port: 1}
	if _, err := b.singBoxOutbound(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("sing-box unknown protocol: %v", err)
	}
	if _, err := b.xrayOutbound(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("xray unknown protocol: %v", err)
	}
	if _, err := b.mihomoProxy(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("mihomo unknown protocol: %v", err)
	}
	kcp := &domain.Server{Protocol: domain.VLESS, Host: "h", Port: 1, UUID: "u", Transport: &domain.Transport{Kind: domain.TransportUnsupported, Type: "kcp"}}
	if _, err := b.xray(kcp); !errors.Is(err, ErrUnsupported) {
		t.Errorf("xray kcp: %v", err)
	}
	if _, err := b.mihomo(kcp); !errors.Is(err, ErrUnsupported) {
		t.Errorf("mihomo kcp: %v", err)
	}
	odd := &domain.Server{Protocol: domain.VLESS, Host: "h", Port: 1, UUID: "u", Security: &domain.Security{Kind: domain.SecurityUnsupported, Type: "odd"}}
	if _, err := b.xray(odd); !errors.Is(err, ErrUnsupported) {
		t.Errorf("xray odd security: %v", err)
	}
	if _, err := b.mihomo(odd); !errors.Is(err, ErrUnsupported) {
		t.Errorf("mihomo odd security: %v", err)
	}
	if _, err := b.mihomo(&domain.Server{Protocol: domain.Trojan, Host: "h", Port: 1, Password: "p", Transport: &domain.Transport{Kind: domain.TransportUnsupported, Type: "kcp"}}); !errors.Is(err, ErrUnsupported) {
		t.Error("mihomo trojan kcp accepted")
	}
	if _, err := b.mihomo(&domain.Server{Protocol: domain.VMess, Host: "h", Port: 1, UUID: "u", Transport: &domain.Transport{Kind: domain.TransportUnsupported, Type: "kcp"}}); !errors.Is(err, ErrUnsupported) {
		t.Error("mihomo vmess kcp accepted")
	}
	for _, p := range []domain.Protocol{domain.VMess, domain.Trojan, domain.Hysteria2, domain.Hysteria, domain.TUIC, domain.HTTP, domain.AnyTLS} {
		s := &domain.Server{Protocol: p, Host: "h", Port: 1, UUID: "u", Password: "p", Security: &domain.Security{Kind: domain.SecurityUnsupported, Type: "odd"}}
		if _, err := b.mihomo(s); !errors.Is(err, ErrUnsupported) {
			t.Errorf("mihomo %s odd security accepted", p)
		}
	}
	anyReality := &domain.Server{Protocol: domain.AnyTLS, Host: "h", Port: 1, Password: "p", Security: &domain.Security{Kind: domain.SecurityReality, ServerName: "s", PublicKey: "k"}}
	if _, err := b.mihomo(anyReality); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "REALITY") {
		t.Errorf("mihomo anytls reality: %v", err)
	}
	// sing-box and legacy sing-box propagate the outbound error too.
	sb := &builder{opts: Options{Core: domain.CoreSingBox}}
	if _, err := sb.singBox(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("singBox bad: %v", err)
	}
	if _, err := sb.singBoxLegacy(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("singBoxLegacy bad: %v", err)
	}
	// A transport kind sing-box's renderer does not know yields no block.
	if singBoxTransport(&domain.Transport{Kind: domain.TransportXHTTP}) != nil {
		t.Error("xhttp rendered for sing-box")
	}
}

func TestXrayBindOnPlainOutbounds(t *testing.T) {
	sk := srv(t, fixtures["socks"])
	res, err := Build(sk, Options{Core: domain.CoreXray, Endpoints: socksHTTP(), BindInterface: "en0"})
	if err != nil || !strings.Contains(string(res.Config), `"interface": "en0"`) {
		t.Errorf("socks bind: %v\n%s", err, res.Config)
	}
	wg := srv(t, fixtures["wireguard"])
	res, err = Build(wg, Options{Core: domain.CoreXray, Endpoints: socksHTTP(), BindInterface: "en0"})
	if err != nil || !strings.Contains(string(res.Config), `"interface": "en0"`) {
		t.Errorf("wireguard bind: %v", err)
	}
	// A plain http proxy with TLS carries a stream block.
	h := srv(t, fixtures["http"])
	res, err = Build(h, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if err != nil || !strings.Contains(string(res.Config), `"security": "tls"`) {
		t.Errorf("http tls: %v", err)
	}
	plain := srv(t, "http://u:p@p.example:8080#HTTP")
	res, err = Build(plain, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if err != nil || strings.Contains(string(res.Config), `"streamSettings"`) {
		t.Errorf("plain http: %v\n%s", err, res.Config)
	}
	anon := srv(t, "socks5://1.2.3.4:1080#anon")
	res, err = Build(anon, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if err != nil || strings.Contains(string(res.Config), `"users"`) {
		t.Errorf("anonymous socks: %v", err)
	}
}

// The protocols that are TLS by definition get a TLS block even when the
// document that produced them carried none.
func TestTLSByDefinition(t *testing.T) {
	bare := &domain.Server{Protocol: domain.Hysteria2, Host: "hy.example", Port: 443, Password: "pw"}
	for _, opts := range []Options{
		{CoreVersion: "1.13.0", Endpoints: mixed(1)},
		{Core: domain.CoreMihomo, Endpoints: mixed(1), Mode: domain.RoutingDirect},
	} {
		res, err := Build(bare, opts)
		if err != nil {
			t.Fatal(err)
		}
		cfg := string(res.Config)
		if !strings.Contains(cfg, "hy.example") || !(strings.Contains(cfg, `"enabled": true`) || strings.Contains(cfg, "sni: hy.example")) {
			t.Errorf("%s: no TLS synthesised:\n%s", res.Variant, cfg)
		}
		if res.Variant == VariantMihomo && !strings.Contains(cfg, "MATCH,DIRECT") {
			t.Errorf("mihomo direct mode:\n%s", cfg)
		}
	}
	if isTLSByDefinition(domain.VLESS) || !isTLSByDefinition(domain.TUIC) {
		t.Error("isTLSByDefinition is wrong")
	}
	if orVersion(0) != 3 || orVersion(1) != 1 {
		t.Error("orVersion is wrong")
	}
}

func TestMihomoWireGuardAddresses(t *testing.T) {
	wg := srv(t, "wireguard://PRIV@wg.example:51820?publickey=PEER&address=fd00%3A%3A2%2F128,10.0.0.2%2F32,10.0.0.3%2F32#WG")
	res, err := Build(wg, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(res.Config)
	if !strings.Contains(cfg, "ip: 10.0.0.2") || !strings.Contains(cfg, "ipv6: fd00::2") || strings.Contains(cfg, "10.0.0.3") {
		t.Errorf("addresses:\n%s", cfg)
	}
	if strings.Contains(cfg, "pre-shared-key") || strings.Contains(cfg, "mtu") {
		t.Errorf("absent extras written:\n%s", cfg)
	}
}

func TestSingBoxOptionalFields(t *testing.T) {
	// A trojan with security=none has no tls block; a ws without a host has
	// no headers; shadowtls with no version says 3.
	plain, _ := Build(srv(t, fixtures["trojan-plain"]), Options{CoreVersion: "1.13.0", Endpoints: mixed(1)})
	if strings.Contains(string(plain.Config), `"tls"`) {
		t.Errorf("plain trojan has tls:\n%s", plain.Config)
	}
	ws, _ := Build(srv(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=ws#W"), Options{CoreVersion: "1.13.0", Endpoints: mixed(1)})
	if strings.Contains(string(ws.Config), `"headers"`) {
		t.Errorf("ws without host has headers:\n%s", ws.Config)
	}
	stl, _ := Build(srv(t, "shadowtls://pw@st.example:443#S"), Options{CoreVersion: "1.13.0", Endpoints: mixed(1)})
	if !strings.Contains(string(stl.Config), `"version": 3`) {
		t.Errorf("shadowtls default version:\n%s", stl.Config)
	}
	// The interface binding lands on the outbound and the direct resolver.
	bound, _ := Build(srv(t, fixtures["trojan"]), Options{CoreVersion: "1.13.0", Endpoints: mixed(1), BindInterface: "en0"})
	if strings.Count(string(bound.Config), `"bind_interface": "en0"`) != 2 {
		t.Errorf("bind count:\n%s", bound.Config)
	}
	legacyBound, _ := Build(srv(t, fixtures["trojan"]), Options{CoreVersion: "1.10.0", Endpoints: mixed(1), BindInterface: "en0"})
	if strings.Count(string(legacyBound.Config), `"bind_interface": "en0"`) != 1 {
		t.Errorf("legacy bind count:\n%s", legacyBound.Config)
	}
}

// Snell has no share link: a Clash subscription entry compiles to a mihomo
// proxy the real core accepts, and only mihomo can run it.
func TestMihomoSnell(t *testing.T) {
	p := domain.ParsePayload(`{"proxies":[{"name":"Snell","type":"snell","server":"proxy.example.com","port":443,"psk":"s3cret","version":3,"obfs-opts":{"mode":"http","host":"bing.com"}}]}`)
	if p == nil || len(p.Servers) != 1 || p.Servers[0].Protocol != domain.Snell {
		t.Fatalf("parse: %+v", p)
	}
	s := p.Servers[0]
	if got := domain.SupportedBy(s); len(got) != 1 || got[0] != domain.CoreMihomo {
		t.Fatalf("supported by %v, want [mihomo]", got)
	}
	if _, err := Build(s, Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: mixed(1)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("sing-box snell: %v", err)
	}
	var opts Options
	for _, v := range variants {
		if v.name == "mihomo" {
			opts = v.opts
		}
	}
	res, err := Build(s, opts)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "snell-clash.mihomo.yaml")
	if *update {
		if err := os.WriteFile(path, res.Config, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (run with -update)", path, err)
	}
	if string(want) != string(res.Config) {
		t.Errorf("%s differs from the golden; run with -update and review the diff\n--- got\n%s", path, res.Config)
	}
}

// mihomo rejects `udp: true` on Snell v1 and v2 ("snell version N not support
// UDP"), treats a missing version as v1, and takes the flag on v3 and v4; the
// builder omits the key only where mihomo refuses it.
func TestMihomoSnellVersions(t *testing.T) {
	b := &builder{opts: Options{Core: domain.CoreMihomo}}
	for _, tc := range []struct {
		version int
		wantUDP bool
	}{{0, false}, {1, false}, {2, false}, {3, true}, {4, true}} {
		s := &domain.Server{Protocol: domain.Snell, Host: "proxy.example.com", Port: 443, PSK: "s3cret", Version: tc.version}
		p, err := b.mihomoProxy(s)
		if err != nil {
			t.Fatalf("v%d: %v", tc.version, err)
		}
		_, hasUDP := p["udp"]
		if hasUDP != tc.wantUDP {
			t.Errorf("v%d: udp present = %v, want %v (%v)", tc.version, hasUDP, tc.wantUDP, p)
		}
		if p["psk"] != "s3cret" || (tc.version == 0 && p["version"] != nil) || (tc.version != 0 && p["version"] != tc.version) {
			t.Errorf("v%d: %v", tc.version, p)
		}
	}
}

// Hysteria v1 and SSH arriving in a Clash subscription compile to mihomo
// proxies the real core accepts.
func TestMihomoHysteriaV1SSH(t *testing.T) {
	raw := []byte(`{"proxies":[
		{"name":"HY1","type":"hysteria","server":"h.example.com","port":443,"auth-str":"s3cret","obfs":"xplus","up":"30 Mbps","down":"1 Gbps","sni":"h.example.com"},
		{"name":"SSH","type":"ssh","server":"s.example.com","port":22,"username":"root","password":"pw"}]}`)
	p := domain.ParsePayload(string(raw))
	if p == nil || len(p.Servers) != 2 {
		t.Fatalf("parse: %+v", p)
	}
	var opts Options
	for _, v := range variants {
		if v.name == "mihomo" {
			opts = v.opts
		}
	}
	for _, s := range p.Servers {
		res, err := Build(s, opts)
		if err != nil {
			t.Fatalf("%s: %v", s.Protocol, err)
		}
		path := filepath.Join("testdata", string(s.Protocol)+"-clash.mihomo.yaml")
		if *update {
			if err := os.WriteFile(path, res.Config, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (run with -update)", path, err)
		}
		if string(want) != string(res.Config) {
			t.Errorf("%s differs from the golden; run with -update and review the diff\n--- got\n%s", path, res.Config)
		}
	}
}

// AmneziaWG fields ride under amnezia-wg-option, and plain WireGuard carries
// no option at all — mihomo would take an empty one as plain anyway, but the
// config should say what the server is.
func TestMihomoAmneziaWGOption(t *testing.T) {
	awg := srv(t, fixtures["wireguard-awg"])
	res, err := Build(awg, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(res.Config, &doc); err != nil {
		t.Fatal(err)
	}
	proxy := doc["proxies"].([]any)[0].(map[string]any)
	opts, ok := proxy["amnezia-wg-option"].(map[string]any)
	if !ok {
		t.Fatalf("no amnezia-wg-option:\n%s", res.Config)
	}
	want := map[string]any{
		"jc": 4, "jmin": 40, "jmax": 70, "s1": 0,
		"h1": "1", "h2": "100-200", "i1": "<b 0xdeadbeef>", "itime": 30,
	}
	if len(opts) != len(want) {
		t.Errorf("options = %v, want %v", opts, want)
	}
	for k, v := range want {
		if opts[k] != v {
			t.Errorf("%s = %#v, want %#v", k, opts[k], v)
		}
	}
	// Unsupported cores refuse an AmneziaWG server.
	for _, core := range []domain.Core{domain.CoreSingBox, domain.CoreXray} {
		if _, err := Build(awg, Options{Core: core, CoreVersion: "1.13.21", Endpoints: socksHTTP()}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", core, err)
		} else if !strings.Contains(err.Error(), "AmneziaWG obfuscation needs mihomo") {
			t.Errorf("%s: err = %v, want the AmneziaWG reason", core, err)
		}
	}
	// A plain WireGuard link compiles with no option key.
	plain := srv(t, fixtures["wireguard"])
	res, err = Build(plain, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Config), "amnezia-wg-option") {
		t.Errorf("plain wireguard got an option:\n%s", res.Config)
	}
}

func TestMihomoSSHKey(t *testing.T) {
	ssh := srv(t, "ssh://root@s.example:22?privateKey=KEYDATA#SSHKEY")
	res, err := Build(ssh, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	// One `udp: true` — the listener's; ssh carries none.
	if err != nil || !strings.Contains(string(res.Config), "private-key: KEYDATA") || strings.Count(string(res.Config), "udp: true") != 1 {
		t.Errorf("ssh key: %v\n%s", err, res.Config)
	}
}

func TestSingBoxTUNInboundIsTheModernShape(t *testing.T) {
	e := Endpoint{Tag: "t", Kind: EndpointTUN, Inet4Address: "172.19.0.1/30", Inet6Address: "fdfe:dcba:9876::1/126", MTU: 9000}
	if got := SingBoxTUNInbound(e, "proxy")["address"].([]string); len(got) != 2 {
		t.Fatalf("addresses %v", got)
	}
	if got := SingBoxTUNInbound(e, "block")["address"].([]string); len(got) != 1 {
		t.Fatalf("addresses %v", got)
	}
}

// A server no core can run gets the any-core reason, not "sing-box does not
// implement what this server needs;  can run it" with nobody named.
func TestUnsupportedErrorWhenNoCoreCan(t *testing.T) {
	s := &domain.Server{Protocol: domain.Hysteria2, Host: "h", Port: 1, Password: "p", Transport: &domain.Transport{Kind: domain.TransportXHTTP}}
	if len(domain.SupportedBy(s)) != 0 {
		t.Fatalf("fixture must be unsupported by every core: %v", domain.SupportedBy(s))
	}
	err := unsupportedError(domain.CoreSingBox, s)
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "no available core supports this server") || strings.Contains(err.Error(), "can run it") {
		t.Errorf("got %v", err)
	}
}

// mKCP is xray's alone: sing-box has no such transport and mihomo accepts any
// `network` without dialling it, so asking either is refused before a builder
// runs and the error names the core that can.
func TestKCPIsXrayOnly(t *testing.T) {
	s := srv(t, fixtures["vless-kcp"])
	for _, core := range []domain.Core{domain.CoreSingBox, domain.CoreMihomo} {
		_, err := Build(s, Options{Core: core, CoreVersion: "1.13.21", Endpoints: mixed(1)})
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "xray can run it") {
			t.Errorf("%s: %v", core, err)
		}
	}
	// Past the support check, the builders that have no such transport still
	// fail rather than emit a server without it.
	b := &builder{opts: Options{Core: domain.CoreMihomo}}
	if _, err := b.mihomo(s); !errors.Is(err, ErrUnsupported) {
		t.Errorf("mihomo builder: %v", err)
	}
	if _, err := Build(s, Options{Core: domain.CoreXray, Endpoints: socksHTTP()}); err != nil {
		t.Errorf("xray: %v", err)
	}
}

// xray 26.3 takes mKCP's seed and header only as finalmask.udp: [header mask?,
// mkcp mask], measured against a v26.1.23 server (task C2x). The list order and
// the mandatory last mask are what make the tunnel connect, so they are pinned
// here, and kcpSettings.seed/header, which 26.3 rejects, are never written.
func TestXrayKCPMasks(t *testing.T) {
	mask := func(typ string, settings map[string]any) map[string]any {
		m := map[string]any{"type": typ}
		if settings != nil {
			m["settings"] = settings
		}
		return m
	}
	aes := mask("mkcp-aes128gcm", map[string]any{"password": "s1"})
	orig := mask("mkcp-original", nil)
	cases := []struct {
		name string
		t    domain.Transport
		want []any
	}{
		{"nothing set still sends the original mask", domain.Transport{Kind: domain.TransportKCP}, []any{orig}},
		{"seed alone", domain.Transport{Kind: domain.TransportKCP, Seed: "s1"}, []any{aes}},
		{"wechat header before the seed mask", domain.Transport{Kind: domain.TransportKCP, Seed: "s1", HeaderType: "wechat-video"}, []any{mask("header-wechat", nil), aes}},
		{"srtp", domain.Transport{Kind: domain.TransportKCP, HeaderType: "srtp"}, []any{mask("header-srtp", nil), orig}},
		{"utp", domain.Transport{Kind: domain.TransportKCP, HeaderType: "utp"}, []any{mask("header-utp", nil), orig}},
		{"dtls", domain.Transport{Kind: domain.TransportKCP, HeaderType: "dtls"}, []any{mask("header-dtls", nil), orig}},
		{"wireguard", domain.Transport{Kind: domain.TransportKCP, HeaderType: "wireguard"}, []any{mask("header-wireguard", nil), orig}},
		{"dns with its domain", domain.Transport{Kind: domain.TransportKCP, HeaderType: "dns", Domain: "d.example.com"},
			[]any{mask("header-dns", map[string]any{"domain": "d.example.com"}), orig}},
		{"dns without a domain", domain.Transport{Kind: domain.TransportKCP, HeaderType: "dns"}, []any{mask("header-dns", nil), orig}},
		{"header none is no header mask", domain.Transport{Kind: domain.TransportKCP, HeaderType: "none", Seed: "s1"}, []any{aes}},
	}
	for _, tc := range cases {
		tr := tc.t
		b := &builder{opts: Options{Core: domain.CoreXray}}
		ss, err := b.xrayStream(&domain.Server{Protocol: domain.VLESS, Host: "h", Port: 1, UUID: "u", Transport: &tr})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if ss["network"] != "kcp" {
			t.Errorf("%s: network = %v", tc.name, ss["network"])
		}
		if _, has := ss["kcpSettings"]; has {
			t.Errorf("%s: wrote kcpSettings", tc.name)
		}
		raw, err := json.Marshal(ss["finalmask"])
		if err != nil {
			t.Fatal(err)
		}
		wantRaw, _ := json.Marshal(map[string]any{"udp": tc.want})
		if string(raw) != string(wantRaw) {
			t.Errorf("%s: finalmask = %s, want %s", tc.name, raw, wantRaw)
		}
	}
	// Trojan carries it the same way, next to its security block.
	b := &builder{opts: Options{Core: domain.CoreXray}}
	ss, err := b.xrayStream(&domain.Server{Protocol: domain.Trojan, Host: "h", Port: 1, Password: "p",
		Security: &domain.Security{Kind: domain.SecurityTLS, ServerName: "k.example"}, Transport: &domain.Transport{Kind: domain.TransportKCP, Seed: "s1"}})
	if err != nil || ss["network"] != "kcp" || ss["security"] != "tls" || ss["finalmask"] == nil {
		t.Errorf("trojan: %v %v", ss, err)
	}
}

// Dummy PEMs mihomo can decode: the bodies are valid base64, and the tls-crypt
// key is the 16 lines of 32 hex digits (256 bytes) of an OpenVPN static key.
const (
	ovpnTestCA   = "-----BEGIN CERTIFICATE-----\nZHVtbXktY2E=\n-----END CERTIFICATE-----"
	ovpnTestCert = "-----BEGIN CERTIFICATE-----\nZHVtbXktY2VydA==\n-----END CERTIFICATE-----"
	ovpnTestKey  = "-----BEGIN PRIVATE KEY-----\nZHVtbXkta2V5\n-----END PRIVATE KEY-----"
)

func ovpnTestTLSCrypt() string {
	lines := make([]string, 16)
	for i := range lines {
		lines[i] = strings.Repeat(string("0123456789abcdef"[i]), 32)
	}
	return "#\n# 2048 bit OpenVPN static key\n#\n-----BEGIN OpenVPN Static key V1-----\n" + strings.Join(lines, "\n") + "\n-----END OpenVPN Static key V1-----"
}

// ovpnFile reads a .ovpn the way `noctis add -` does.
func ovpnFile(t *testing.T, text string) *domain.Server {
	t.Helper()
	p := domain.ParsePayload(text)
	if p.Format != "openvpn-conf" || len(p.Servers) != 1 {
		t.Fatalf("payload = %+v", p)
	}
	return p.Servers[0]
}

func mihomoOpts() Options {
	for _, v := range variants {
		if v.name == "mihomo" {
			return v.opts
		}
	}
	panic("no mihomo variant")
}

// The two shapes D1x ran against a live OpenVPN server: a login with tls-crypt,
// and a client certificate over TCP with a CBC cipher and no `auth` line. Both
// pass `mihomo -t`.
func TestMihomoOpenVPNGolden(t *testing.T) {
	files := map[string]string{
		"openvpn-login": "# Name = Office\nclient\nremote vpn.example.com 1194 udp\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n<ca>\n" +
			ovpnTestCA + "\n</ca>\n<tls-crypt>\n" + ovpnTestTLSCrypt() + "\n</tls-crypt>\n",
		"openvpn-cbc": "client\nremote vpn.example.com 443 tcp\ncipher AES-128-CBC\n<ca>\n" + ovpnTestCA + "\n</ca>\n<cert>\n" + ovpnTestCert +
			"\n</cert>\n<key>\n" + ovpnTestKey + "\n</key>\n",
	}
	for name, text := range files {
		res, err := Build(ovpnFile(t, text), mihomoOpts())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		path := filepath.Join("testdata", name+".mihomo.yaml")
		if *update {
			if err := os.WriteFile(path, res.Config, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (run with -update)", path, err)
		}
		if string(want) != string(res.Config) {
			t.Errorf("%s differs from the golden; run with -update and review the diff\n--- got\n%s", path, res.Config)
		}
	}
}

func TestMihomoOpenVPNOptions(t *testing.T) {
	b := &builder{opts: Options{Core: domain.CoreMihomo}}
	proxy := func(mutate func(*domain.Server)) map[string]any {
		t.Helper()
		s := &domain.Server{Protocol: domain.OpenVPN, Host: "vpn.example.com", Port: 1194, Proto: "udp", CA: ovpnTestCA}
		mutate(s)
		p, err := b.mihomoProxy(s)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The proxy always says udp and proto, and only the options that are set.
	p := proxy(func(*domain.Server) {})
	want := map[string]any{"name": ProxyTag, "type": "openvpn", "server": "vpn.example.com", "port": 1194, "udp": true, "proto": "udp", "ca": ovpnTestCA}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("minimal = %v", p)
	}
	// The cert goes only together with its key, the login only when there is one.
	p = proxy(func(s *domain.Server) { s.Cert = "CERT" })
	for _, k := range []string{"cert", "key", "username", "password", "tls-crypt"} {
		if _, has := p[k]; has {
			t.Errorf("%s written: %v", k, p)
		}
	}
	if _, has := proxy(func(s *domain.Server) { s.Key = "KEY" })["key"]; has {
		t.Error("a key without its cert is written")
	}
	if got := proxy(func(s *domain.Server) { s.Username = "user" })["password"]; got != "" {
		t.Errorf("password = %#v, want the empty string", got)
	}
	p = proxy(func(s *domain.Server) {
		s.Cipher, s.Auth, s.CompLZO, s.Ping, s.PingRestart, s.MTU, s.TLSCrypt = "AES-256-GCM", "SHA512", "adaptive", 10, 60, 1400, "CRYPT"
	})
	for k, v := range map[string]any{"cipher": "AES-256-GCM", "auth": "SHA512", "comp-lzo": "adaptive", "ping": 10, "ping-restart": 60, "mtu": 1400, "tls-crypt": "CRYPT"} {
		if p[k] != v {
			t.Errorf("%s = %#v, want %#v", k, p[k], v)
		}
	}
	// OpenVPN's own default HMAC is SHA1, mihomo's SHA256: a CBC cipher with no
	// `auth` line must say SHA1, and an AEAD cipher says nothing.
	for _, tc := range []struct{ cipher, auth, want string }{
		{"AES-128-CBC", "", "SHA1"}, {"AES-256-CBC", "SHA256", "SHA256"}, {"AES-128-GCM", "", ""}, {"CHACHA20-POLY1305", "", ""}, {"", "", ""},
	} {
		got, _ := proxy(func(s *domain.Server) { s.Cipher, s.Auth = tc.cipher, tc.auth })["auth"].(string)
		if got != tc.want {
			t.Errorf("cipher %q auth %q -> %q, want %q", tc.cipher, tc.auth, got, tc.want)
		}
	}
}

// mihomo v1.19.27 finishes the OpenVPN handshake and then never forwards a
// packet; v1.19.28 fixed it. A version that is not known does not block.
func TestOpenVPNNeedsMihomo11928(t *testing.T) {
	s := ovpnFile(t, "client\nremote vpn.example.com 1194\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n<ca>\n"+ovpnTestCA+"\n</ca>\n")
	for _, v := range []string{"1.19.27", "v1.19.27", "Mihomo Meta v1.19.27 linux amd64", "1.18.10", "0.9.99"} {
		_, err := Build(s, Options{Core: domain.CoreMihomo, CoreVersion: v, Endpoints: mixed(1)})
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "OpenVPN needs mihomo 1.19.28 or newer, this is "+v) {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{"1.19.28", "v1.19.28", "1.19.29", "1.20.0", "2.0.0", "", "dev"} {
		if _, err := Build(s, Options{Core: domain.CoreMihomo, CoreVersion: v, Endpoints: mixed(1)}); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	// Another protocol on the same old core is untouched.
	if _, err := Build(srv(t, fixtures["trojan"]), Options{Core: domain.CoreMihomo, CoreVersion: "1.19.27", Endpoints: mixed(1)}); err != nil {
		t.Errorf("trojan on 1.19.27: %v", err)
	}
	// No other core runs it, and the error says what the file needs.
	_, err := Build(s, Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: mixed(1)})
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "mihomo can run it") {
		t.Errorf("sing-box: %v", err)
	}
	// A profile mihomo cannot read says why.
	bad := ovpnFile(t, "client\nremote vpn.example.com 1194\ntls-auth ta.key 1\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n<ca>\n"+ovpnTestCA+"\n</ca>\n")
	_, err = Build(bad, Options{Core: domain.CoreMihomo, Endpoints: mixed(1)})
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "tls-auth is not supported") {
		t.Errorf("tls-auth: %v", err)
	}
}

// cronet takes its TLS settings from the system: the outbound carries the
// server name and nothing else, and the optional fields stay out when unset.
func TestSingBoxNaiveOutbound(t *testing.T) {
	b := &builder{opts: Options{Core: domain.CoreSingBox}}
	out := b.mustOutbound(t, srv(t, fixtures["naive-quic"]))
	want := map[string]any{
		"type": "naive", "tag": ProxyTag, "server": "proxy.example.com", "server_port": 8443,
		"username": "user", "password": "pass", "quic": true,
		"extra_headers": map[string]string{"X-Custom": "one"},
		"tls":           map[string]any{"enabled": true, "server_name": "front.example.com"},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("naive+quic outbound = %#v", out)
	}
	// No sni: the host is the name. No login, no headers, no quic: none written.
	bare := b.mustOutbound(t, srv(t, "naive+https://proxy.example.com:443"))
	wantBare := map[string]any{
		"type": "naive", "tag": ProxyTag, "server": "proxy.example.com", "server_port": 443,
		"tls": map[string]any{"enabled": true, "server_name": "proxy.example.com"},
	}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Errorf("bare outbound = %#v", bare)
	}
	// A user without a password is a login with an empty password.
	if got := b.mustOutbound(t, srv(t, "naive+https://user@proxy.example.com:443")); got["username"] != "user" || got["password"] != nil {
		t.Errorf("user only = %#v", got)
	}
}

// naive arrived in sing-box 1.13, and the pre-1.12 schema has no outbound for
// it. 1.12 reads the modern schema but has no naive either.
func TestNaiveNeedsSingBox113(t *testing.T) {
	s := srv(t, fixtures["naive-https"])
	for _, v := range []string{"1.10.7", "1.11.9", "1.12.0", "1.12.9"} {
		_, err := Build(s, Options{Core: domain.CoreSingBox, CoreVersion: v, Endpoints: mixed(1)})
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "NaïveProxy needs sing-box 1.13 or newer") {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{"1.13.0", "1.13.13", "1.14.2", "2.0.0"} {
		if _, err := Build(s, Options{Core: domain.CoreSingBox, CoreVersion: v, Endpoints: mixed(1)}); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	// Another protocol on 1.12 is untouched.
	if _, err := Build(srv(t, fixtures["trojan"]), Options{Core: domain.CoreSingBox, CoreVersion: "1.12.0", Endpoints: mixed(1)}); err != nil {
		t.Errorf("trojan on 1.12: %v", err)
	}
	// Neither xray nor mihomo has a naive outbound.
	for _, core := range []domain.Core{domain.CoreXray, domain.CoreMihomo} {
		_, err := Build(s, Options{Core: core, Endpoints: mixed(1)})
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "sing-box can run it") {
			t.Errorf("%s: %v", core, err)
		}
	}
	// A link that skips the certificate check has no core, and says why.
	insecure := srv(t, "naive+https://proxy.example.com:443?insecure=1")
	_, err := Build(insecure, Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: mixed(1)})
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "NaïveProxy cannot skip certificate checks") {
		t.Errorf("insecure: %v", err)
	}
}
