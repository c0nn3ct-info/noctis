package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func manyServers(n int) []app.ServerSummary {
	out := make([]app.ServerSummary, n)
	for i := range out {
		out[i] = app.ServerSummary{ID: fmt.Sprintf("id%04d", i), Name: fmt.Sprintf("srv-%02d", i), Protocol: "vless"}
	}
	return out
}

func navModel(rows, h int) tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	m := New(i18n.Default, prof).WithSize(60, h).WithServers(manyServers(rows))
	// These tests exercise the server list; focus the servers pane so up/down
	// move the server cursor rather than the subscription cursor.
	m.pane = paneServers
	return tea.Model(m)
}

// focusedRow returns the line carrying the cursor caret, trimmed from the caret
// on. The servers screen draws its right (server) pane after the left pane, so
// the caret is not at the start of the line; the first "> " marks it in every
// layout.
func focusedRow(out string) string {
	for _, ln := range strings.Split(out, "\n") {
		if i := strings.Index(ln, "> "); i >= 0 {
			return strings.TrimSpace(ln[i:])
		}
	}
	return ""
}

func TestCursorMoves(t *testing.T) {
	m := navModel(20, 24)
	// Starts on the first row.
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-00") {
		t.Errorf("initial cursor: %q", focusedRow(m.(Model).render()))
	}
	m, _ = m.Update(keyPress("j"))
	m, _ = m.Update(keyPress("down"))
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-02") {
		t.Errorf("after two downs: %q", focusedRow(m.(Model).render()))
	}
	m, _ = m.Update(keyPress("k"))
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-01") {
		t.Errorf("after up: %q", focusedRow(m.(Model).render()))
	}
}

func TestCursorClampsAtEnds(t *testing.T) {
	// An all-manual library has no subscription, so the list is flat with no
	// group header and the cursor indexes servers directly (§5.3).
	m := navModel(5, 24)
	// Up at the top stays at the top.
	m, _ = m.Update(keyPress("up"))
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-00") {
		t.Errorf("up at top: %q", focusedRow(m.(Model).render()))
	}
	// End jumps to the last; down past it stays.
	m, _ = m.Update(keyPress("end"))
	m, _ = m.Update(keyPress("down"))
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-04") {
		t.Errorf("end: %q", focusedRow(m.(Model).render()))
	}
	// Home returns to the first.
	m, _ = m.Update(keyPress("home"))
	if !strings.Contains(focusedRow(m.(Model).render()), "srv-00") {
		t.Errorf("home: %q", focusedRow(m.(Model).render()))
	}
}

func TestCursorScrollsLongList(t *testing.T) {
	// A short window over a long list: paging down scrolls it.
	m := navModel(50, 14) // visibleRows = 14 - 5 - 1 = 8
	out := m.(Model).render()
	if strings.Contains(out, "srv-40") {
		t.Fatalf("far row visible before scroll")
	}
	m, _ = m.Update(keyPress("end"))
	out = m.(Model).render()
	if !strings.Contains(out, "srv-49") || !strings.Contains(focusedRow(out), "srv-49") {
		t.Errorf("end did not scroll to the last row:\n%s", out)
	}
	// PgUp moves back up by a page.
	m, _ = m.Update(keyPress("pgup"))
	if strings.Contains(focusedRow(m.(Model).render()), "srv-49") {
		t.Errorf("pgup did not move the cursor")
	}
	// PgDown returns toward the end.
	m, _ = m.Update(keyPress("pgdown"))
	if r := focusedRow(m.(Model).render()); !strings.Contains(r, "srv-49") {
		t.Errorf("pgdown: %q", r)
	}
}

func TestNavigateEmptyAndOtherScreens(t *testing.T) {
	// No servers: navigation is a no-op, no panic.
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(60, 24))
	m, _ = m.Update(keyPress("down"))
	if m.(Model).cursor != 0 {
		t.Errorf("cursor moved on empty list")
	}
	// An unhandled key on the list is ignored.
	m = navModel(5, 24)
	before := m.(Model).cursor
	m, _ = m.Update(keyPress("z"))
	if m.(Model).cursor != before {
		t.Errorf("unrelated key moved the cursor")
	}
}

func TestCursorResetsOnScreenSwitchClamp(t *testing.T) {
	// Cursor deep in a long servers list; switching to a shorter list clamps it.
	m := navModel(50, 24)
	m, _ = m.Update(keyPress("end")) // cursor 49
	m = tea.Model(m.(Model).WithProfiles([]app.ProfileSummary{{Name: "only"}}))
	m, _ = m.Update(keyPress("2")) // Routes, one profile
	if c := m.(Model).cursor; c != 0 {
		t.Errorf("cursor not clamped on screen switch: %d", c)
	}
}

func TestNavigateTinyHeight(t *testing.T) {
	// Below the minimum height the frame is the replacement screen and the keys
	// it hides do not run (§5.9), so navigation is exercised directly: it must
	// still not divide by a zero page.
	m := navModel(10, 6).(Model)
	m = m.navigate(keyPress("pgdown"))
	m = m.navigate(keyPress("end"))
	if m.cursor != 9 {
		t.Errorf("cursor = %d, want 9", m.cursor)
	}
}

// The replacement screen executes nothing it does not show: only leaving and
// disconnecting act there (§5.9).
func TestTooSmallHidesTheKeysItHides(t *testing.T) {
	m := navModel(10, 6)
	before := m.(Model).screen
	m, _ = m.Update(keyPress("2"))
	if m.(Model).screen != before {
		t.Error("a screen digit acted on the replacement screen")
	}
	m, _ = m.Update(keyPress("a"))
	if m.(Model).adding {
		t.Error("add opened on the replacement screen")
	}
	if _, cmd := m.Update(keyPress("q")); cmd == nil {
		t.Error("q did not quit from the replacement screen")
	}
}

func TestNavigateNonListScreen(t *testing.T) {
	// Screen 3 (Traffic) has no list; navigation and the screen-switch clamp are
	// no-ops there.
	m := navModel(10, 24)
	m, _ = m.Update(keyPress("end")) // cursor 9 on servers
	m, _ = m.Update(keyPress("3"))   // Traffic: rowCount 0, cursor clamps to 0
	if m.(Model).cursor != 0 {
		t.Errorf("cursor not reset on a listless screen: %d", m.(Model).cursor)
	}
	m, _ = m.Update(keyPress("down"))
	if m.(Model).cursor != 0 {
		t.Errorf("navigation moved on a listless screen")
	}
}

func TestSettingsNarrow(t *testing.T) {
	m := screenModel(ScreenSettings).WithSize(60, 14).WithConfig([]app.ConfigEntry{
		{Group: "interface", Name: "aVeryLongSettingName", Value: "value", Help: "a help string that is quite long indeed"},
	})
	for i, ln := range strings.Split(m.render(), "\n") {
		if present.Width(ln) != 60 {
			t.Errorf("line %d width %d, want 60", i, present.Width(ln))
		}
	}
}

func settingsModel(svc Service) Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 22).WithService(svc).WithConfig([]app.ConfigEntry{
		{Group: "interface", Name: "theme", Value: "dark", Choices: []string{"dark", "light", "mono"}, Help: "theme"},
		{Group: "connection", Name: "socksPort", Value: "1080", Help: "port"}, // free-form: no choices
		{Group: "library", Name: "clipboard", Value: "false", Choices: []string{"true", "false"}, Help: "copy"},
	})
	m.screen = ScreenSettings
	return m
}

// The sidebar and the fields are two panes: tab and the arrows cross between
// them, up/down move within the focused one.
func TestSettingsPanes(t *testing.T) {
	m := tea.Model(settingsModel(&fakeService{}))
	if m.(Model).setPane != paneSections {
		t.Fatal("the form did not start in the sidebar")
	}
	// The sections come out in the registry's order, not the config's.
	secs := m.(Model).settingsSections()
	if len(secs) != 3 || secs[0].group != "connection" || secs[2].group != "interface" {
		t.Fatalf("sections %v", secs)
	}
	m, _ = m.Update(keyPress("j"))
	if m.(Model).setSection != 1 {
		t.Errorf("j did not move the sidebar: %d", m.(Model).setSection)
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.(Model).setPane != paneFields || m.(Model).setField != 0 {
		t.Fatalf("tab did not enter the fields: pane=%d field=%d", m.(Model).setPane, m.(Model).setField)
	}
	// Tab past the last field returns to the sidebar rather than sticking.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.(Model).setPane != paneSections {
		t.Errorf("tab past the last field stayed in the form")
	}
	// The arrows cross too.
	m, _ = m.Update(keyPress("l"))
	if m.(Model).setPane != paneFields {
		t.Error("right did not enter the fields")
	}
	m, _ = m.Update(keyPress("h"))
	if m.(Model).setPane != paneSections {
		t.Error("left did not return to the sidebar")
	}
}

// Space switches a toggle and steps a choice, into the draft — nothing reaches
// the store until ^s.
func TestSettingsDraftsAndSaves(t *testing.T) {
	svc := &fakeService{}
	m := tea.Model(settingsModel(svc))
	m, _ = m.Update(keyPress("j")) // library
	m, _ = m.Update(keyPress("l")) // clipboard
	m, _ = m.Update(keyPress(" "))
	mm := m.(Model)
	if !mm.settingsDirty() || mm.setEdits["clipboard"] != "true" {
		t.Fatalf("space did not draft the toggle: %v", mm.setEdits)
	}
	if len(svc.configSaved) != 0 {
		t.Errorf("a draft reached the store: %v", svc.configSaved)
	}
	if !strings.Contains(mm.render(), "unsaved changes") {
		t.Errorf("the form does not say it is dirty:\n%s", mm.render())
	}
	// Toggling back forgets the edit rather than reporting a change to nothing.
	back, _ := m.Update(keyPress(" "))
	if back.(Model).settingsDirty() {
		t.Errorf("an undone edit stayed dirty: %v", back.(Model).setEdits)
	}
	// ^s commits.
	m2, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("^s issued no save")
	}
	msg := runCmd(cmd)
	if len(svc.configSaved) != 1 || svc.configSaved[0] != [2]string{"clipboard", "true"} {
		t.Errorf("saved %v", svc.configSaved)
	}
	done, _ := m2.Update(msg)
	if done.(Model).settingsDirty() || !strings.Contains(done.(Model).flash, "saved") {
		t.Errorf("after save: dirty=%v flash=%q", done.(Model).settingsDirty(), done.(Model).flash)
	}
	// With nothing drafted ^s says so rather than writing.
	clean, cmd := tea.Model(settingsModel(svc)).Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd != nil || !strings.Contains(clean.(Model).flash, "Nothing to save") {
		t.Errorf("clean save: cmd=%v flash=%q", cmd != nil, clean.(Model).flash)
	}
}

// A free-form value is typed into, with a cursor; Esc throws the draft away.
func TestSettingsTextField(t *testing.T) {
	m := tea.Model(settingsModel(&fakeService{}))
	m, _ = m.Update(keyPress("l")) // connection / socksPort
	m, _ = m.Update(keyPress("enter"))
	if !m.(Model).setEditing || m.(Model).setInput.value != "1080" {
		t.Fatalf("enter did not open the field on its value: %q", m.(Model).setInput.value)
	}
	// While the field is open, single-key commands are characters (5.4).
	m, _ = m.Update(keyPress("q"))
	if m.(Model).quitting {
		t.Fatal("q quit from inside a text field")
	}
	if m.(Model).setInput.value != "1080q" {
		t.Errorf("typing went somewhere else: %q", m.(Model).setInput.value)
	}
	m, _ = m.Update(keyPress("backspace"))
	m, _ = m.Update(keyPress("1"))
	if m.(Model).setInput.value != "10801" {
		t.Errorf("edit: %q", m.(Model).setInput.value)
	}
	kept, _ := m.Update(keyPress("enter"))
	if kept.(Model).setEditing || kept.(Model).setEdits["socksPort"] != "10801" {
		t.Errorf("enter did not keep the draft: %v", kept.(Model).setEdits)
	}
	// Esc while editing drops what was typed.
	dropped, _ := m.Update(keyPress("esc"))
	if dropped.(Model).setEditing || dropped.(Model).settingsDirty() {
		t.Errorf("esc kept the edit: %v", dropped.(Model).setEdits)
	}
	// Esc with drafts held clears them before it does anything else.
	cleared, _ := tea.Model(kept.(Model)).Update(keyPress("esc"))
	if cleared.(Model).settingsDirty() {
		t.Errorf("esc did not drop the drafts: %v", cleared.(Model).setEdits)
	}
}

// A value the store refuses names itself, at its own field, and the rest of the
// drafts stay to be tried again.
func TestSettingsRejectedValue(t *testing.T) {
	svc := &fakeService{configErr: errors.New("must be a port from 0 to 65535")}
	m := tea.Model(settingsModel(svc))
	m, _ = m.Update(keyPress("l"))
	m, _ = m.Update(keyPress("enter"))
	m, _ = m.Update(keyPress("9"))
	m, _ = m.Update(keyPress("enter"))
	m, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m, _ = m.Update(runCmd(cmd))
	mm := m.(Model)
	if mm.setErrName != "socksPort" || !strings.Contains(mm.setErr, "0 to 65535") {
		t.Fatalf("the refusal was not recorded: %q %q", mm.setErrName, mm.setErr)
	}
	if !mm.settingsDirty() {
		t.Error("a refused save dropped the drafts")
	}
	if !strings.Contains(mm.render(), "0 to 65535") {
		t.Errorf("the reason is not at the field:\n%s", mm.render())
	}
}

// The form's navigation at its edges: shift+tab back to the sidebar, the
// arrows and jk on both panes, and a form with nothing in it.
func TestSettingsNavigationEdges(t *testing.T) {
	m := tea.Model(settingsModel(&fakeService{}))
	// Down the sidebar past the end stays on the last section.
	for i := 0; i < 5; i++ {
		m, _ = m.Update(keyPress("j"))
	}
	if got := m.(Model).setSection; got != 2 {
		t.Errorf("sidebar ran past its end: %d", got)
	}
	for i := 0; i < 5; i++ {
		m, _ = m.Update(keyPress("k"))
	}
	if got := m.(Model).setSection; got != 0 {
		t.Errorf("sidebar ran past its start: %d", got)
	}
	// In the fields, up and down clamp too.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	for i := 0; i < 5; i++ {
		m, _ = m.Update(keyPress("j"))
	}
	if got := m.(Model).setField; got != 0 {
		t.Errorf("connection has one field, cursor at %d", got)
	}
	m, _ = m.Update(keyPress("k"))
	if got := m.(Model).setField; got != 0 {
		t.Errorf("field ran past its start: %d", got)
	}
	// shift+tab from the first field returns to the sidebar.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.(Model).setPane != paneSections {
		t.Error("shift+tab did not return to the sidebar")
	}
	// A choice cycles with space and with Enter, which has nothing to type into.
	m, _ = m.Update(keyPress("j")) // library
	m, _ = m.Update(keyPress("j")) // interface: theme, a choice
	m, _ = m.Update(keyPress("l"))
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).setEdits["theme"] == "" || m.(Model).setEditing {
		t.Errorf("enter on a choice opened a text field: %v", m.(Model).setEdits)
	}
	// The trailer counts the section's fields, and only from inside it.
	mm := m.(Model)
	if _, _, tr := mm.footerLayout(); tr != "1/1" {
		t.Errorf("field counter %q", tr)
	}
	mm.setPane = paneSections
	if _, _, tr := mm.footerLayout(); tr != "" {
		t.Errorf("the sidebar showed a field counter: %q", tr)
	}
	// A form with no settings at all says so and swallows nothing.
	bare := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 22)
	bare.screen = ScreenSettings
	if !strings.Contains(bare.render(), "No settings") {
		t.Errorf("empty form:\n%s", bare.render())
	}
	if _, _, handled := bare.settingsKey(keyPress("j")); handled {
		t.Error("an empty form claimed a key")
	}
	// Off the Settings screen the form claims nothing.
	other := settingsModel(&fakeService{})
	other.screen = ScreenServers
	if _, _, handled := other.settingsKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); handled {
		t.Error("the form claimed a key from another screen")
	}
	// A setting with no group of its own still shows, under "other".
	odd := settingsModel(&fakeService{})
	odd.config = append(odd.config, app.ConfigEntry{Name: "stray", Value: "1", Help: "no group"})
	secs := odd.settingsSections()
	if secs[len(secs)-1].group != "other" {
		t.Errorf("an ungrouped setting fell out of the form: %v", secs)
	}
}

// The form's guards: no fields under the cursor, a narrow frame, and the rich
// path's own empty state.
func TestSettingsFormGuards(t *testing.T) {
	m := settingsModel(&fakeService{})
	m.setPane, m.setSection, m.setField = paneFields, 0, 9 // past the end
	if e, ok := m.focusedSetting(); !ok || e.Name != "socksPort" {
		t.Errorf("a cursor past the end did not clamp: %+v %v", e, ok)
	}
	// With the section list emptied there is nothing to focus.
	m.config = nil
	if _, ok := m.focusedSetting(); ok {
		t.Error("an empty form focused something")
	}
	if _, _, handled := m.beginEdit(); !handled {
		t.Error("beginEdit did not claim the key")
	}
	if _, _, handled := m.cycleSetting(); !handled {
		t.Error("cycleSetting did not claim the key")
	}
	m.setEditing = true
	if next, _, _ := m.settingsEditKey(keyPress("enter")); next.(Model).setEditing {
		t.Error("enter with nothing focused left the field open")
	}
	// tab wraps from the last field back to the sidebar even with one field.
	one := settingsModel(&fakeService{})
	one.setPane, one.setField = paneFields, 0
	next, _, _ := one.settingsKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if next.(Model).setPane != paneSections {
		t.Error("tab from the only field did not return to the sidebar")
	}
	// shift+tab from a later field steps back rather than leaving.
	two := settingsModel(&fakeService{})
	two.setPane, two.setSection, two.setField = paneFields, 2, 0
	two.config = append(two.config, app.ConfigEntry{Group: "interface", Name: "glyphs", Value: "unicode", Help: "g"})
	two.setField = 1
	back, _, _ := two.settingsKey(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if back.(Model).setPane != paneFields || back.(Model).setField != 0 {
		t.Errorf("shift+tab: pane=%d field=%d", back.(Model).setPane, back.(Model).setField)
	}
	// A key the form does not want falls through to the rest of the keyboard.
	if _, _, handled := two.settingsKey(keyPress("?")); handled {
		t.Error("the form swallowed the help key")
	}
	// The rich path draws its own empty state.
	rich := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).WithSize(90, 22)
	rich.screen = ScreenSettings
	if !strings.Contains(xansi.Strip(rich.render()), "No settings") {
		t.Errorf("rich empty form:\n%s", xansi.Strip(rich.render()))
	}
	// A frame with barely any room still lays out rather than dividing by it.
	tiny := settingsModel(&fakeService{})
	tiny.width = minWidth
	for _, ln := range strings.Split(tiny.render(), "\n") {
		if present.Width(ln) != minWidth {
			t.Errorf("narrow form line width %d: %q", present.Width(ln), ln)
		}
	}
}
