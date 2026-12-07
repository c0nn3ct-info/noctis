package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"noctis/internal/compile"
)

var updateGolden = flag.Bool("update", false, "rewrite the gateway goldens")

// testGW is a gateway the broker could have handed out: credentials inside
// its 16-64 alphanumeric rule.
var testGW = compile.Gateway{Port: 41000, User: "gwuserAAAAAAAAAAAAAAAAAAAAAAAAAA", Pass: "gwpassBBBBBBBBBBBBBBBBBBBBBBBBBB"}

// goldenCompare checks out against testdata/<name>, or rewrites it under
// -update.
func goldenCompare(t *testing.T, name string, out []byte) {
	t.Helper()
	// The injectors' JSON ends without a newline; a golden file ends with one.
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if !bytes.Equal(out, want) {
		t.Errorf("%s differs from the golden:\n%s", name, out)
	}
}

// A sing-box config the way the extension builds one, with the parts a
// gateway has to reach: a proxy, a chained proxy, a direct outbound rules
// name, a WireGuard endpoint, resolvers that dial for themselves and one
// that does not dial at all, and the route-level interface settings. Valid
// for sing-box 1.13 as it stands, so the golden can be checked by the real
// core.
const singBoxGatewayInput = `{
  "inbounds": [{"type": "socks", "tag": "socks-in", "listen": "127.0.0.1", "listen_port": 1080}],
  "outbounds": [
    {"type": "vless", "tag": "proxy-out", "server": "de.example", "server_port": 443,
     "uuid": "bd9f1e3a-1c8e-4d5e-9f00-000000000001", "bind_interface": "en0"},
    {"type": "trojan", "tag": "chained", "server": "fr.example", "server_port": 443, "password": "hunter2", "detour": "proxy-out"},
    {"type": "direct", "tag": "direct"},
    {"type": "selector", "tag": "pick", "outbounds": ["proxy-out", "direct"]},
    {"type": "socks", "tag": "gateway", "server": "10.0.0.1", "server_port": 1}
  ],
  "endpoints": [{"type": "wireguard", "tag": "wg", "address": ["10.8.0.2/32"],
    "private_key": "YNXtAzepDqRv9H52osJVDQnznT5AM11eCK3ESpwSt04=",
    "peers": [{"address": "nl.example", "port": 51820, "public_key": "Z1XXLsKYkYxuiYjJIkRvtIKFepCYHTgON+GwPq7SOV4=", "allowed_ips": ["0.0.0.0/0"]}]}],
  "dns": {
    "servers": [
      {"tag": "remote", "type": "https", "server": "1.1.1.1", "detour": "proxy-out"},
      {"tag": "dns-direct", "type": "udp", "server": "1.1.1.1", "bind_interface": "en0"},
      {"tag": "fake", "type": "fakeip", "inet4_range": "198.18.0.0/15"}
    ],
    "final": "remote"
  },
  "route": {
    "auto_detect_interface": true,
    "default_interface": "en0",
    "default_domain_resolver": {"server": "dns-direct", "strategy": "prefer_ipv4"},
    "rules": [{"domain_suffix": ["lan"], "outbound": "direct"}],
    "final": "direct"
  }
}`

func TestInjectGatewayDetourSingBox(t *testing.T) {
	out, err := singBoxCore{}.InjectGatewayDetour([]byte(singBoxGatewayInput), testGW)
	if err != nil {
		t.Fatal(err)
	}
	goldenCompare(t, "gateway.singbox.json", out)

	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "bind_interface") || strings.Contains(string(out), "auto_detect_interface") {
		t.Error("an interface binding survived the gateway")
	}
	byTag := map[string]map[string]any{}
	gateways := 0
	for _, ob := range doc["outbounds"].([]any) {
		m := ob.(map[string]any)
		byTag[m["tag"].(string)] = m
		if m["tag"] == compile.GatewayTag {
			gateways++
		}
	}
	if gateways != 1 || byTag["gateway"]["server"] != "127.0.0.1" || byTag["gateway"]["server_port"] != float64(testGW.Port) {
		t.Errorf("the gateway outbound is not the broker's: %v (%d)", byTag["gateway"], gateways)
	}
	if byTag["proxy-out"]["detour"] != "gateway" || byTag["chained"]["detour"] != "proxy-out" {
		t.Errorf("detours: proxy-out %v, chained %v", byTag["proxy-out"]["detour"], byTag["chained"]["detour"])
	}
	if d := byTag["direct"]; d["type"] != "socks" || d["username"] != testGW.User || d["server_port"] != float64(testGW.Port) {
		t.Errorf("direct still dials for itself: %v", d)
	}
	if _, ok := byTag["pick"]["detour"]; ok {
		t.Error("a selector got a detour")
	}
	wg := doc["endpoints"].([]any)[0].(map[string]any)
	if wg["detour"] != "gateway" {
		t.Errorf("wireguard endpoint: %v", wg)
	}
	servers := doc["dns"].(map[string]any)["servers"].([]any)
	want := []any{"proxy-out", "gateway", nil}
	for i, s := range servers {
		if got := s.(map[string]any)["detour"]; got != want[i] {
			t.Errorf("dns server %d detour = %v, want %v", i, got, want[i])
		}
	}
}

// An xray config the way the extension builds one: the proxy, freedom as
// direct, blackhole as block; plus a proxy already chained through another
// and one that names its own interface. Valid for the current xray, so the
// golden can be checked by the real core.
const xrayGatewayInput = `{
  "inbounds": [{"tag": "socks-in", "listen": "127.0.0.1", "port": 1080, "protocol": "socks"}],
  "outbounds": [
    {"tag": "proxy-out", "protocol": "vless",
     "settings": {"vnext": [{"address": "de.example", "port": 443, "users": [{"id": "bd9f1e3a-1c8e-4d5e-9f00-000000000001", "encryption": "none"}]}]},
     "streamSettings": {"network": "tcp", "security": "tls", "sockopt": {"interface": "en0"}}},
    {"tag": "chained", "protocol": "trojan",
     "settings": {"servers": [{"address": "fr.example", "port": 443, "password": "hunter2"}]},
     "streamSettings": {"sockopt": {"dialerProxy": "proxy-out"}}},
    {"tag": "plain", "protocol": "shadowsocks",
     "settings": {"servers": [{"address": "nl.example", "port": 8388, "method": "aes-128-gcm", "password": "hunter2"}]}},
    {"tag": "direct", "protocol": "freedom", "settings": {"domainStrategy": "UseIP"}},
    {"tag": "block", "protocol": "blackhole"},
    {"tag": "gateway", "protocol": "socks", "settings": {"servers": [{"address": "10.0.0.1", "port": 1}]}}
  ],
  "routing": {"domainStrategy": "IPIfNonMatch", "rules": [{"type": "field", "network": "tcp,udp", "outboundTag": "direct"}]}
}`

func TestInjectGatewayDetourXray(t *testing.T) {
	out, err := xrayCore{}.InjectGatewayDetour([]byte(xrayGatewayInput), testGW)
	if err != nil {
		t.Fatal(err)
	}
	goldenCompare(t, "gateway.xray.json", out)

	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	byTag := map[string]map[string]any{}
	for _, ob := range doc["outbounds"].([]any) {
		m := ob.(map[string]any)
		byTag[m["tag"].(string)] = m
	}
	dialer := func(tag string) any {
		ss, _ := byTag[tag]["streamSettings"].(map[string]any)
		sock, _ := ss["sockopt"].(map[string]any)
		return sock["dialerProxy"]
	}
	if dialer("proxy-out") != "gateway" || dialer("plain") != "gateway" || dialer("chained") != "proxy-out" {
		t.Errorf("dialerProxy: proxy-out %v, plain %v, chained %v", dialer("proxy-out"), dialer("plain"), dialer("chained"))
	}
	if strings.Contains(string(out), `"interface"`) {
		t.Error("an interface binding survived the gateway")
	}
	for _, tag := range []string{"direct", "gateway"} {
		m := byTag[tag]
		server := m["settings"].(map[string]any)["servers"].([]any)[0].(map[string]any)
		user := server["users"].([]any)[0].(map[string]any)
		if m["protocol"] != "socks" || server["port"] != float64(testGW.Port) || user["user"] != testGW.User || user["pass"] != testGW.Pass {
			t.Errorf("%s is not the broker's gateway: %v", tag, m)
		}
	}
	if byTag["block"]["protocol"] != "blackhole" {
		t.Error("blackhole was touched")
	}
}

// A mihomo config the way the extension builds one, plus the parts a user's
// own could carry: a proxy group naming DIRECT, a logic rule, a no-resolve
// rule, and a DNS section whose resolvers dial for themselves.
const mihomoGatewayInput = `mode: rule
interface-name: en0
listeners:
  - name: mixed-in
    type: mixed
    listen: 127.0.0.1
    port: 1080
proxies:
  - name: proxy-out
    type: trojan
    server: de.example
    port: 443
    password: hunter2
    interface-name: en0
  - name: chained
    type: ss
    server: fr.example
    port: 8388
    cipher: aes-128-gcm
    password: hunter2
    dialer-proxy: proxy-out
  - name: direct-dialled
    type: ss
    server: nl.example
    port: 8388
    cipher: aes-128-gcm
    password: hunter2
    dialer-proxy: DIRECT
  - name: gateway
    type: socks5
    server: 10.0.0.1
    port: 1
proxy-providers:
  sub:
    type: inline
    payload:
      - {name: from-sub, type: ss, server: se.example, port: 8388, cipher: aes-128-gcm, password: hunter2}
  sub-direct:
    type: inline
    proxy: DIRECT
    override: {dialer-proxy: DIRECT, interface-name: en0, udp: true}
    payload:
      - {name: from-sub-direct, type: ss, server: fi.example, port: 8388, cipher: aes-128-gcm, password: hunter2}
proxy-groups:
  - name: pick
    type: select
    proxies: [proxy-out, DIRECT]
    use: [sub, sub-direct]
rules:
  - DOMAIN-SUFFIX,lan,DIRECT
  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve
  - AND,((DOMAIN,a.example),(NETWORK,UDP)),DIRECT
  - DOMAIN-SUFFIX,blocked.example,REJECT
  - MATCH,DIRECT
dns:
  enable: true
  default-nameserver: [1.1.1.1]
  nameserver: [https://1.1.1.1/dns-query, 'https://9.9.9.9/dns-query#proxy-out', 'tls://8.8.8.8#ecs=1.1.1.1/24', 'udp://1.0.0.1#DIRECT']
  proxy-server-nameserver: [1.1.1.1]
  nameserver-policy:
    '+.lan': 192.168.1.1
    '+.corp': [10.0.0.53, 10.0.0.54]
`

func TestInjectGatewayDetourMihomo(t *testing.T) {
	out, err := mihomoCore{}.InjectGatewayDetour([]byte(mihomoGatewayInput), testGW)
	if err != nil {
		t.Fatal(err)
	}
	goldenCompare(t, "gateway.mihomo.yaml", out)

	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "interface-name") {
		t.Error("an interface binding survived the gateway")
	}
	if strings.Contains(string(out), "DIRECT") {
		t.Errorf("something still goes DIRECT:\n%s", out)
	}
	byName := map[string]map[string]any{}
	gateways := 0
	for _, p := range doc["proxies"].([]any) {
		m := p.(map[string]any)
		byName[m["name"].(string)] = m
		if m["name"] == compile.GatewayTag {
			gateways++
		}
	}
	gw := byName["gateway"]
	if gateways != 1 || gw["type"] != "socks5" || gw["server"] != "127.0.0.1" || gw["port"] != testGW.Port ||
		gw["username"] != testGW.User || gw["password"] != testGW.Pass {
		t.Errorf("the gateway proxy is not the broker's: %v (%d)", gw, gateways)
	}
	if _, ok := gw["dialer-proxy"]; ok {
		t.Error("the gateway dials through itself")
	}
	if byName["proxy-out"]["dialer-proxy"] != "gateway" || byName["chained"]["dialer-proxy"] != "proxy-out" ||
		byName["direct-dialled"]["dialer-proxy"] != "gateway" {
		t.Errorf("dialer-proxy: proxy-out %v, chained %v, direct-dialled %v", byName["proxy-out"]["dialer-proxy"],
			byName["chained"]["dialer-proxy"], byName["direct-dialled"]["dialer-proxy"])
	}
	providers := doc["proxy-providers"].(map[string]any)
	for _, n := range []string{"sub", "sub-direct"} {
		pv := providers[n].(map[string]any)
		override := pv["override"].(map[string]any)
		if override["dialer-proxy"] != "gateway" || pv["proxy"] != "gateway" {
			t.Errorf("provider %s: %v", n, pv)
		}
	}
	if providers["sub-direct"].(map[string]any)["override"].(map[string]any)["udp"] != true {
		t.Error("a provider's own override was lost")
	}
	rules := doc["rules"].([]any)
	if rules[1] != "IP-CIDR,10.0.0.0/8,gateway,no-resolve" || rules[2] != "AND,((DOMAIN,a.example),(NETWORK,UDP)),gateway" ||
		rules[3] != "DOMAIN-SUFFIX,blocked.example,REJECT" || rules[4] != "MATCH,gateway" {
		t.Errorf("rules = %v", rules)
	}
	dns := doc["dns"].(map[string]any)
	ns := dns["nameserver"].([]any)
	if ns[0] != "https://1.1.1.1/dns-query#gateway" || ns[1] != "https://9.9.9.9/dns-query#proxy-out" ||
		ns[2] != "tls://8.8.8.8#gateway&ecs=1.1.1.1/24" || ns[3] != "udp://1.0.0.1#gateway" {
		t.Errorf("nameserver = %v", ns)
	}
	policy := dns["nameserver-policy"].(map[string]any)
	if policy["+.lan"] != "192.168.1.1#gateway" || policy["+.corp"].([]any)[1] != "10.0.0.54#gateway" {
		t.Errorf("nameserver-policy = %v", policy)
	}
}

// Every core refuses a gateway it could not dial and a config it cannot read,
// rather than hand back one that would leave by itself.
func TestInjectGatewayDetourRefusals(t *testing.T) {
	bad := []compile.Gateway{
		{Port: 0, User: testGW.User, Pass: testGW.Pass},
		{Port: 41000, User: "short", Pass: testGW.Pass},
		{Port: 41000, User: testGW.User, Pass: "has spaces in it, sixteen+"},
	}
	for _, c := range []Core{singBoxCore{}, xrayCore{}, mihomoCore{}} {
		for _, gw := range bad {
			if _, err := c.InjectGatewayDetour([]byte(`{}`), gw); err == nil {
				t.Errorf("%s took gateway %+v", c.ID(), gw)
			}
		}
		if _, err := c.InjectGatewayDetour([]byte("{nope"), testGW); err == nil {
			t.Errorf("%s took a config it cannot read", c.ID())
		}
	}
}

// A config that carries none of the parts still gets a gateway, and the odd
// shapes a hand-edited config can hold are passed over, not tripped on.
func TestInjectGatewayDetourSparseConfigs(t *testing.T) {
	out, err := singBoxCore{}.InjectGatewayDetour([]byte(`{"outbounds":[5],"endpoints":[5],"dns":{"servers":[5]},"route":"x"}`), testGW)
	if err != nil || !strings.Contains(string(out), `"gateway"`) {
		t.Errorf("sing-box sparse: %s %v", out, err)
	}
	out, err = singBoxCore{}.InjectGatewayDetour([]byte(`{"dns":{}}`), testGW)
	if err != nil || !strings.Contains(string(out), `"gateway"`) {
		t.Errorf("sing-box bare: %s %v", out, err)
	}
	// A legacy resolver has no dial fields to write into.
	out, err = singBoxCore{}.InjectGatewayDetour([]byte(`{"dns":{"servers":[{"tag":"old","address":"8.8.8.8"}]}}`), testGW)
	if err != nil || strings.Contains(string(out), `"detour"`) {
		t.Errorf("sing-box legacy resolver: %s %v", out, err)
	}
	out, err = xrayCore{}.InjectGatewayDetour([]byte(`{"outbounds":[5, {"tag":"p","protocol":"vmess","streamSettings":"x"}]}`), testGW)
	if err != nil || !strings.Contains(string(out), `"dialerProxy": "gateway"`) {
		t.Errorf("xray sparse: %s %v", out, err)
	}
	// An older xray chained through proxySettings; that hop carries the
	// gateway, and a dialerProxy beside it would be a second route out.
	out, err = xrayCore{}.InjectGatewayDetour([]byte(`{"outbounds":[{"tag":"c","protocol":"trojan","proxySettings":{"tag":"p"}}]}`), testGW)
	if err != nil || strings.Contains(string(out), "dialerProxy") {
		t.Errorf("xray proxySettings chain: %s %v", out, err)
	}
	out, err = xrayCore{}.InjectGatewayDetour([]byte(`{}`), testGW)
	if err != nil || !strings.Contains(string(out), `"gateway"`) {
		t.Errorf("xray bare: %s %v", out, err)
	}
	out, err = mihomoCore{}.InjectGatewayDetour([]byte("proxies: [5]\nproxy-providers: {a: 5}\nproxy-groups: [5, {proxies: [5]}]\nrules: [5]\ndns: {nameserver: [5], nameserver-policy: {a: 5}}\n"), testGW)
	if err != nil || !strings.Contains(string(out), "name: gateway") {
		t.Errorf("mihomo sparse: %s %v", out, err)
	}
	out, err = mihomoCore{}.InjectGatewayDetour([]byte("dns: 5\n"), testGW)
	if err != nil || !strings.Contains(string(out), "name: gateway") {
		t.Errorf("mihomo bare: %s %v", out, err)
	}
}
