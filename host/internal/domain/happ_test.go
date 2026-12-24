package domain

import (
	"testing"
)

func happHeader(t *testing.T, payload map[string]any) string {
	t.Helper()
	return happPrefix + b64(mustJSON(t, payload))
}

func TestHappHeaderRejects(t *testing.T) {
	for _, h := range []string{"", "   ", happPrefix + "!!!notbase64!!!", b64("not json at all"), b64(`"just a string"`), b64("null"), b64("[1,2]")} {
		if got := ParseHappRoutingHeader(h, "true"); got != nil {
			t.Errorf("%q parsed: %+v", h, got)
		}
	}
}

func TestHappBuckets(t *testing.T) {
	out := ParseHappRoutingHeader(happHeader(t, map[string]any{
		"Name": "RoscomVPN", "GlobalProxy": "true", "RouteOrder": "block-proxy-direct",
		"DirectSites": []any{"geosite:private", "geosite:microsoft", "my-intranet.local"}, "DirectIp": []any{"geoip:private"},
		"ProxySites": []any{"geosite:youtube", "geosite:telegram"}, "ProxyIp": []any{"203.0.113.0/24"},
		"BlockSites": []any{"geosite:torrent", "ads.example"}, "BlockIp": []any{"198.51.100.0/24"},
	}), "true")
	if out == nil || out.Name != "RoscomVPN" || !out.DefaultEnabled {
		t.Fatalf("got %+v", out)
	}
	r := out.Routing
	want := &Routing{
		ProxyDomains: []string{}, DirectDomains: []string{"my-intranet.local"}, BlockDomains: []string{"ads.example"},
		ProxyGeosite: []string{"youtube", "telegram"}, DirectGeosite: []string{"private", "microsoft"}, BlockGeosite: []string{"torrent"},
		ProxyGeoIP: []string{"203.0.113.0/24"}, DirectGeoIP: []string{"private"}, BlockGeoIP: []string{"198.51.100.0/24"},
		Mode: RoutingGlobal, Unmatched: "proxy", RuleOrder: "block-proxy-direct",
	}
	if mustJSON(t, r) != mustJSON(t, want) {
		t.Errorf("got  %s\nwant %s", mustJSON(t, r), mustJSON(t, want))
	}
}

func TestHappBareBase64AndDefaults(t *testing.T) {
	out := ParseHappRoutingHeader(b64(mustJSON(t, map[string]any{"ProxySites": []any{"geosite:youtube"}, "GlobalProxy": "false"})), "")
	if out == nil || !equalStrings(out.Routing.ProxyGeosite, []string{"youtube"}) || out.Routing.Mode != RoutingRules || out.DefaultEnabled {
		t.Fatalf("got %+v", out)
	}
	if ParseHappRoutingHeader(happHeader(t, map[string]any{"GlobalProxy": "true"}), "").DefaultEnabled {
		t.Error("routing-enable absent should read as false")
	}
}

func TestHappPrefixesAndJunk(t *testing.T) {
	out := ParseHappRoutingHeader(happHeader(t, map[string]any{
		"DirectSites": []any{"domain:intranet.local", "ext:custom-rules", `regexp:.*\.dev`},
		"ProxySites":  []any{42, "   ", "ok.example"},
		"DirectIp":    "geoip:ru", // not an array: ignored
	}), "false")
	if !equalStrings(out.Routing.DirectDomains, []string{"intranet.local", `.*\.dev`}) || !equalStrings(out.Routing.DirectGeosite, []string{"custom-rules"}) {
		t.Errorf("direct: %+v", out.Routing)
	}
	if !equalStrings(out.Routing.ProxyDomains, []string{"ok.example"}) || out.Routing.DirectGeoIP != nil || out.DefaultEnabled {
		t.Errorf("proxy: %+v", out.Routing)
	}
}

func TestHappRuleOrderAndGlobalProxy(t *testing.T) {
	order := func(v any) RuleOrder {
		return ConvertHappJSON(map[string]any{"RouteOrder": v}, "").Routing.RuleOrder
	}
	if order("direct-proxy-block") != "direct-proxy-block" || order("proxy-direct-block") != "proxy-direct-block" || order("Block-Proxy-Direct") != "block-proxy-direct" {
		t.Error("known orders not recognised")
	}
	if order("bogus") != "" || order(nil) != "" {
		t.Error("unknown order kept")
	}
	if ConvertHappJSON(map[string]any{"GlobalProxy": true}, "").Routing.Mode != RoutingGlobal || ConvertHappJSON(map[string]any{"GlobalProxy": false}, "").Routing.Mode != RoutingRules {
		t.Error("boolean GlobalProxy misread")
	}
	// GlobalProxy is where the traffic no list names goes, so it has to reach
	// the field the cores are built from.
	if got := ConvertHappJSON(map[string]any{"GlobalProxy": true}, "").Routing; got.Rest() != "proxy" {
		t.Errorf("GlobalProxy leaves the rest %q", got.Rest())
	}
	if got := ConvertHappJSON(map[string]any{"GlobalProxy": false}, "").Routing; got.Unmatched != "" || got.Rest() != "direct" {
		t.Errorf("no GlobalProxy: unmatched %q, rest %q", got.Unmatched, got.Rest())
	}
	if !IsHappJSON(map[string]any{"BlockIp": []any{}}) || IsHappJSON(map[string]any{"outbounds": []any{}}) {
		t.Error("IsHappJSON is wrong")
	}
}
