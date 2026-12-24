package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

// profilesModel is the Routes screen with a few profiles and a fake service.
func profilesModel(svc Service) tea.Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithService(svc).WithProfiles([]app.ProfileSummary{
		{ID: "p1", Name: "default", Source: "user", Active: true, Rules: 2, Final: "proxy"},
		{ID: "p2", Name: "work", Source: "imported", Rules: 40},
	})
	m.screen = ScreenRoutes
	return tea.Model(m)
}

// Enter uses the focused profile, and uses it off again on the one already in
// use — the same toggle Enter has on the servers screen.
func TestProfileSelectAndClear(t *testing.T) {
	svc := &fakeService{}
	m := profilesModel(svc)
	// The cursor starts on the active profile, so Enter clears the selection.
	_, cmd := m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profCleared != 1 || svc.profSelected != "" {
		t.Errorf("enter on the active profile: cleared=%d selected=%q", svc.profCleared, svc.profSelected)
	}
	// On another profile it selects it.
	m, _ = m.Update(keyPress("j"))
	_, cmd = m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profSelected != "p2" {
		t.Errorf("enter selected %q, want p2", svc.profSelected)
	}
}

// a names a new profile, e renames the focused one, f copies it.
func TestProfileCreateRenameFork(t *testing.T) {
	svc := &fakeService{}
	m := profilesModel(svc)

	m, _ = m.Update(keyPress("a"))
	if !m.(Model).renaming || m.(Model).renameKind != renameNewProfile {
		t.Fatal("a did not open the new-profile field")
	}
	if !strings.Contains(m.(Model).render(), "New profile") {
		t.Errorf("new-profile overlay:\n%s", m.(Model).render())
	}
	m = typeKeys(m, "home")
	next, cmd := m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profCreated != "home" {
		t.Errorf("created %q, want home", svc.profCreated)
	}
	m, _ = next.Update(profileDoneMsg{})
	if m.(Model).renaming {
		t.Error("a successful create left the field open")
	}

	m, _ = m.Update(keyPress("e"))
	if m.(Model).renameKind != renameProfile || m.(Model).renameInput.value != "default" {
		t.Fatalf("e did not open the rename field on the focused profile: %q", m.(Model).renameInput.value)
	}
	m = typeKeys(m, "2")
	next, cmd = m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profRenamed != [2]string{"p1", "default2"} {
		t.Errorf("renamed %v", svc.profRenamed)
	}
	m, _ = next.Update(profileDoneMsg{})

	m, _ = m.Update(keyPress("f"))
	if m.(Model).renameKind != renameForkedFrom {
		t.Fatal("f did not open the fork field")
	}
	if got := m.(Model).renameInput.value; got != "default copy" {
		t.Errorf("fork suggestion %q", got)
	}
	_, cmd = m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profForked != [2]string{"p1", "default copy"} {
		t.Errorf("forked %v", svc.profForked)
	}
}

// A rejected name keeps the field open with what was typed (§5.7).
func TestProfileNameRejected(t *testing.T) {
	svc := &fakeService{profErr: errors.New("a profile by that name already exists")}
	m := profilesModel(svc)
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "work")
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	if !m.(Model).renaming || !m.(Model).renameErr {
		t.Fatalf("a rejected name closed the field: renaming=%v err=%v", m.(Model).renaming, m.(Model).renameErr)
	}
	if m.(Model).renameInput.value != "work" {
		t.Errorf("the typed name was lost: %q", m.(Model).renameInput.value)
	}
	if !strings.Contains(m.(Model).render(), "not accepted") {
		t.Errorf("no error shown:\n%s", m.(Model).render())
	}
	// An empty name never reaches the service.
	empty := profilesModel(&fakeService{})
	empty, _ = empty.Update(keyPress("a"))
	if _, cmd := empty.Update(keyPress("enter")); cmd != nil {
		t.Error("an empty name was sent")
	}
}

// d asks before removing a profile, and the question names what goes with it.
func TestProfileRemoveAsksFirst(t *testing.T) {
	svc := &fakeService{}
	m := profilesModel(svc)
	m, cmd := m.Update(keyPress("d"))
	if cmd != nil || m.(Model).confirm != confirmRemoveProfile {
		t.Fatalf("d removed without asking: %v", m.(Model).confirm)
	}
	out := m.(Model).render()
	if !strings.Contains(out, `"default"`) || !strings.Contains(out, "Its rules go with it") {
		t.Errorf("confirmation:\n%s", out)
	}
	// The safe answer is the default; only y removes.
	back, _ := m.Update(keyPress("enter"))
	if back.(Model).confirm != confirmNone || len(svc.profRemoved) != 0 {
		t.Error("enter removed the profile")
	}
	_, cmd = m.Update(keyPress("y"))
	runCmd(cmd)
	if len(svc.profRemoved) != 1 || svc.profRemoved[0] != "p1" {
		t.Errorf("removed %v", svc.profRemoved)
	}
}

// The panel shows the profile's rules, which the list has only a count for. They
// are fetched when the cursor lands somewhere new, not on every tick.
func TestProfileRulesInTheDetailPanel(t *testing.T) {
	svc := &fakeService{profDetail: app.ProfileDetail{
		ProxyDomains: []string{"example.net"},
		DirectGeoIP:  []string{"private"},
		BlockGeosite: []string{"ads"},
	}}
	m := profilesModel(svc)
	cmd := m.(Model).ensureProfileDetail()
	if cmd == nil {
		t.Fatal("the focused profile's rules were not asked for")
	}
	m, _ = m.Update(runCmd(cmd))
	if svc.profShown != "p1" {
		t.Errorf("asked for %q, want p1", svc.profShown)
	}
	out := m.(Model).render()
	for _, want := range []string{"through the server", "  example.net", "directly", "  geoip:private", "blocked", "  geosite:ads", "in use"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q:\n%s", want, out)
		}
	}
	// Asking again for the same profile is a no-op.
	if again := m.(Model).ensureProfileDetail(); again != nil {
		t.Error("the same profile was re-read")
	}
	// Moving the cursor asks for the new one.
	m, cmd = m.Update(keyPress("j"))
	if cmd == nil {
		t.Error("moving the cursor did not ask for the new profile's rules")
	}
	// A profile whose rules have not arrived says so rather than reading as one
	// with none.
	moved := m.(Model)
	if !strings.Contains(moved.render(), "reading the rules") {
		t.Errorf("no pending line:\n%s", moved.render())
	}
	// A read that fails leaves the previous answer alone rather than blanking.
	bad, _ := m.Update(profileDetailMsg{id: "p2", err: errors.New("nope")})
	if bad.(Model).profileDetailID != "p1" {
		t.Errorf("a failed read replaced the panel: %q", bad.(Model).profileDetailID)
	}
}

// Every profile action is a no-op with no service and with no row under the
// cursor, so the Routes screen is safe to press keys at before the first load.
func TestProfileActionsAreGuarded(t *testing.T) {
	bare := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 24)
	bare.screen = ScreenRoutes
	for _, key := range []string{"enter", "a", "e", "f", "d"} {
		next, cmd := tea.Model(bare).Update(keyPress(key))
		if cmd != nil {
			t.Errorf("%q acted with no profiles", key)
		}
		if next.(Model).confirm != confirmNone {
			t.Errorf("%q opened a confirmation with no profiles", key)
		}
	}
	if bare.ensureProfileDetail() != nil {
		t.Error("an empty list asked for a profile's rules")
	}
	if bare.removeProfileCmd("") != nil || bare.profileDetailCmd("p1") != nil {
		t.Error("a command was issued with no service")
	}
	if _, cmd := bare.selectFocusedProfile(); cmd != nil {
		t.Error("select acted with no service")
	}
	// With rows but no service the field opens and submitting does nothing.
	noSvc := bare.WithProfiles([]app.ProfileSummary{{ID: "p1", Name: "one"}})
	noSvc.screen = ScreenRoutes
	if _, cmd := noSvc.submitProfileName("x"); cmd != nil {
		t.Error("submit acted with no service")
	}
	// A kind that is not a profile name submits nothing.
	withSvc := noSvc.WithService(&fakeService{})
	withSvc.renameKind = renameLogPath
	if _, cmd := withSvc.submitProfileName("x"); cmd != nil {
		t.Error("a non-profile kind submitted a profile name")
	}
	if profileCmd(nil) != nil {
		t.Error("a nil profile call produced a command")
	}
	// The rules panel is empty for a profile that has none.
	empty := withSvc
	empty.profiles = []app.ProfileSummary{{ID: "p1", Name: "one"}}
	if got := empty.profileRules(); got != nil {
		t.Errorf("a profile with no rules listed %v", got)
	}
}

// s writes the focused profile to a file, i reads one back (§5.5).
func TestProfileExportImport(t *testing.T) {
	svc := &fakeService{}
	m := profilesModel(svc)
	m, _ = m.Update(keyPress("s"))
	if !m.(Model).renaming || m.(Model).renameKind != renameProfileOut {
		t.Fatalf("s did not open the export field: %v", m.(Model).renameKind)
	}
	// The suggested name is the profile's, reduced to what a file name holds.
	if got := m.(Model).renameInput.value; got != "noctis-profile-default.json" {
		t.Errorf("suggested file %q", got)
	}
	if !strings.Contains(m.(Model).render(), "Export profile") {
		t.Errorf("export overlay:\n%s", m.(Model).render())
	}
	m2, cmd := m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profWrote != [2]string{"p1", "noctis-profile-default.json"} {
		t.Errorf("exported %v", svc.profWrote)
	}
	done, _ := m2.Update(profileFileMsg{summary: "/tmp/x.json"})
	if done.(Model).flashErr || !strings.Contains(done.(Model).flash, "/tmp/x.json") {
		t.Errorf("export flash %q", done.(Model).flash)
	}

	// Import reads a path the reader types.
	m, _ = profilesModel(svc).Update(keyPress("i"))
	if m.(Model).renameKind != renameProfileIn {
		t.Fatalf("i did not open the import field: %v", m.(Model).renameKind)
	}
	m = typeKeys(m, "in.json")
	_, cmd = m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.profRead != "in.json" {
		t.Errorf("imported %q", svc.profRead)
	}
	// A file that cannot be read or written says so.
	fail, _ := m.Update(profileFileMsg{err: errors.New("permission denied")})
	if !fail.(Model).flashErr || !strings.Contains(fail.(Model).flash, "permission denied") {
		t.Errorf("failure flash %q", fail.(Model).flash)
	}
	// A name that reduces to nothing still suggests a usable file.
	if got := profileFileName("!!!"); got != "noctis-profile-profile.json" {
		t.Errorf("empty stem = %q", got)
	}
	if got := profileFileName("Work VPN.2"); got != "noctis-profile-work-vpn-2.json" {
		t.Errorf("reduced name = %q", got)
	}
	// With no profile under the cursor, s asks for nothing.
	bare := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 24).WithService(svc)
	bare.screen = ScreenRoutes
	if next, _ := bare.askExportProfile(); next.(Model).renaming {
		t.Error("export opened with no profile")
	}
	// The commands refuse an empty target.
	if bare.exportProfileCmd("", "x") != nil || bare.exportProfileCmd("p", "") != nil || bare.importProfileCmd("") != nil {
		t.Error("a profile file command ran with nothing to act on")
	}
}
