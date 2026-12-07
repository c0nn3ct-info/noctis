package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
	"noctis/internal/subs"
)

// fakeFetcher answers from a table, so the tests never touch the network.
type fakeFetcher struct {
	bodies  map[string]string
	headers map[string]http.Header
	errs    map[string]error
	seen    []subs.Headers
	// onFetch runs while the body is "in flight", so a test can change the
	// store underneath the refresh.
	onFetch func()
}

func (f *fakeFetcher) Fetch(_ context.Context, url string, h subs.Headers) (*subs.Result, error) {
	f.seen = append(f.seen, h)
	if f.onFetch != nil {
		f.onFetch()
	}
	if err := f.errs[url]; err != nil {
		return nil, err
	}
	hdr := f.headers[url]
	if hdr == nil {
		hdr = http.Header{}
	}
	return subs.Read(&subs.Response{Status: 200, Header: hdr, Body: f.bodies[url], FinalURL: url}, h.HWID)
}

const (
	subURL  = "https://panel.example/sub/abc"
	subURL2 = "https://other.example/sub/xyz"
	linkUS2 = "ss://aes-256-gcm:pw2@5.6.7.8:8388#Chicago"
)

func subsApp(t *testing.T) (*App, *fakeFetcher) {
	t.Helper()
	a := testApp(t)
	f := &fakeFetcher{bodies: map[string]string{}, headers: map[string]http.Header{}, errs: map[string]error{}}
	a.Subs = f
	a.Now = func() time.Time { return time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC) }
	return a, f
}

func TestAddSubscription(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE + "\n"
	f.headers[subURL] = http.Header{"Subscription-Userinfo": {"upload=1; download=2; total=30; expire=1800000000"}, "Profile-Title": {"Happ RU"}}
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if res.Added != 2 || res.Subscription != "panel.example" || res.Usage == nil || res.Usage.Total != 30 || res.ProfileTitle != "Happ RU" {
		t.Errorf("got %+v", res)
	}
	// The device id was generated for the first fetch and sent with it.
	st, _ := a.Store.Read()
	if st.Identity.ClientHWID == "" || st.Identity.Source != "generated" || st.Identity.EnrolledAt == 0 {
		t.Errorf("identity = %+v", st.Identity)
	}
	if len(f.seen) != 1 || f.seen[0].HWID != st.Identity.ClientHWID {
		t.Errorf("fetch carried %+v", f.seen)
	}
	subsList, _ := a.ListSubscriptions()
	if len(subsList) != 1 || subsList[0].Servers != 2 || subsList[0].IntervalMs != DefaultInterval.Milliseconds() ||
		subsList[0].LastSucceededAt == 0 || subsList[0].LastAttemptAt == 0 || subsList[0].LastError != nil || subsList[0].ProfileTitle != "Happ RU" {
		t.Errorf("list = %+v", subsList)
	}
	servers, _ := a.ListServers()
	for _, s := range servers {
		if s.Source != "subscription" || s.Subscription != "panel.example" || s.SubscriptionID != subsList[0].ID {
			t.Errorf("server %+v is not marked as the subscription's", s)
		}
	}
	// A second fetch reuses the same identity: no silent rotation.
	if _, err := a.RefreshSubscription(context.Background(), "panel.example"); err != nil {
		t.Fatal(err)
	}
	if f.seen[1].HWID != f.seen[0].HWID {
		t.Error("the device id changed between fetches")
	}
}

func TestAddSubscriptionOptions(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: "  " + subURL + " ", Name: " Work ", Interval: 0, IntervalSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Subscription != "Work" {
		t.Errorf("name = %q", res.Subscription)
	}
	list, _ := a.ListSubscriptions()
	if list[0].IntervalMs != 0 || list[0].URL != subURL {
		t.Errorf("got %+v", list[0])
	}
	f.bodies[subURL2] = linkDE
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2, Interval: -time.Hour, IntervalSet: true}); err != nil {
		t.Fatal(err)
	}
	list, _ = a.ListSubscriptions()
	if list[1].IntervalMs != 0 {
		t.Errorf("a negative interval should read as off: %+v", list[1])
	}
}

func TestAddSubscriptionRejects(t *testing.T) {
	a, f := subsApp(t)
	for _, u := range []string{"", "ftp://x/sub", "panel.example/sub", "http://"} {
		if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: u}); !errors.Is(err, subs.ErrScheme) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
	f.bodies[subURL] = linkNL
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); !errors.Is(err, ErrSubscriptionExists) {
		t.Errorf("duplicate: err = %v", err)
	}
	// A URL that does not answer is not stored: the user has nothing to
	// remove again.
	f.errs[subURL2] = &subs.HTTPError{Status: 403}
	_, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2})
	var he *subs.HTTPError
	if !errors.As(err, &he) {
		t.Fatalf("err = %v", err)
	}
	list, _ := a.ListSubscriptions()
	if len(list) != 1 {
		t.Errorf("the failed subscription was stored: %+v", list)
	}
	// The duplicate check also runs under the lock: a race between two adds
	// of the same URL stores one.
	delete(f.errs, subURL2)
	f.bodies[subURL2] = linkUS
	f.onFetch = func() {
		f.onFetch = nil
		if _, err := a.Store.Update(0, func(st *store.State) error {
			st.Subscriptions = append(st.Subscriptions, &store.Subscription{ID: "raced", URL: subURL2, ServerIDs: []string{}})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2}); !errors.Is(err, ErrSubscriptionExists) {
		t.Errorf("raced add: err = %v", err)
	}
}

// The identity step is a write; a data directory that stops accepting writes
// between the duplicate check and it fails the add cleanly.
func TestAddSubscriptionIdentityFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only directory anyway")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: chmod only sets the read-only attribute, which does not stop creating, renaming or removing files in a directory")
	}
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	if err := os.Chmod(a.Dirs.Data, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(a.Dirs.Data, 0o700) })
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); err == nil {
		t.Fatal("want the identity write to fail")
	}
	if len(f.seen) != 0 {
		t.Error("the fetch went out without an identity")
	}
}

func TestRefreshReconciles(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE + "\n" + linkUS
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	before, _ := a.ListServers()
	idOf := map[string]string{}
	for _, s := range before {
		idOf[s.Name] = s.ID
	}
	// Amsterdam renamed (same tunnel), Frankfurt gone, Chicago new, NYC kept.
	f.bodies[subURL] = strings.Replace(linkNL, "#Amsterdam", "#Amsterdam%202", 1) + "\n" + linkUS + "\n" + linkUS2
	res, err := a.RefreshSubscription(context.Background(), "Sub")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if res.Added != 1 || res.Updated != 1 || res.Removed != 1 || res.Kept != 1 || res.Detached != 0 || !res.Changed() {
		t.Errorf("got %+v", res)
	}
	if !equal(res.AddedNames, []string{"Chicago"}) || !equal(res.UpdatedNames, []string{"Amsterdam 2"}) || !equal(res.RemovedNames, []string{"Frankfurt"}) {
		t.Errorf("names: %+v", res)
	}
	after, _ := a.ListServers()
	got := map[string]string{}
	for _, s := range after {
		got[s.Name] = s.ID
	}
	if got["Amsterdam 2"] != idOf["Amsterdam"] {
		t.Error("the renamed server lost its id")
	}
	if _, still := got["Frankfurt"]; still {
		t.Error("the removed server is still there")
	}
	if len(after) != 3 {
		t.Errorf("%d servers", len(after))
	}
	// A refresh that changes nothing says so and writes nothing.
	revBefore := res.Revision
	res, err = a.RefreshSubscription(context.Background(), "Sub")
	if err != nil || res.Changed() || res.Kept != 3 {
		t.Errorf("second refresh: %+v %v", res, err)
	}
	// The timestamps are the same instant under the fixed clock, so the
	// revision is untouched.
	if res.Revision != revBefore {
		t.Errorf("revision moved on a no-op refresh: %d -> %d", revBefore, res.Revision)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The selected server leaving the list stays as a manual entry by default;
// with the preference off it goes and the selection is cleared.
func TestRefreshDetachesTheSelectedServer(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	f.bodies[subURL] = linkNL
	res, err := a.RefreshSubscription(context.Background(), "Sub")
	if err != nil {
		t.Fatal(err)
	}
	if res.Detached != 1 || res.Removed != 0 || !equal(res.DetachedNames, []string{"Frankfurt"}) {
		t.Errorf("got %+v", res)
	}
	servers, _ := a.ListServers()
	var fra *ServerSummary
	for i := range servers {
		if servers[i].Name == "Frankfurt" {
			fra = &servers[i]
		}
	}
	if fra == nil || fra.Source != "manual" || fra.Subscription != "" || !fra.Selected {
		t.Fatalf("Frankfurt = %+v", fra)
	}
	// It rejoins under the same id when the panel advertises it again.
	f.bodies[subURL] = linkNL + "\n" + linkDE
	res, err = a.RefreshSubscription(context.Background(), "Sub")
	if err != nil || res.Updated != 1 || res.Added != 0 {
		t.Fatalf("rejoin: %+v %v", res, err)
	}
	servers, _ = a.ListServers()
	for _, s := range servers {
		if s.Name == "Frankfurt" && (s.ID != fra.ID || s.Source != "subscription") {
			t.Errorf("rejoined as %+v", s)
		}
	}

	// With the preference off, the pick goes with the list.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Preferences.KeepServerOnSubscriptionDrop = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.bodies[subURL] = linkNL
	res, err = a.RefreshSubscription(context.Background(), "Sub")
	if err != nil || res.Removed != 1 || res.Detached != 0 {
		t.Fatalf("got %+v %v", res, err)
	}
	servers, _ = a.ListServers()
	for _, s := range servers {
		if s.Selected {
			t.Errorf("%s is still selected", s.Name)
		}
	}
}

// A manual server that turns out to be in the list joins the subscription
// under the id it already has.
func TestRefreshAdoptsManualServer(t *testing.T) {
	a, f := subsApp(t)
	if _, err := a.AddServers([]string{linkDE}); err != nil {
		t.Fatal(err)
	}
	manual, _ := a.ListServers()
	f.bodies[subURL] = linkNL + "\n" + linkDE
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 1 {
		t.Errorf("got %+v", res)
	}
	servers, _ := a.ListServers()
	if len(servers) != 2 {
		t.Fatalf("%d servers", len(servers))
	}
	for _, s := range servers {
		if s.Name == "Frankfurt" && (s.ID != manual[0].ID || s.Source != "subscription" || s.Subscription != "Sub") {
			t.Errorf("Frankfurt = %+v", s)
		}
	}
}

// A failed fetch is recorded on the subscription — attempt and error, never
// the success time — and the servers stay as they were.
func TestRefreshFailureIsRecorded(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	firstList, _ := a.ListSubscriptions()
	first := firstList[0]
	a.Now = func() time.Time { return time.Date(2026, 9, 6, 13, 0, 0, 0, time.UTC) }
	f.errs[subURL] = &subs.HTTPError{Status: 503, RetryAfter: time.Minute}
	_, err := a.RefreshSubscription(context.Background(), "Sub")
	var he *subs.HTTPError
	if !errors.As(err, &he) {
		t.Fatalf("err = %v", err)
	}
	list, _ := a.ListSubscriptions()
	s := list[0]
	if s.LastError == nil || s.LastError.Code != "http_503" || !strings.Contains(s.LastError.Message, "503") {
		t.Errorf("lastError = %+v", s.LastError)
	}
	if s.LastAttemptAt <= first.LastAttemptAt || s.LastSucceededAt != first.LastSucceededAt {
		t.Errorf("timestamps: %+v vs %+v", s, first)
	}
	servers, _ := a.ListServers()
	if len(servers) != 1 {
		t.Errorf("the failed refresh changed the library: %+v", servers)
	}
	// A success clears the error.
	delete(f.errs, subURL)
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); err != nil {
		t.Fatal(err)
	}
	list, _ = a.ListSubscriptions()
	if list[0].LastError != nil || list[0].LastSucceededAt <= first.LastSucceededAt {
		t.Errorf("after success: %+v", list[0])
	}
}

// The subscription vanishing or changing its URL while the body is in flight
// aborts the commit: a late answer must not resurrect a removed subscription.
func TestRefreshStale(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	f.onFetch = func() {
		f.onFetch = nil
		if _, err := a.RemoveSubscriptions([]string{"Sub"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); !errors.Is(err, ErrStale) {
		t.Errorf("err = %v, want ErrStale", err)
	}
	servers, _ := a.ListServers()
	if len(servers) != 0 {
		t.Errorf("the late answer wrote servers: %+v", servers)
	}
}

func TestRefreshOneFlight(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	list, _ := a.ListSubscriptions()
	if !a.beginFlight(list[0].ID) {
		t.Fatal("could not take the flight")
	}
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); !errors.Is(err, ErrRefreshInFlight) {
		t.Errorf("err = %v", err)
	}
	a.endFlight(list[0].ID)
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); err != nil {
		t.Errorf("after release: %v", err)
	}
}

func TestRefreshUnknownAndCorrupt(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.RefreshSubscription(context.Background(), "nope"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v", err)
	}
	if _, err := a.RefreshSubscription(context.Background(), ""); !errors.Is(err, ErrNoMatch) {
		t.Errorf("empty: err = %v", err)
	}
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RefreshSubscription(context.Background(), "x"); err == nil {
		t.Error("refresh on a corrupt store succeeded")
	}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); err == nil {
		t.Error("add on a corrupt store succeeded")
	}
	if _, err := a.RefreshAll(context.Background()); err == nil {
		t.Error("refresh-all on a corrupt store succeeded")
	}
	if _, err := a.RemoveSubscriptions([]string{"x"}); err == nil {
		t.Error("remove on a corrupt store succeeded")
	}
	if _, err := a.ListSubscriptions(); err == nil {
		t.Error("list on a corrupt store succeeded")
	}
	if _, err := a.ImportText(linkNL); err == nil {
		t.Error("import on a corrupt store succeeded")
	}
	// The identity step fails the same way when it is the first thing to
	// touch the store.
	if _, err := a.refresh(context.Background(), "id", subURL); err == nil {
		t.Error("refresh with a corrupt store at the identity step succeeded")
	}
}

func TestRefreshRoutingProfile(t *testing.T) {
	a, f := subsApp(t)
	happ := "happ://routing/onadd/" + b64(`{"Name":"Panel","GlobalProxy":"false","ProxySites":["geosite:youtube"],"DirectSites":["intranet.local"]}`)
	f.bodies[subURL] = linkNL
	f.headers[subURL] = http.Header{"Routing": {happ}, "Routing-Enable": {"true"}, "Profile-Title": {"Happ RU"}}
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"})
	if err != nil {
		t.Fatal(err)
	}
	if res.RoutingProfile != "Happ RU" {
		t.Errorf("profile = %q", res.RoutingProfile)
	}
	st, _ := a.Store.Read()
	if len(st.RoutingProfiles) != 1 {
		t.Fatalf("profiles = %+v", st.RoutingProfiles)
	}
	p := st.RoutingProfiles[0]
	if p.Source != "imported" || p.Name != "Happ RU" || p.SourceSubscriptionID != res.ID || !equal(p.Routing.ProxyGeosite, []string{"youtube"}) || p.Routing.SourceSubscriptionID != res.ID {
		t.Errorf("profile = %+v", p)
	}
	// First import with routing-enable: true seeds the active profile.
	if st.Routing.ActiveProfileID != p.ID {
		t.Errorf("active = %q, want %q", st.Routing.ActiveProfileID, p.ID)
	}
	if st.Subscriptions[0].Routing == nil || !equal(st.Subscriptions[0].Routing.DirectDomains, []string{"intranet.local"}) {
		t.Errorf("sub routing = %+v", st.Subscriptions[0].Routing)
	}
	list, _ := a.ListSubscriptions()
	if list[0].RoutingProfile != "Happ RU" {
		t.Errorf("list profile = %q", list[0].RoutingProfile)
	}

	// A user pick is never overridden, and a refresh updates the profile in
	// place rather than adding a second one.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Routing.ActiveProfileID = "user-pick"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.headers[subURL] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"true","BlockSites":["ads.example"]}`)}, "Routing-Enable": {"true"}}
	a.Now = func() time.Time { return time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC) }
	res, err = a.RefreshSubscription(context.Background(), "Sub")
	if err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if len(st.RoutingProfiles) != 1 || st.RoutingProfiles[0].ID != p.ID || !equal(st.RoutingProfiles[0].Routing.BlockDomains, []string{"ads.example"}) || st.RoutingProfiles[0].UpdatedAt <= p.UpdatedAt {
		t.Errorf("profiles after refresh = %+v", st.RoutingProfiles)
	}
	// The name stays the profile title the panel gave earlier.
	if st.RoutingProfiles[0].Name != "Happ RU" || res.RoutingProfile != "Happ RU" {
		t.Errorf("name = %q", st.RoutingProfiles[0].Name)
	}
	if st.Routing.ActiveProfileID != "user-pick" {
		t.Errorf("the user's pick was overridden: %q", st.Routing.ActiveProfileID)
	}
	// Routing gone from the panel: the subscription's copy is dropped, the
	// profile stays as the user's.
	f.headers[subURL] = http.Header{}
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if st.Subscriptions[0].Routing != nil || len(st.RoutingProfiles) != 1 {
		t.Errorf("after routing gone: %+v %+v", st.Subscriptions[0].Routing, st.RoutingProfiles)
	}
}

// Without a profile title the profile takes the subscription's name; without
// routing-enable the panel's wish is unknown and the pick is left alone.
func TestRefreshRoutingProfileDefaults(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = `{"outbounds":[{"type":"trojan","tag":"de","server":"de.example","server_port":443,"password":"pw"}],"route":{"rules":[{"outbound":"direct","domain":["a.example"]}]}}`
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"})
	if err != nil {
		t.Fatal(err)
	}
	if res.RoutingProfile != "Sub" {
		t.Errorf("profile = %q", res.RoutingProfile)
	}
	st, _ := a.Store.Read()
	if st.Routing.ActiveProfileID != "" {
		t.Errorf("active profile set without the panel asking: %q", st.Routing.ActiveProfileID)
	}
	// Explicitly false: also left alone.
	f.bodies[subURL2] = linkNL
	f.headers[subURL2] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"true"}`)}, "Routing-Enable": {"false"}}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2, Name: "Two"}); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if st.Routing.ActiveProfileID != "" || len(st.RoutingProfiles) != 2 {
		t.Errorf("got %+v", st.Routing)
	}
}

func TestRefreshAll(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL], f.bodies[subURL2] = linkNL, linkDE
	for _, u := range []string{subURL, subURL2} {
		if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: u}); err != nil {
			t.Fatal(err)
		}
	}
	f.errs[subURL2] = &subs.NoServersError{Code: "device_limit", HWID: "x"}
	f.bodies[subURL] = linkNL + "\n" + linkUS
	outcomes, err := a.RefreshAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("got %+v", outcomes)
	}
	if outcomes[0].Result == nil || outcomes[0].Result.Added != 1 || outcomes[0].Error != "" || outcomes[0].Subscription != "panel.example" {
		t.Errorf("first = %+v", outcomes[0])
	}
	if outcomes[1].Result != nil || outcomes[1].Code != "device_limit" || !strings.Contains(outcomes[1].Error, "limit") {
		t.Errorf("second = %+v", outcomes[1])
	}
	// Nothing to refresh is an empty list, not an error.
	empty, _ := subsApp(t)
	if out, err := empty.RefreshAll(context.Background()); err != nil || len(out) != 0 {
		t.Errorf("got %v %v", out, err)
	}
}

func TestRemoveSubscriptions(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE
	f.headers[subURL] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"true"}`)}, "Routing-Enable": {"true"}}
	res, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddServers([]string{linkUS}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SelectServer("Amsterdam"); err != nil {
		t.Fatal(err)
	}
	// Frankfurt detaches to manual first, so it must survive the removal.
	f.bodies[subURL] = linkNL + "\n" + linkDE
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	f.bodies[subURL] = linkNL
	if r, err := a.RefreshSubscription(context.Background(), "Sub"); err != nil || r.Detached != 1 {
		t.Fatalf("detach: %+v %v", r, err)
	}
	if _, err := a.SelectServer("Amsterdam"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Routing.LastProfileID = st.Routing.ActiveProfileID
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	out, err := a.RemoveSubscriptions([]string{res.ID[:8]})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !equal(out.Removed, []string{"Sub"}) || out.Servers != 1 || out.Profiles != 1 {
		t.Errorf("got %+v", out)
	}
	servers, _ := a.ListServers()
	if len(servers) != 2 {
		t.Errorf("servers left: %+v", servers)
	}
	for _, s := range servers {
		if s.Name == "Amsterdam" {
			t.Error("the subscription's server survived")
		}
		if s.Selected {
			t.Errorf("%s is still selected", s.Name)
		}
	}
	st, _ := a.Store.Read()
	if len(st.Subscriptions) != 0 || len(st.RoutingProfiles) != 0 || st.Routing.ActiveProfileID != "" || st.Routing.LastProfileID != "" {
		t.Errorf("state = subs %d profiles %d routing %+v", len(st.Subscriptions), len(st.RoutingProfiles), st.Routing)
	}
}

func TestRemoveSubscriptionsResolves(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL], f.bodies[subURL2] = linkNL, linkDE
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Same"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2, Name: "Same"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RemoveSubscriptions([]string{"Same"}); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("err = %v", err)
	}
	list, _ := a.ListSubscriptions()
	// All or nothing: a typo removes no subscription, not even the one named
	// correctly before it.
	if _, err := a.RemoveSubscriptions([]string{list[0].ID, "typo"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v", err)
	}
	if list, _ = a.ListSubscriptions(); len(list) != 2 {
		t.Errorf("a subscription was removed anyway: %+v", list)
	}
	if _, err := a.RemoveSubscriptions([]string{list[0].ID}); err != nil {
		t.Errorf("by full id: %v", err)
	}
	// A user-made profile that happens to name the subscription stays.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "mine", Name: "Mine", Source: "user", SourceSubscriptionID: list[1].ID})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RemoveSubscriptions([]string{list[1].ID}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Store.Read()
	if len(st.RoutingProfiles) != 1 || st.RoutingProfiles[0].ID != "mine" {
		t.Errorf("profiles = %+v", st.RoutingProfiles)
	}
}

func TestImportText(t *testing.T) {
	a, _ := subsApp(t)
	doc := `{"outbounds":[{"type":"trojan","tag":"de","server":"de.example","server_port":443,"password":"pw"},{"type":"vless","server":"h","server_port":1}]}`
	res, err := a.ImportText(doc)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added() != 1 || !res.Failed() || res.Revision != 1 {
		t.Errorf("got %+v", res)
	}
	servers, _ := a.ListServers()
	if len(servers) != 1 || servers[0].Source != "manual" {
		t.Errorf("servers = %+v", servers)
	}
	// Again: a duplicate, and no write.
	res, err = a.ImportText(doc)
	if err != nil || res.Added() != 0 || res.count(AddedDuplicate) != 1 || res.Revision != 1 {
		t.Errorf("second import: %+v %v", res, err)
	}
	// Placeholders are reported, not stored; nothing recognised is one
	// failure that describes the text.
	res, err = a.ImportText("trojan://x@0.0.0.0:1#Limit%20of%20devices%20reached")
	if err != nil || len(res.Entries) != 1 || res.Entries[0].Outcome != AddedSentinel || res.Entries[0].Hint != "hwid" || res.Revision != 0 {
		t.Errorf("sentinel import: %+v %v", res, err)
	}
	res, err = a.ImportText("<html>login</html>")
	if err != nil || len(res.Entries) != 1 || res.Entries[0].Outcome != AddedFailed || !strings.Contains(res.Entries[0].Error, "HTML/XML page") {
		t.Errorf("html import: %+v %v", res, err)
	}
}

func TestErrorCodes(t *testing.T) {
	cases := map[string]error{
		"http_429":   &subs.HTTPError{Status: 429},
		"no_servers": &subs.NoServersError{Code: "no_servers"},
		"bad_url":    subs.ErrScheme,
		"too_large":  subs.ErrTooLarge,
		"redirects":  subs.ErrRedirects,
		"timeout":    context.DeadlineExceeded,
		"cancelled":  context.Canceled,
		"network":    errors.New("dial tcp: connection refused"),
	}
	for want, err := range cases {
		if got := errorCode(err); got != want {
			t.Errorf("%v -> %q, want %q", err, got, want)
		}
	}
}

func TestResolveSubscriptionPrefix(t *testing.T) {
	st := store.NewState()
	st.Subscriptions = append(st.Subscriptions, &store.Subscription{ID: "abcdef01-0000", Name: "One"}, &store.Subscription{ID: "abcdef02-0000", Name: "Two"})
	if s, err := resolveSubscription(st, "abcdef02"); err != nil || s.Name != "Two" {
		t.Errorf("prefix: %v %v", s, err)
	}
	if _, err := resolveSubscription(st, "abcdef0"); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("ambiguous prefix: %v", err)
	}
	if _, err := resolveSubscription(st, "abc"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("short prefix: %v", err)
	}
}

// The wall clock is used when no test clock is planted.
func TestNowDefaultsToWallClock(t *testing.T) {
	a := testApp(t)
	if time.Since(a.now()) > time.Minute {
		t.Error("now() is not the wall clock")
	}
}

func b64(s string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	data := []byte(s)
	for i := 0; i < len(data); i += 3 {
		var chunk [3]byte
		n := copy(chunk[:], data[i:])
		v := uint(chunk[0])<<16 | uint(chunk[1])<<8 | uint(chunk[2])
		out.WriteByte(alphabet[v>>18&63])
		out.WriteByte(alphabet[v>>12&63])
		if n > 1 {
			out.WriteByte(alphabet[v>>6&63])
		} else {
			out.WriteByte('=')
		}
		if n > 2 {
			out.WriteByte(alphabet[v&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

var _ = domain.VLESS

// A name the reader chose survives a refresh; the panel's own name does not.
// Renaming a subscription's server would be pointless if the next fetch took it
// back, and a fetch happens on a timer.
func TestRefreshKeepsAUserRename(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE + "\n"
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ := a.ListServers()
	var renamed, untouched string
	for _, s := range list {
		if s.Name == "Amsterdam" {
			renamed = s.ID
		}
		if s.Name == "Frankfurt" {
			untouched = s.ID
		}
	}
	if renamed == "" || untouched == "" {
		t.Fatalf("the fixture did not land: %+v", list)
	}
	if _, err := a.RenameServer(renamed, "my nl box"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := a.RefreshAll(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	after, _ := a.ResolveServer(renamed)
	if after.Name != "my nl box" {
		t.Errorf("the refresh took the rename back: %q", after.Name)
	}
	if !after.Renamed {
		t.Error("the mark did not survive the refresh")
	}
	// It is still the panel's server in every other way.
	if after.Source != domain.SourceSubscription {
		t.Errorf("the rename detached it: %q", after.Source)
	}
	// A server nobody renamed still takes the panel's name.
	other, _ := a.ResolveServer(untouched)
	if other.Name != "Frankfurt" || other.Renamed {
		t.Errorf("an untouched server changed: %q renamed=%v", other.Name, other.Renamed)
	}
	// The panel renaming its own entry reaches the untouched one and not the
	// renamed one.
	f.bodies[subURL] = strings.Replace(linkNL, "#Amsterdam", "#Amsterdam-2", 1) + "\n" +
		strings.Replace(linkDE, "#Frankfurt", "#Frankfurt-2", 1) + "\n"
	if _, err := a.RefreshAll(context.Background()); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	after, _ = a.ResolveServer(renamed)
	if after.Name != "my nl box" {
		t.Errorf("the panel overwrote a chosen name: %q", after.Name)
	}
	other, _ = a.ResolveServer(untouched)
	if other.Name != "Frankfurt-2" {
		t.Errorf("the panel's rename did not land: %q", other.Name)
	}
}

func strp(s string) *string { return &s }

func TestEditSubscription(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	f.bodies[subURL2] = linkDE
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Work"}); err != nil {
		t.Fatal(err)
	}

	// Rename, re-point and change the interval in one edit.
	dur := 30 * time.Minute
	got, err := a.EditSubscription("Work", EditSubscriptionInput{Name: strp(" Home "), URL: strp(subURL2), Interval: &dur})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Home" || got.URL != subURL2 || got.IntervalMs != dur.Milliseconds() {
		t.Errorf("edit result = %+v", got)
	}
	// Re-pointing does not fetch: the servers stay until the next refresh.
	list, _ := a.ListSubscriptions()
	if list[0].Name != "Home" || list[0].URL != subURL2 {
		t.Errorf("stored edit = %+v", list[0])
	}
	// The single-subscription read the editor opens on returns the same record.
	one, err := a.Subscription("Home")
	if err != nil || one.URL != subURL2 || one.IntervalMs != dur.Milliseconds() {
		t.Errorf("Subscription read = %+v (%v)", one, err)
	}
	if _, err := a.Subscription("nope"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown Subscription: err = %v", err)
	}

	// A nil field is left alone; a negative interval reads as off.
	off := -time.Hour
	if _, err := a.EditSubscription("Home", EditSubscriptionInput{Interval: &off}); err != nil {
		t.Fatal(err)
	}
	list, _ = a.ListSubscriptions()
	if list[0].Name != "Home" || list[0].IntervalMs != 0 {
		t.Errorf("interval-only edit changed the name or kept the interval: %+v", list[0])
	}
}

func TestEditSubscriptionRejects(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL
	f.bodies[subURL2] = linkDE
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL2, Name: "Two"}); err != nil {
		t.Fatal(err)
	}
	// A name that trims to nothing is refused.
	if _, err := a.EditSubscription("One", EditSubscriptionInput{Name: strp("  ")}); !errors.Is(err, ErrEmptySubscriptionName) {
		t.Errorf("empty name: err = %v", err)
	}
	// A non-http URL is refused.
	if _, err := a.EditSubscription("One", EditSubscriptionInput{URL: strp("ftp://x/y")}); !errors.Is(err, subs.ErrScheme) {
		t.Errorf("bad url: err = %v", err)
	}
	// A URL another subscription already holds is refused.
	if _, err := a.EditSubscription("One", EditSubscriptionInput{URL: strp(subURL2)}); !errors.Is(err, ErrSubscriptionExists) {
		t.Errorf("duplicate url: err = %v", err)
	}
	// An unknown subscription is a no-match.
	if _, err := a.EditSubscription("nope", EditSubscriptionInput{Name: strp("x")}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown ref: err = %v", err)
	}
}
