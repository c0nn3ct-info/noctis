package compile

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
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
	"vmess":             "vmess://d342d11e-d424-4583-b36e-524ab1f0afa4@vm.example:443?type=ws&path=%2Fv&security=tls&scy=aes-128-gcm&aid=4#VM",
	"trojan":            "trojan://hunter2@de.example:443?sni=de.example#Frankfurt",
	"trojan-plain":      "trojan://hunter2@de.example:443?security=none#Plain",
	"shadowsocks":       "ss://aes-256-gcm:pw@1.2.3.4:8388?plugin=obfs-local%3Bobfs%3Dhttp#NYC",
	"hysteria2":         "hysteria2://pw@hy.example:443?obfs=salamander&obfs-password=ob&sni=hy.example&insecure=1&upmbps=100&downmbps=200#HY2",
	"hysteria":          "hysteria://h1.example:443?auth=secret&obfsParam=xplus&upmbps=50&downmbps=150&peer=h1.example#HY1",
	"tuic":              "tuic://d342d11e-d424-4583-b36e-524ab1f0afa4:pw@t.example:443?congestion_control=bbr&udp_relay_mode=native&sni=t.example#TUIC",
	"wireguard":         "wireguard://PRIV@wg.example:51820?publickey=PEER&presharedkey=PSK&address=10.0.0.2%2F32,fd00%3A%3A2%2F128&mtu=1420&reserved=1,2,3#WG",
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

func TestSupportAndVersionGate(t *testing.T) {
	hy := srv(t, fixtures["hysteria2"])
	_, err := Build(hy, Options{Core: domain.CoreXray, Endpoints: socksHTTP()})
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "sing-box, mihomo can run it") {
		t.Errorf("xray/hysteria2: %v", err)
	}
	kcp := srv(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=kcp#K")
	if _, err := Build(kcp, Options{Endpoints: mixed(1)}); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), `transport "kcp"`) {
		t.Errorf("kcp: %v", err)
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
