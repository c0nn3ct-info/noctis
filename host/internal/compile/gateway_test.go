package compile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/domain"
)

// gateway is the broker's loopback SOCKS a mode-3 session dials out through.
func gateway() *Gateway {
	return &Gateway{Port: 41000, User: "gwuserAAAAAAAAAAAAAAAAAAAAAAAAAA", Pass: "gwpassBBBBBBBBBBBBBBBBBBBBBBBBBB"}
}

// upstream is the session's only inbound in mode 3: the mixed listener the
// capture hands the machine's traffic to, behind the spec's credentials.
func upstream() []Endpoint {
	return []Endpoint{{Tag: "upstream-in", Kind: EndpointMixed, Port: 41001,
		Users: []User{{Username: "upuserCCCCCCCCCCCCCCCCCCCCCCCCCC", Password: "uppassDDDDDDDDDDDDDDDDDDDDDDDDDD"}}}}
}

// gatewayVariants are the mode-3 session configs: global, and rules with a bind
// interface asked for, so the golden shows the binding is dropped.
var gatewayVariants = []struct {
	name string
	opts Options
}{
	{"singbox-gateway", Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: upstream(), Mode: domain.RoutingGlobal, Gateway: gateway()}},
	{"singbox-gateway-rules", Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: upstream(), Mode: domain.RoutingRules, Routing: routing(),
		BindInterface: "en0", ClashAPI: &ClashAPI{Addr: "127.0.0.1:9090", Secret: "s3cret"}, Gateway: gateway()}},
}

func TestGatewayDetourGolden(t *testing.T) {
	for _, fixture := range []string{"trojan", "hysteria2"} {
		s := srv(t, fixtures[fixture])
		for _, v := range gatewayVariants {
			res, err := Build(s, v.opts)
			if err != nil {
				t.Fatalf("%s/%s: %v", fixture, v.name, err)
			}
			path := filepath.Join("testdata", fixture+"."+v.name+".json")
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
}

// decode reads a compiled sing-box config back for the structural checks.
func decode(t *testing.T, res *Result) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(res.Config, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func list(doc map[string]any, keys ...string) []map[string]any {
	var cur any = doc
	for _, k := range keys {
		cur = cur.(map[string]any)[k]
	}
	var out []map[string]any
	for _, e := range cur.([]any) {
		out = append(out, e.(map[string]any))
	}
	return out
}

// Every protocol's outbound and every DNS server leaves through the gateway,
// nothing is left that dials direct, and the only inbound is the credentialed
// upstream.
func TestGatewayEverythingDetours(t *testing.T) {
	for name, uri := range fixtures {
		s := srv(t, uri)
		for _, v := range gatewayVariants {
			res, err := Build(s, v.opts)
			if errors.Is(err, ErrUnsupported) {
				continue
			}
			if err != nil {
				t.Fatalf("%s/%s: %v", name, v.name, err)
			}
			doc := decode(t, res)
			var gw map[string]any
			for _, ob := range list(doc, "outbounds") {
				switch ob["tag"] {
				case ProxyTag:
					if ob["detour"] != GatewayTag {
						t.Errorf("%s/%s: proxy detour = %v", name, v.name, ob["detour"])
					}
				case GatewayTag:
					gw = ob
				default:
					t.Errorf("%s/%s: an outbound besides the proxy and the gateway: %v", name, v.name, ob)
				}
				if ob["type"] == "direct" {
					t.Errorf("%s/%s: a direct outbound survived: %v", name, v.name, ob)
				}
			}
			if gw == nil || gw["type"] != "socks" || gw["server"] != "127.0.0.1" || gw["server_port"] != float64(41000) ||
				gw["username"] != gateway().User || gw["password"] != gateway().Pass || gw["version"] != "5" {
				t.Errorf("%s/%s: gateway outbound = %v", name, v.name, gw)
			}
			for _, srv := range list(doc, "dns", "servers") {
				// The remote resolver rides the proxy, which itself leaves through
				// the gateway; the bootstrap one goes to the gateway directly.
				want := GatewayTag
				if srv["tag"] == "remote" {
					want = ProxyTag
				}
				if srv["detour"] != want {
					t.Errorf("%s/%s: dns %v detour = %v, want %s", name, v.name, srv["tag"], srv["detour"], want)
				}
			}
			ibs := list(doc, "inbounds")
			if len(ibs) != 1 || ibs[0]["type"] != "mixed" || ibs[0]["listen_port"] != float64(41001) {
				t.Fatalf("%s/%s: inbounds = %v", name, v.name, ibs)
			}
			users, _ := ibs[0]["users"].([]any)
			if len(users) != 1 || users[0].(map[string]any)["username"] != upstream()[0].Users[0].Username ||
				users[0].(map[string]any)["password"] != upstream()[0].Users[0].Password {
				t.Errorf("%s/%s: upstream users = %v", name, v.name, ibs[0]["users"])
			}
			cfg := string(res.Config)
			if strings.Contains(cfg, `"direct"`) {
				t.Errorf("%s/%s: something still routes direct:\n%s", name, v.name, cfg)
			}
		}
	}
}

// A bind interface pins a socket to an adapter; through the gateway the broker
// is the one that leaves the machine, so the session must not bind at all.
func TestGatewayDropsBindInterface(t *testing.T) {
	opts := Options{Core: domain.CoreSingBox, CoreVersion: "1.13.13", Endpoints: upstream(), Gateway: gateway(), BindInterface: "en0"}
	res, err := Build(srv(t, fixtures["trojan"]), opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Config), "bind_interface") {
		t.Errorf("a gateway config binds an interface:\n%s", res.Config)
	}
	// Without the gateway the same options do bind, so the check above is not
	// vacuous.
	opts.Gateway = nil
	res, _ = Build(srv(t, fixtures["trojan"]), opts)
	if !strings.Contains(string(res.Config), "bind_interface") {
		t.Error("the control build did not bind")
	}
}

// A gateway the broker did not fully describe is refused rather than compiled
// into a config that cannot reach anything.
func TestGatewayNeedsCredentialsAndPort(t *testing.T) {
	tr := srv(t, fixtures["trojan"])
	for name, gw := range map[string]*Gateway{
		"no port":     {User: "u", Pass: "p"},
		"port range":  {Port: 70000, User: "u", Pass: "p"},
		"no user":     {Port: 1, Pass: "p"},
		"no password": {Port: 1, User: "u"},
	} {
		_, err := Build(tr, Options{CoreVersion: "1.13.13", Endpoints: upstream(), Gateway: gw})
		if !errors.Is(err, ErrEndpoint) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// The legacy schema has no qualified gateway form: refused, not guessed.
	if _, err := Build(tr, Options{CoreVersion: "1.10.7", Endpoints: upstream(), Gateway: gateway()}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("legacy gateway: %v", err)
	}
}

// An upstream's credentials are a secret: they reach the config, never the
// endpoint list a session publishes or prints.
func TestEndpointUsersStayOutOfJSON(t *testing.T) {
	data, err := json.Marshal(upstream()[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "uppass") || strings.Contains(string(data), "upuser") {
		t.Errorf("credentials in the endpoint JSON: %s", data)
	}
}
