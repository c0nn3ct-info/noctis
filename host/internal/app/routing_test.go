package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"noctis/internal/domain"
	"noctis/internal/store"
)

func finalOf(t *testing.T, a *App, in CompileInput) string {
	t.Helper()
	in.Ref = "Amsterdam"
	res, err := a.Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"proxy-out", "direct"} {
		if strings.Contains(res.Config, `"final": "`+want+`"`) {
			return want
		}
	}
	t.Fatalf("no final in\n%s", res.Config)
	return ""
}

// A library nobody set a routing for sends its traffic through the server: that
// is what connecting to one is for. Rules with no profile is how a store starts
// out and what a removed subscription leaves behind.
func TestRoutingWithoutAProfile(t *testing.T) {
	a, f := subsApp(t)
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatal(err)
	}
	if got := finalOf(t, a, CompileInput{}); got != "proxy-out" {
		t.Errorf("a fresh library: unmatched traffic goes %s", got)
	}
	// What a session is started with is the same.
	st, _ := a.Store.Read()
	if mode, _, _, err := a.routingFor(st, "", ""); err != nil || mode != domain.RoutingGlobal {
		t.Errorf("a session: %s %v", mode, err)
	}
	// Asked for by name, rules are taken at their word: there are none.
	if got := finalOf(t, a, CompileInput{Mode: domain.RoutingRules}); got != "direct" {
		t.Errorf("--mode rules: %s", got)
	}
	// A profile the panel asks to have enabled still takes effect...
	f.bodies[subURL] = linkDE
	f.headers[subURL] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"false","ProxySites":["proxy.example"]}`)}, "Routing-Enable": {"true"}}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if mode, r, name, _ := a.routingFor(st, "", ""); mode != domain.RoutingRules || r == nil || name != "Sub" {
		t.Errorf("the panel's profile: %s %q", mode, name)
	}
	if got := finalOf(t, a, CompileInput{}); got != "direct" {
		t.Errorf("under the panel's profile: %s", got)
	}
	// ...and when it goes with its subscription, the server is used again.
	if _, err := a.RemoveSubscriptions([]string{"Sub"}); err != nil {
		t.Fatal(err)
	}
	if got := finalOf(t, a, CompileInput{}); got != "proxy-out" {
		t.Errorf("after the profile was removed: %s", got)
	}
	if err := a.SetRoutingMode("direct"); err != nil {
		t.Fatal(err)
	}
	if got := finalOf(t, a, CompileInput{}); got != "direct" {
		t.Errorf("direct: %s", got)
	}
}

// What `profiles edit --final` sets is what the core does with the rest, and what
// the profile says about itself.
func TestProfileFinalReachesTheCore(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateProfile("Work"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SelectProfile("Work"); err != nil {
		t.Fatal(err)
	}
	for final, want := range map[string]string{"proxy": "proxy-out", "direct": "direct"} {
		d, err := a.EditProfile("Work", EditProfileInput{Final: strptr(final)})
		if err != nil || d.Final != final {
			t.Fatalf("edit: %+v %v", d, err)
		}
		if got := finalOf(t, a, CompileInput{}); got != want {
			t.Errorf("--final %s: unmatched traffic goes %s", final, got)
		}
	}
	// The field the extension writes into every profile decides nothing, so a
	// library carried over from it routes as it did there.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfiles[0].Routing.Final, st.RoutingProfiles[0].Routing.Unmatched = "proxy", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := finalOf(t, a, CompileInput{}); got != "direct" {
		t.Errorf("the extension's final: %s", got)
	}
}
