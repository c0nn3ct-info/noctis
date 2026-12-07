package backup

import (
	"encoding/json"
	"strings"
	"testing"

	"noctis/internal/domain"
	"noctis/internal/store"
)

// file builds an extension-shaped backup out of Go values.
func file(t *testing.T, doc map[string]any) *File {
	t.Helper()
	doc["kind"] = Kind
	if _, ok := doc["format"]; !ok {
		doc["format"] = 1
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Backup
}

func wireServer(id, raw string) map[string]any {
	return map[string]any{"id": id, "protocol": "vless", "name": id, "host": "example.com", "port": 443, "raw": raw, "uuid": raw}
}

func wireSub(id, url string, serverIDs ...string) map[string]any {
	ids := make([]any, 0, len(serverIDs))
	for _, s := range serverIDs {
		ids = append(ids, s)
	}
	return map[string]any{"id": id, "name": id, "url": url, "lastFetched": 0, "intervalMs": 3_600_000, "serverIds": ids}
}

func profileDoc(id, name string, extra map[string]any) map[string]any {
	m := map[string]any{"id": id, "name": name, "source": "user", "routing": map[string]any{"proxyDomains": []any{"example.com"}, "directDomains": []any{}, "blockDomains": []any{}}, "createdAt": 1000, "updatedAt": 1000}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

const (
	uuidA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	uuidB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	uuidC = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	uuidS = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	uuidP = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
)

func TestPlanAddsNewAndKeepsExisting(t *testing.T) {
	st := store.NewState()
	local := srv(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443#local")
	st.Servers = append(st.Servers, local)
	f := file(t, map[string]any{"servers": []any{
		wireServer(uuidA, "d342d11e-d424-4583-b36e-524ab1f0afa4"), // the same tunnel as local, under another name
		wireServer(uuidB, "other-uuid"),
	}})
	p := NewPlan(st, f, Options{}, at)
	if p.Servers != (Counts{Added: 1, Unchanged: 1}) || len(p.AddedServers) != 1 || p.AddedServers[0] != uuidB {
		t.Errorf("servers = %+v names %v", p.Servers, p.AddedServers)
	}
	if !p.Changes() || p.Empty {
		t.Error("a plan with an addition changes the store")
	}
	p.Apply(st)
	if len(st.Servers) != 2 || st.Servers[1].ID != uuidB || st.Servers[1].Source != domain.SourceManual {
		t.Errorf("servers after apply: %+v", st.Servers)
	}
	// The pick lands on the first arrival when there was none.
	if st.Selection.SelectedServerID != uuidB || p.Selection != uuidB {
		t.Errorf("selection = %q", st.Selection.SelectedServerID)
	}
	// Again: nothing to do. The import is idempotent.
	again := NewPlan(st, file(t, map[string]any{"servers": []any{wireServer(uuidA, "d342d11e-d424-4583-b36e-524ab1f0afa4"), wireServer(uuidB, "other-uuid")}}), Options{}, at)
	if again.Changes() || again.Servers != (Counts{Unchanged: 2}) {
		t.Errorf("second plan = %+v", again.Preview)
	}
}

func TestPlanRemapsCollidingIDs(t *testing.T) {
	st := store.NewState()
	local := srv(t, "vless://local-uuid@example.com:443#local")
	local.ID, local.Source = uuidA, domain.SourceManual
	st.Servers = append(st.Servers, local)
	f := file(t, map[string]any{
		"servers":       []any{wireServer(uuidA, "other-uuid"), wireServer("not-a-uuid", "third")},
		"subscriptions": []any{wireSub(uuidS, "https://panel/sub", uuidA, "not-a-uuid", "gone")},
	})
	p := NewPlan(st, f, Options{}, at)
	if p.Servers != (Counts{Added: 2, Remapped: 2}) || p.Subscriptions != (Counts{Added: 1}) {
		t.Errorf("counts = %+v %+v", p.Servers, p.Subscriptions)
	}
	if len(p.Lossy) != 1 || !strings.Contains(p.Lossy[0], "1 server references are not in the file") {
		t.Errorf("lossy = %v", p.Lossy)
	}
	p.Apply(st)
	if len(st.Servers) != 3 || st.Servers[1].ID == uuidA || st.Servers[0].ID != uuidA {
		t.Errorf("ids after apply: %s %s %s", st.Servers[0].ID, st.Servers[1].ID, st.Servers[2].ID)
	}
	// The membership follows the new ids and the members are the
	// subscription's servers.
	sub := st.Subscriptions[0]
	if len(sub.ServerIDs) != 2 || sub.ServerIDs[0] != st.Servers[1].ID || sub.ServerIDs[1] != st.Servers[2].ID {
		t.Errorf("membership = %v", sub.ServerIDs)
	}
	for _, s := range st.Servers[1:] {
		if s.Source != domain.SourceSubscription {
			t.Errorf("%s is %s", s.ID, s.Source)
		}
	}
	if st.Servers[0].Source != domain.SourceManual {
		t.Error("the local server joined a subscription it is not in")
	}
}

func TestPlanSubscriptions(t *testing.T) {
	st := store.NewState()
	st.Subscriptions = append(st.Subscriptions, &store.Subscription{ID: "mine", URL: "https://panel/sub", ServerIDs: []string{}})
	f := file(t, map[string]any{"subscriptions": []any{
		wireSub(uuidS, "https://panel/sub"),
		merge(wireSub("mine", "https://other/sub"), map[string]any{"routing": map[string]any{"proxyDomains": []any{"a"}}}),
	}})
	p := NewPlan(st, f, Options{}, at)
	if p.Subscriptions != (Counts{Added: 1, Unchanged: 1, Remapped: 1}) || p.AddedSubscriptions[0] != "mine" {
		t.Errorf("counts = %+v", p.Subscriptions)
	}
	p.Apply(st)
	if len(st.Subscriptions) != 2 || st.Subscriptions[0].ID != "mine" || st.Subscriptions[1].ID == "mine" {
		t.Errorf("subs = %+v", st.Subscriptions)
	}
	if st.Subscriptions[1].Routing.SourceSubscriptionID != st.Subscriptions[1].ID {
		t.Error("the routing back-pointer did not follow the remap")
	}
}

func merge(a, b map[string]any) map[string]any {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func TestPlanProfiles(t *testing.T) {
	st := store.NewState()
	st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "mine", Name: "Work", Source: "user"})
	f := file(t, map[string]any{
		"subscriptions": []any{wireSub(uuidS, "https://panel/sub")},
		"routingProfiles": []any{
			profileDoc(uuidP, "Work", nil),  // name taken
			profileDoc("mine", "Home", nil), // id taken
			profileDoc(uuidA, "Panel", map[string]any{"source": "imported", "sourceSubscriptionId": uuidS}),           // its subscription came along
			profileDoc(uuidB, "Orphan", map[string]any{"source": "imported", "sourceSubscriptionId": "not-here"}),     // its subscription did not
			profileDoc(uuidC, "Fork", map[string]any{"forkedFromProfileId": "mine"}),                                  // parent is the remapped Home
			profileDoc("ffffffff-ffff-4fff-8fff-ffffffffffff", "Fork2", map[string]any{"forkedFromProfileId": uuidP}), // parent maps to the local Work
			profileDoc("99999999-9999-4999-8999-999999999999", "Fork3", map[string]any{"forkedFromProfileId": "dangling"}),
		},
	})
	p := NewPlan(st, f, Options{}, at)
	if p.Profiles != (Counts{Added: 6, Unchanged: 1, Remapped: 1}) {
		t.Errorf("counts = %+v", p.Profiles)
	}
	if len(p.Lossy) != 1 || !strings.Contains(p.Lossy[0], `"Orphan": its subscription is not here`) {
		t.Errorf("lossy = %v", p.Lossy)
	}
	p.Apply(st)
	byName := map[string]*store.RoutingProfile{}
	for _, pr := range st.RoutingProfiles {
		byName[pr.Name] = pr
	}
	if byName["Home"].ID == "mine" || byName["Work"].ID != "mine" {
		t.Error("id remap is wrong")
	}
	if byName["Panel"].Source != "imported" || byName["Panel"].SourceSubscriptionID != uuidS || byName["Panel"].Routing.SourceSubscriptionID != uuidS {
		t.Errorf("Panel = %+v", byName["Panel"])
	}
	if byName["Orphan"].Source != "user" || byName["Orphan"].SourceSubscriptionID != "" || byName["Orphan"].Routing.SourceSubscriptionID != "" {
		t.Errorf("Orphan = %+v", byName["Orphan"])
	}
	if byName["Fork"].ForkedFromProfileID != byName["Home"].ID {
		t.Errorf("Fork parent = %q, want Home's new id %q", byName["Fork"].ForkedFromProfileID, byName["Home"].ID)
	}
	if byName["Fork2"].ForkedFromProfileID != "mine" {
		t.Errorf("Fork2 parent = %q", byName["Fork2"].ForkedFromProfileID)
	}
	if byName["Fork3"].ForkedFromProfileID != "" {
		t.Errorf("Fork3 parent = %q, want cleared", byName["Fork3"].ForkedFromProfileID)
	}
}

// An imported profile for a subscription that already maintains one here
// becomes the user's own, so a subscription never has two.
func TestPlanProfileForSubscriptionAlreadyMaintained(t *testing.T) {
	st := store.NewState()
	st.Subscriptions = append(st.Subscriptions, &store.Subscription{ID: "mine", URL: "https://panel/sub", ServerIDs: []string{}})
	st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "p", Name: "Panel", Source: "imported", SourceSubscriptionID: "mine"})
	f := file(t, map[string]any{
		"subscriptions":   []any{wireSub(uuidS, "https://panel/sub")},
		"routingProfiles": []any{profileDoc(uuidP, "Panel v2", map[string]any{"source": "imported", "sourceSubscriptionId": uuidS})},
	})
	p := NewPlan(st, f, Options{}, at)
	if len(p.Lossy) != 1 || !strings.Contains(p.Lossy[0], "already maintains a profile here") {
		t.Errorf("lossy = %v", p.Lossy)
	}
	p.Apply(st)
	if st.RoutingProfiles[1].Source != "user" || st.RoutingProfiles[1].SourceSubscriptionID != "" {
		t.Errorf("profile = %+v", st.RoutingProfiles[1])
	}
	// A local fork parent that exists stays as it is.
	f2 := file(t, map[string]any{"routingProfiles": []any{profileDoc(uuidA, "Child", map[string]any{"forkedFromProfileId": "p"})}})
	p2 := NewPlan(st, f2, Options{}, at)
	p2.Apply(st)
	if st.RoutingProfiles[2].ForkedFromProfileID != "p" {
		t.Errorf("parent = %q", st.RoutingProfiles[2].ForkedFromProfileID)
	}
}

func TestPlanIdentity(t *testing.T) {
	fresh := store.NewState()
	p := NewPlan(fresh, file(t, map[string]any{"clientHwid": "HW-1"}), Options{}, at)
	if p.Identity != IdentityApplied {
		t.Errorf("fresh: %q", p.Identity)
	}
	p.Apply(fresh)
	if fresh.Identity.ClientHWID != "HW-1" || fresh.Identity.Source != "adopted" || fresh.Identity.EnrolledAt != at.Unix() {
		t.Errorf("identity = %+v", fresh.Identity)
	}
	taken := store.NewState()
	taken.Identity = store.Identity{ClientHWID: "HW-LOCAL", Source: "generated"}
	if p := NewPlan(taken, file(t, map[string]any{"clientHwid": "HW-1"}), Options{}, at); p.Identity != IdentityKept || p.Changes() {
		t.Errorf("taken: %q", p.Identity)
	}
	if p := NewPlan(taken, file(t, map[string]any{"clientHwid": "HW-LOCAL"}), Options{AdoptIdentity: true}, at); p.Identity != IdentityKept {
		t.Errorf("same id: %q", p.Identity)
	}
	p = NewPlan(taken, file(t, map[string]any{"clientHwid": "HW-1"}), Options{AdoptIdentity: true}, at)
	if p.Identity != IdentityAdopted || !p.Changes() {
		t.Errorf("adopt: %q", p.Identity)
	}
	p.Apply(taken)
	if taken.Identity.ClientHWID != "HW-1" || taken.Identity.Source != "adopted" {
		t.Errorf("identity = %+v", taken.Identity)
	}
	if p := NewPlan(taken, file(t, map[string]any{}), Options{AdoptIdentity: true}, at); p.Identity != IdentityAbsent || !p.Empty {
		t.Errorf("absent: %+v", p.Preview)
	}
}

func TestPlanSettings(t *testing.T) {
	st := store.NewState()
	st.Preferences.Theme = "dark"
	f := file(t, map[string]any{"settings": map[string]any{
		"theme": "light", "language": "ru", "preferredCore": "xray", "speedUnit": "bits", "showLatency": false,
		"keepServerOnSubscriptionDrop": false, "accent": "storm", "webrtcLeakMitigation": false, "clipboardWatch": true,
	}})
	// Without the option the preferences stay; the browser-only settings are
	// still carried as metadata.
	p := NewPlan(st, f, Options{}, at)
	if len(p.Settings) != 0 || len(p.Metadata) != 3 || !p.Changes() {
		t.Errorf("without option: %+v", p.Preview)
	}
	p.Apply(st)
	if st.Preferences.Theme != "dark" || st.ExchangeMetadata["accent"] != "storm" || st.ExchangeMetadata["webrtcLeakMitigation"] != false {
		t.Errorf("state = %+v %+v", st.Preferences, st.ExchangeMetadata)
	}
	// Carrying the same metadata again is not a change.
	if p := NewPlan(st, f, Options{}, at); p.Changes() {
		t.Errorf("metadata re-import counts as a change: %+v", p.Preview)
	}
	p = NewPlan(st, f, Options{IncludeSettings: true}, at)
	if len(p.Settings) != 6 {
		t.Errorf("settings = %v", p.Settings)
	}
	p.Apply(st)
	pr := st.Preferences
	if pr.Theme != "light" || pr.Language != "ru" || pr.PreferredCore != "xray" || pr.SpeedUnit != "bits" || pr.ShowLatency || pr.KeepServerOnSubscriptionDrop {
		t.Errorf("prefs = %+v", pr)
	}
	// Idempotent: the same file again changes nothing.
	if p := NewPlan(st, f, Options{IncludeSettings: true}, at); p.Changes() {
		t.Errorf("second import changes: %+v", p.Preview)
	}
	// system has no terminal equivalent; auto is the empty language.
	p = NewPlan(st, file(t, map[string]any{"settings": map[string]any{"theme": "system", "language": "auto"}}), Options{IncludeSettings: true}, at)
	if len(p.Lossy) != 1 || !strings.Contains(p.Lossy[0], `theme "system"`) || len(p.Settings) != 1 || !strings.Contains(p.Settings[0], "language: ru → auto") {
		t.Errorf("preview = %+v", p.Preview)
	}
}

func TestPlanInvalidAndEmpty(t *testing.T) {
	st := store.NewState()
	f := file(t, map[string]any{"servers": []any{"nope", map[string]any{"id": "x"}}, "subscriptions": []any{1}, "routingProfiles": []any{map[string]any{"id": "p"}}})
	p := NewPlan(st, f, Options{}, at)
	if !p.Empty || p.Changes() || p.Servers.Invalid != 2 || p.Subscriptions.Invalid != 1 || p.Profiles.Invalid != 1 || len(p.Invalid) != 4 {
		t.Errorf("preview = %+v", p.Preview)
	}
	p.Apply(st)
	if len(st.Servers) != 0 {
		t.Error("an invalid entry was stored")
	}
}

func TestProfilePlan(t *testing.T) {
	st := store.NewState()
	pf := &ProfileFile{Name: "", Routing: domain.Routing{ProxyDomains: []string{"a.example"}, SourceSubscriptionID: "s1"}}
	p := NewProfilePlan(st, pf, at)
	if p.Profiles != (Counts{Added: 1}) || p.AddedProfiles[0] != "Imported profile" {
		t.Errorf("preview = %+v", p.Preview)
	}
	p.Apply(st)
	pr := st.RoutingProfiles[0]
	if pr.Source != "user" || pr.Routing.SourceSubscriptionID != "" || pr.Routing.DirectDomains == nil || pr.CreatedAt != at.Unix() {
		t.Errorf("profile = %+v", pr)
	}
	// The same name again is unchanged.
	if p := NewProfilePlan(st, &ProfileFile{Name: "Imported profile"}, at); p.Profiles != (Counts{Unchanged: 1}) {
		t.Errorf("second = %+v", p.Profiles)
	}
}

// A duplicate within the file itself is one server, and the second's id maps
// to the first's.
func TestPlanDuplicateWithinFile(t *testing.T) {
	st := store.NewState()
	f := file(t, map[string]any{
		"servers":       []any{wireServer(uuidA, "same"), wireServer(uuidB, "same")},
		"subscriptions": []any{wireSub(uuidS, "https://p/sub", uuidA, uuidB)},
	})
	p := NewPlan(st, f, Options{}, at)
	if p.Servers != (Counts{Added: 1, Unchanged: 1}) {
		t.Errorf("servers = %+v", p.Servers)
	}
	p.Apply(st)
	if len(st.Subscriptions[0].ServerIDs) != 2 || st.Subscriptions[0].ServerIDs[1] != uuidA {
		t.Errorf("membership = %v", st.Subscriptions[0].ServerIDs)
	}
}
