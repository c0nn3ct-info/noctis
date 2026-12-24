package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/store"
)

func TestCompileDefaults(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.AddServers([]string{linkDE}); err != nil {
		t.Fatal(err)
	}
	res, err := a.Compile(CompileInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if res.Core != domain.CoreSingBox || res.Variant != compile.VariantSingBox || res.Format != "json" || res.Mode != domain.RoutingGlobal || !res.Redacted {
		t.Errorf("result = %+v", res)
	}
	if strings.Contains(res.Config, "hunter2") || !strings.Contains(res.Config, domain.Redacted) {
		t.Errorf("credentials in a redacted config:\n%s", res.Config)
	}
	if len(res.Endpoints) != 1 || res.Endpoints[0].Kind != compile.EndpointMixed || res.Endpoints[0].Port != 1080 {
		t.Errorf("endpoints = %+v", res.Endpoints)
	}
	// With the real credentials, on request.
	res, err = a.Compile(CompileInput{Ref: "Frankfurt", IncludeSecrets: true, Port: 2080})
	if err != nil || res.Redacted || !strings.Contains(res.Config, "hunter2") || res.Endpoints[0].Port != 2080 {
		t.Errorf("secrets: %+v %v", res, err)
	}
}

func TestCompileCoreAndSchemaChoices(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.AddServers([]string{linkDE}); err != nil {
		t.Fatal(err)
	}
	legacy, err := a.Compile(CompileInput{Ref: "Frankfurt", Legacy: true})
	if err != nil || legacy.Variant != compile.VariantSingBoxLegacy {
		t.Errorf("legacy: %+v %v", legacy, err)
	}
	xray, err := a.Compile(CompileInput{Ref: "Frankfurt", Core: domain.CoreXray, Port: 3000})
	if err != nil || xray.Variant != compile.VariantXray || len(xray.Endpoints) != 2 || xray.Endpoints[1].Port != 3001 {
		t.Errorf("xray: %+v %v", xray, err)
	}
	xray, err = a.Compile(CompileInput{Ref: "Frankfurt", Core: domain.CoreXray, HTTPPort: 9000})
	if err != nil || xray.Endpoints[1].Port != 9000 {
		t.Errorf("xray http port: %+v %v", xray, err)
	}
	mihomo, err := a.Compile(CompileInput{Ref: "Frankfurt", Core: domain.CoreMihomo, BindInterface: "en0"})
	if err != nil || mihomo.Format != "yaml" || !strings.Contains(mihomo.Config, "interface-name: en0") {
		t.Errorf("mihomo: %+v %v", mihomo, err)
	}
	// The preference picks the core when it can carry the server.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Preferences.PreferredCore = "xray"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pref, err := a.Compile(CompileInput{Ref: "Frankfurt"})
	if err != nil || pref.Core != domain.CoreXray {
		t.Errorf("preferred: %+v %v", pref, err)
	}
	// A server no core can run says so.
	if _, err := a.AddServers([]string{"vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=meek#KCP"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Compile(CompileInput{Ref: "KCP"}); !errors.Is(err, ErrNoCore) || !strings.Contains(err.Error(), "meek") {
		t.Errorf("meek: %v", err)
	}
	// And a core that cannot run a server it was asked for says which can.
	if _, err := a.Compile(CompileInput{Ref: "Frankfurt", Core: domain.CoreXray, Legacy: true}); err != nil {
		t.Errorf("legacy is a sing-box flag, ignored elsewhere: %v", err)
	}
	if _, err := a.AddServers([]string{"hysteria2://pw@hy.example:443#HY"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Compile(CompileInput{Ref: "HY", Core: domain.CoreXray}); !errors.Is(err, compile.ErrUnsupported) {
		t.Errorf("xray hysteria2: %v", err)
	}
}

func TestCompileRouting(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	f.headers[subURL] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"false","ProxySites":["geosite:youtube","proxy.example"]}`)}, "Routing-Enable": {"true"}}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	// The active profile (seeded by routing-enable) is used in rules mode.
	res, err := a.Compile(CompileInput{Ref: "Amsterdam"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != domain.RoutingRules || res.Profile != "Sub" || !strings.Contains(res.Config, "proxy.example") {
		t.Errorf("active profile: %+v", res)
	}
	// Global ignores it; direct too.
	res, _ = a.Compile(CompileInput{Ref: "Amsterdam", Mode: domain.RoutingGlobal})
	if res.Mode != domain.RoutingGlobal || strings.Contains(res.Config, "proxy.example") {
		t.Errorf("global: %+v", res)
	}
	// A named profile implies rules mode.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Routing.Mode, st.Routing.ActiveProfileID = domain.RoutingGlobal, ""
		st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "work-0000-0000", Name: "Work", Source: "user",
			Routing: domain.Routing{DirectDomains: []string{"lan.example"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	res, err = a.Compile(CompileInput{Ref: "Amsterdam", Profile: "Work"})
	if err != nil || res.Mode != domain.RoutingRules || res.Profile != "Work" || !strings.Contains(res.Config, "lan.example") {
		t.Errorf("named profile: %+v %v", res, err)
	}
	if byID, err := a.Compile(CompileInput{Ref: "Amsterdam", Profile: "work-0000-0000"}); err != nil || byID.Profile != "Work" {
		t.Errorf("by id: %+v %v", byID, err)
	}
	res, err = a.Compile(CompileInput{Ref: "Amsterdam", Profile: "work-000", Mode: domain.RoutingDirect})
	if err != nil || res.Mode != domain.RoutingDirect || res.Profile != "Work" {
		t.Errorf("prefix + explicit mode: %+v %v", res, err)
	}
	if _, err := a.Compile(CompileInput{Ref: "Amsterdam", Profile: "nope"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown profile: %v", err)
	}
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "work-1111-1111", Name: "Work", Source: "user"})
		st.Routing.ActiveProfileID = "gone"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Compile(CompileInput{Ref: "Amsterdam", Profile: "Work"}); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("ambiguous profile: %v", err)
	}
	// An active profile id that points at nothing is no profile.
	res, err = a.Compile(CompileInput{Ref: "Amsterdam", Mode: domain.RoutingRules})
	if err != nil || res.Profile != "" {
		t.Errorf("dangling active profile: %+v %v", res, err)
	}
}

func TestCompileErrors(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.Compile(CompileInput{Ref: "nope"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown server: %v", err)
	}
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Compile(CompileInput{Ref: "x"}); err == nil {
		t.Error("compile on a corrupt store succeeded")
	}
}
