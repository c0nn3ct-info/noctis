package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
)

func TestProfilesEmpty(t *testing.T) {
	a := testApp(t)
	list, err := a.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("got %d profiles, want 0", len(list))
	}
}

func TestCreateSelectClear(t *testing.T) {
	a := testApp(t)
	a.Now = func() time.Time { return time.Unix(1700000000, 0) }
	p, err := a.CreateProfile("Work")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if p.Name != "Work" || p.Source != "user" || p.Active {
		t.Errorf("got %+v", p)
	}
	// Selecting it makes it active and puts routing into rules mode.
	if _, err := a.SelectProfile("Work"); err != nil {
		t.Fatalf("select: %v", err)
	}
	list, _ := a.ListProfiles()
	if len(list) != 1 || !list[0].Active {
		t.Fatalf("not active after select: %+v", list)
	}
	st, _ := a.Store.Read()
	if st.Routing.Mode != domain.RoutingRules || st.Routing.ActiveProfileID != p.ID {
		t.Errorf("routing = %+v", st.Routing)
	}
	// Clearing returns to the earlier (non-rules) mode.
	if err := a.ClearProfile(); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if st.Routing.Mode == domain.RoutingRules || st.Routing.ActiveProfileID != "" {
		t.Errorf("not cleared: %+v", st.Routing)
	}
}

func TestCreateDuplicateAndEmptyName(t *testing.T) {
	a := testApp(t)
	if _, err := a.CreateProfile("Work"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateProfile("work"); !errors.Is(err, ErrDuplicateName) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := a.CreateProfile("   "); !errors.Is(err, ErrEmptyName) {
		t.Errorf("empty: %v", err)
	}
}

func TestForkDeepCopies(t *testing.T) {
	a := testApp(t)
	src, _ := a.CreateProfile("Base")
	// Give the source a rule so a copy has something to diverge from.
	_, err := a.Store.Update(0, func(st *store.State) error {
		p := st.RoutingProfileByID(src.ID)
		p.Routing.ProxyDomains = []string{"example.com"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fork, err := a.ForkProfile("Base", "")
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	if fork.Name != "Base copy" || fork.ForkedFrom != src.ID {
		t.Errorf("got %+v", fork)
	}
	// Editing the fork must not reach the source.
	_, err = a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfileByID(fork.ID).Routing.ProxyDomains = append(st.RoutingProfileByID(fork.ID).Routing.ProxyDomains, "two.example")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := a.ShowProfile(src.ID)
	if len(base.ProxyDomains) != 1 {
		t.Errorf("source mutated through fork: %+v", base.ProxyDomains)
	}
	// A second fork gets a numbered copy name.
	f2, _ := a.ForkProfile("Base", "")
	if f2.Name != "Base copy 2" {
		t.Errorf("second fork name = %q", f2.Name)
	}
}

func TestForkExplicitNameCollision(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("Base")
	a.CreateProfile("Taken")
	if _, err := a.ForkProfile("Base", "Taken"); !errors.Is(err, ErrDuplicateName) {
		t.Errorf("fork collision: %v", err)
	}
}

func TestResolveAmbiguousAndMissing(t *testing.T) {
	a := testApp(t)
	if _, err := a.ShowProfile("ghost"); !errors.Is(err, ErrNoProfile) {
		t.Errorf("missing: %v", err)
	}
	// Plant profiles with controlled ids and names so both ambiguous branches
	// fire: the public API's uniqueName would otherwise prevent duplicates.
	_, err := a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfiles = []*store.RoutingProfile{
			{ID: "aaaa1111", Name: "Same", Source: "user", Routing: *domain.NewRouting()},
			{ID: "aaaa2222", Name: "Same", Source: "user", Routing: *domain.NewRouting()},
			{ID: "bbbb3333", Name: "Unique", Source: "user", Routing: *domain.NewRouting()},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A shared id prefix is ambiguous.
	if _, err := a.ShowProfile("aaaa"); !errors.Is(err, ErrAmbiguousProfile) {
		t.Errorf("prefix: %v", err)
	}
	// A shared name is ambiguous.
	if _, err := a.ShowProfile("Same"); !errors.Is(err, ErrAmbiguousProfile) {
		t.Errorf("name: %v", err)
	}
	// A full id still resolves past the ambiguity.
	if _, err := a.ShowProfile("aaaa1111"); err != nil {
		t.Errorf("full id: %v", err)
	}
	// A unique prefix resolves.
	if _, err := a.ShowProfile("bbbb"); err != nil {
		t.Errorf("unique prefix: %v", err)
	}
}

func TestRemoveClearsActive(t *testing.T) {
	a := testApp(t)
	p, _ := a.CreateProfile("Gone")
	a.SelectProfile("Gone")
	removed, err := a.RemoveProfiles([]string{"Gone"})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(removed) != 1 || removed[0].ID != p.ID {
		t.Errorf("removed = %+v", removed)
	}
	st, _ := a.Store.Read()
	if st.Routing.ActiveProfileID != "" || st.Routing.Mode == domain.RoutingRules {
		t.Errorf("active not cleared: %+v", st.Routing)
	}
	if len(st.RoutingProfiles) != 0 {
		t.Errorf("profile not removed")
	}
}

func TestRemoveAllOrNothing(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("Keep")
	// One good ref, one bad: nothing is removed.
	if _, err := a.RemoveProfiles([]string{"Keep", "ghost"}); !errors.Is(err, ErrNoProfile) {
		t.Errorf("err = %v", err)
	}
	list, _ := a.ListProfiles()
	if len(list) != 1 {
		t.Errorf("a profile was removed despite a bad ref: %d left", len(list))
	}
}

func TestShowProfileDetail(t *testing.T) {
	a := testApp(t)
	src, _ := a.CreateProfile("Detailed")
	_, err := a.Store.Update(0, func(st *store.State) error {
		p := st.RoutingProfileByID(src.ID)
		p.Routing.ProxyDomains = []string{"a.example", "b.example"}
		p.Routing.DirectGeoIP = []string{"private"}
		// The extension's editor writes this into every profile; it is not what
		// the traffic does, so it is not what is reported.
		p.Routing.Final = "proxy"
		p.Routing.RuleOrder = domain.ParseRuleOrder("proxy-direct-block")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.ShowProfile("Detailed")
	if err != nil {
		t.Fatal(err)
	}
	if d.Rules != 3 || d.Final != "direct" || len(d.ProxyDomains) != 2 || len(d.DirectGeoIP) != 1 {
		t.Errorf("detail = %+v", d)
	}
}

func TestSummarizeSubscriptionName(t *testing.T) {
	a := testApp(t)
	_, err := a.Store.Update(0, func(st *store.State) error {
		st.Subscriptions = []*store.Subscription{{ID: "sub1", Name: "Home"}}
		st.RoutingProfiles = []*store.RoutingProfile{
			{ID: "p-linked", Name: "Linked", Source: "imported", SourceSubscriptionID: "sub1", Routing: *domain.NewRouting()},
			{ID: "p-orphan", Name: "Orphan", Source: "imported", SourceSubscriptionID: "gone", Routing: *domain.NewRouting()},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A profile a subscription brought carries that subscription's name.
	linked, err := a.ShowProfile("Linked")
	if err != nil {
		t.Fatal(err)
	}
	if linked.Subscription != "Home" {
		t.Errorf("subscription = %q, want Home", linked.Subscription)
	}
	// A dangling link resolves to no name, not a crash.
	orphan, err := a.ShowProfile("Orphan")
	if err != nil {
		t.Fatal(err)
	}
	if orphan.Subscription != "" {
		t.Errorf("orphan subscription = %q, want empty", orphan.Subscription)
	}
}

func TestRemoveDeduplicatesRefs(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("Once")
	// The same profile named twice is removed once, not reported twice.
	removed, err := a.RemoveProfiles([]string{"Once", "Once"})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 {
		t.Errorf("removed %d, want 1", len(removed))
	}
	list, _ := a.ListProfiles()
	if len(list) != 0 {
		t.Errorf("%d profiles left", len(list))
	}
}

func strptr(s string) *string { return &s }

func TestEditProfileRulesAndScalars(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("P")
	d, err := a.EditProfile("P", EditProfileInput{
		Name:  strptr("Renamed"),
		Final: strptr("proxy"),
		Order: strptr("proxy-direct-block"),
		Rules: []RuleEdit{
			{Bucket: "proxy", Kind: "domain", Value: "a.example"},
			{Bucket: "proxy", Kind: "domain", Value: "A.EXAMPLE"}, // dedup, case-insensitive
			{Bucket: "direct", Kind: "geosite", Value: "cn"},
			{Bucket: "block", Kind: "geoip", Value: "malware"},
		},
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if d.Name != "Renamed" || d.Final != "proxy" || d.RuleOrder != "proxy-direct-block" {
		t.Errorf("scalars = %+v", d)
	}
	if len(d.ProxyDomains) != 1 || len(d.DirectGeosite) != 1 || len(d.BlockGeoIP) != 1 {
		t.Errorf("rules = %+v", d)
	}
	// Remove is case-insensitive.
	d, err = a.EditProfile("Renamed", EditProfileInput{Rules: []RuleEdit{{Bucket: "proxy", Kind: "domain", Value: "a.EXAMPLE", Remove: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.ProxyDomains) != 0 {
		t.Errorf("not removed: %+v", d.ProxyDomains)
	}
}

func TestEditProfileClearOrder(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("P")
	a.EditProfile("P", EditProfileInput{Order: strptr("proxy-direct-block")})
	d, err := a.EditProfile("P", EditProfileInput{Order: strptr("")})
	if err != nil {
		t.Fatal(err)
	}
	if d.RuleOrder != "" {
		t.Errorf("order not cleared: %q", d.RuleOrder)
	}
}

func TestEditProfileRejections(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("P")
	a.CreateProfile("Taken")
	cases := []struct {
		in   EditProfileInput
		want error
	}{
		{EditProfileInput{}, ErrNothingToDo},
		{EditProfileInput{Name: strptr("Taken")}, ErrDuplicateName},
		{EditProfileInput{Name: strptr("  ")}, ErrEmptyName},
		{EditProfileInput{Final: strptr("maybe")}, ErrBadFinal},
		{EditProfileInput{Order: strptr("nonsense")}, ErrBadOrder},
		{EditProfileInput{Rules: []RuleEdit{{Bucket: "sideways", Kind: "domain", Value: "x"}}}, ErrBadBucket},
		{EditProfileInput{Rules: []RuleEdit{{Bucket: "proxy", Kind: "regex", Value: "x"}}}, ErrBadKind},
		{EditProfileInput{Rules: []RuleEdit{{Bucket: "proxy", Kind: "domain", Value: ""}}}, ErrEmptyRule},
	}
	for _, c := range cases {
		if _, err := a.EditProfile("P", c.in); !errors.Is(err, c.want) {
			t.Errorf("in %+v: err = %v, want %v", c.in, err, c.want)
		}
	}
	// A rejected edit wrote nothing: the profile is still named P with no rules.
	d, _ := a.ShowProfile("P")
	if d.Name != "P" || d.Rules != 0 || d.Final != "direct" {
		t.Errorf("a rejected edit leaked: %+v", d)
	}
}

func TestEditMissingProfile(t *testing.T) {
	a := testApp(t)
	if _, err := a.EditProfile("ghost", EditProfileInput{Final: strptr("proxy")}); !errors.Is(err, ErrNoProfile) {
		t.Errorf("err = %v", err)
	}
}

func TestExportImportProfileRoundTrip(t *testing.T) {
	a := testApp(t)
	a.CreateProfile("Work")
	if _, err := a.EditProfile("Work", EditProfileInput{
		Final: strptr("proxy"),
		Rules: []RuleEdit{{Bucket: "proxy", Kind: "geosite", Value: "google"}},
	}); err != nil {
		t.Fatal(err)
	}
	data, name, err := a.ExportProfile("Work")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if name != "Work" || len(data) == 0 {
		t.Errorf("export = %q, %d bytes", name, len(data))
	}
	// Import into a fresh installation.
	b := testApp(t)
	res, err := b.ImportProfile(data, false)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if res.Kind != "profile" || !res.Applied {
		t.Errorf("result = %+v", res)
	}
	list, _ := b.ListProfiles()
	if len(list) != 1 || list[0].Name != "Work" || list[0].Rules != 1 {
		t.Errorf("imported = %+v", list)
	}
	// A second import previews as already-here, writing nothing.
	res2, err := b.ImportProfile(data, true)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Applied {
		t.Error("preview applied")
	}
}

func TestImportProfileRejectsBackupFile(t *testing.T) {
	a := testApp(t)
	backupData, err := a.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportProfile(backupData, false); !errors.Is(err, ErrNotAProfileFile) {
		t.Errorf("err = %v, want ErrNotAProfileFile", err)
	}
}

func TestExportProfileMissing(t *testing.T) {
	a := testApp(t)
	if _, _, err := a.ExportProfile("ghost"); !errors.Is(err, ErrNoProfile) {
		t.Errorf("err = %v", err)
	}
}

func TestWriteProfileToFile(t *testing.T) {
	a := testApp(t)
	a.Now = func() time.Time { return time.Unix(1756728000, 0) } // a fixed day
	a.CreateProfile("Work")
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	got, err := a.WriteProfile("Work", path, false)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if got != path {
		t.Errorf("path = %q", got)
	}
	// Refusing to overwrite without force.
	if _, err := a.WriteProfile("Work", path, false); !errors.Is(err, ErrExists) {
		t.Errorf("overwrite guard: %v", err)
	}
	// Force overwrites.
	if _, err := a.WriteProfile("Work", path, true); err != nil {
		t.Errorf("force: %v", err)
	}
}

func TestWriteProfileDefaultName(t *testing.T) {
	a := testApp(t)
	a.Now = func() time.Time { return time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC) }
	a.CreateProfile("Work")
	dir := t.TempDir()
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	got, err := a.WriteProfile("Work", "", false)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if filepath.Base(got) != "noctis-profile-work-2026-09-01.json" {
		t.Errorf("default name = %q", filepath.Base(got))
	}
}
