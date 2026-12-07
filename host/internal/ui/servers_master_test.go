package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func TestClampHelper(t *testing.T) {
	if clamp(-1, 0, 5) != 0 || clamp(9, 0, 5) != 5 || clamp(3, 0, 5) != 3 {
		t.Error("clamp bounds wrong")
	}
}

func TestWindowAround(t *testing.T) {
	cases := []struct {
		cursor, total, page int
		wantStart, wantEnd  int
	}{
		{0, 0, 0, 0, 0},  // page floors to 1, empty total
		{1, 10, 3, 0, 3}, // cursor within the first page
		{4, 10, 3, 2, 5}, // cursor scrolls the window down
		{0, 2, 5, 0, 2},  // page taller than the list
	}
	for _, c := range cases {
		s, e := windowAround(c.cursor, c.total, c.page)
		if s != c.wantStart || e != c.wantEnd {
			t.Errorf("windowAround(%d,%d,%d) = %d,%d, want %d,%d", c.cursor, c.total, c.page, s, e, c.wantStart, c.wantEnd)
		}
	}
}

func TestShortTransport(t *testing.T) {
	for in, want := range map[string]string{"": dash, "httpupgrade": "httpup", "splithttp": "split", "ws": "ws", "grpc": "grpc"} {
		if got := shortTransport(in); got != want {
			t.Errorf("shortTransport(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClampSubCursor(t *testing.T) {
	m := groupedModel()
	m.subCursor = 99
	m.clampSubCursor()
	if m.subCursor != 2 { // three subscriptions: last index is 2
		t.Errorf("clampSubCursor high = %d, want 2", m.subCursor)
	}
	m.subCursor = -3
	m.clampSubCursor()
	if m.subCursor != 0 {
		t.Errorf("clampSubCursor low = %d, want 0", m.subCursor)
	}
	empty := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 20)
	empty.subCursor = 5
	empty.clampSubCursor()
	if empty.subCursor != 0 {
		t.Errorf("clampSubCursor empty = %d, want 0", empty.subCursor)
	}
}

func TestSubsPaneWidthCaps(t *testing.T) {
	long := []app.ServerSummary{{ID: "1", Name: "a", SubscriptionID: "s1", Subscription: strings.Repeat("x", 40)}}
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(200, 20).WithServers(long)
	subs := m.subscriptions()
	if w := m.subsPaneWidth(subs, 200); w != 32 {
		t.Errorf("wide subsPaneWidth = %d, want capped 32", w)
	}
	// A narrow overall width floors the pane so the table keeps its room.
	if w := m.subsPaneWidth(subs, 40); w != 12 {
		t.Errorf("narrow subsPaneWidth = %d, want floored 12", w)
	}
}

// narrowServers is a single-subscription library on a terminal too small to
// split, so the servers screen is one full-width table.
func narrowServers() Model {
	return New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(60, 20).WithServers(groupedServers())
}

func TestSinglePaneNoDivider(t *testing.T) {
	m := narrowServers()
	if m.serversSplit() {
		t.Fatal("60-wide grouped library unexpectedly split")
	}
	out := m.render()
	if strings.Contains(out, " | ") {
		t.Errorf("single-pane servers drew a divider:\n%s", out)
	}
	// The first subscription's servers show.
	if !strings.Contains(out, "ams-1") {
		t.Errorf("single-pane table missing Alpha's servers:\n%s", out)
	}
}

func TestSinglePaneArrowsSwitchSubscription(t *testing.T) {
	m := tea.Model(narrowServers())
	// right steps to the next subscription (Beta); its servers replace Alpha's.
	m, _ = m.Update(keyPress("right"))
	r := m.(Model)
	if r.subCursor != 1 {
		t.Fatalf("right did not step the subscription: subCursor %d", r.subCursor)
	}
	if !strings.Contains(r.render(), "ber-1") || strings.Contains(r.render(), "ams-1") {
		t.Errorf("single-pane right did not swap the table:\n%s", r.render())
	}
	// down moves the server cursor (single-pane focus is always the servers).
	m, _ = m.Update(keyPress("left")) // back to Alpha (two servers)
	m, _ = m.Update(keyPress("down"))
	if m.(Model).cursor != 1 {
		t.Errorf("single-pane down did not move the server cursor: %d", m.(Model).cursor)
	}
}

func TestSinglePaneServerActionsWork(t *testing.T) {
	// In single-pane the servers are the only content, so e opens the editor even
	// though the pane focus was never explicitly moved.
	m := narrowServers().WithService(&fakeService{})
	mm, cmd := m.Update(keyPress("e"))
	if cmd == nil {
		t.Fatal("e asked for nothing in the single-pane layout")
	}
	mm, _ = mm.Update(runCmd(cmd))
	if !mm.(Model).editing {
		t.Error("e did not open the editor in the single-pane layout")
	}
}

func TestMouseClickRoutesRow(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true}).
		WithSize(80, 24).WithProfiles([]app.ProfileSummary{{Name: "a"}, {Name: "b"}, {Name: "c"}})
	m.screen = ScreenRoutes
	mm, _ := m.Update(click(5, 5)) // flat dataTop 3; y=5 is the third profile
	if mm.(Model).cursor != 2 {
		t.Errorf("routes row click: cursor %d, want 2", mm.(Model).cursor)
	}
}

func TestFlatSubsPaneCursorStyled(t *testing.T) {
	// Colour on, focus on the subscriptions pane: the focused subscription row is
	// wrapped in the selection style (styleServersFlatCursor's left branch).
	m := New(i18n.Default, present.Profile{Color: present.Color256, Glyphs: present.GlyphASCII, Theme: "dark"}).
		WithSize(90, 20).WithServers(groupedServers())
	m.pane = paneSubs
	m.subCursor = 1
	if !strings.Contains(m.render(), "\x1b[") {
		t.Error("subscriptions-pane focus emitted no styling")
	}
}

func TestRichSubsPaneFocus(t *testing.T) {
	m := New(i18n.Default, richProfile()).WithSize(100, 16).WithServers(groupedServers())
	m.pane = paneSubs // the focused subscription row highlights on the left
	out := stripped(m)
	if !strings.Contains(out, "Alpha") || !strings.Contains(out, "Beta") {
		t.Errorf("rich subscriptions pane:\n%s", out)
	}
}

func TestSubCellNarrow(t *testing.T) {
	// A pinched inner width floors the name column rather than going negative.
	got := (Model{cat: i18n.Default}).subCell(subEntry{name: "verylongname", count: 7}, 4)
	if present.Width(got) == 0 {
		t.Error("subCell produced an empty cell")
	}
}

func TestSubscriptionNameFallsBackToID(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(90, 20).WithServers([]app.ServerSummary{
		{ID: "1", Name: "a", SubscriptionID: "sub-xyz", Subscription: ""},
	})
	subs := m.subscriptions()
	if len(subs) != 1 || subs[0].name != "sub-xyz" {
		t.Errorf("subscription name fallback = %+v, want sub-xyz", subs)
	}
}

func TestServersMouseClickEmptyAndRich(t *testing.T) {
	// No servers: a click is a no-op, no panic.
	empty := New(i18n.Default, present.Profile{Glyphs: present.GlyphASCII, Mouse: true}).WithSize(80, 24)
	if empty.serversMouseClick(5, 5).cursor != 0 {
		t.Error("click on an empty servers screen moved the cursor")
	}
	// Rich left-pane click selects a subscription (exercises the border offset).
	rich := New(i18n.Default, richProfile()).WithSize(100, 24).WithService(&fakeService{}).WithServers(groupedServers())
	rich.pane = paneServers
	r := rich.serversMouseClick(5, 5) // rich dataTop 4; y=5 is the second subscription
	if r.pane != paneSubs || r.subCursor != 1 {
		t.Errorf("rich subscription click: pane %v subCursor %d, want subs/1", r.pane, r.subCursor)
	}
}

// manySubs is a library with n subscriptions, one server each, so the left pane
// has enough rows to page through.
func manySubs(n int) []app.ServerSummary {
	out := make([]app.ServerSummary, n)
	for i := range out {
		id := "s" + itoaRich(i)
		out[i] = app.ServerSummary{ID: "srv" + itoaRich(i), Name: "n" + itoaRich(i), Protocol: "vless", SubscriptionID: id, Subscription: "sub" + itoaRich(i)}
	}
	return out
}

func TestSubsPaneJumpKeys(t *testing.T) {
	m := tea.Model(func() Model {
		mm := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
			WithSize(90, 24).WithServers(manySubs(20))
		mm.pane = paneSubs
		return mm
	}())
	m, _ = m.Update(keyPress("end"))
	if m.(Model).subCursor != 19 {
		t.Fatalf("end: subCursor %d, want 19", m.(Model).subCursor)
	}
	m, _ = m.Update(keyPress("home"))
	if m.(Model).subCursor != 0 {
		t.Fatalf("home: subCursor %d, want 0", m.(Model).subCursor)
	}
	m, _ = m.Update(keyPress("pgdown"))
	if m.(Model).subCursor == 0 {
		t.Error("pgdown did not move the subscription cursor")
	}
	m, _ = m.Update(keyPress("pgup"))
	if m.(Model).subCursor != 0 {
		t.Errorf("pgup: subCursor %d, want 0", m.(Model).subCursor)
	}
	// A key the pane does not handle is ignored.
	before := m.(Model).subCursor
	m, _ = m.Update(keyPress("z"))
	if m.(Model).subCursor != before {
		t.Error("an unrelated key moved the subscription cursor")
	}
}

func TestServersPaneJumpKeys(t *testing.T) {
	m := tea.Model(func() Model {
		mm := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
			WithSize(90, 24).WithServers(manyServers(30)) // one Manual bucket, 30 servers
		mm.pane = paneServers
		return mm
	}())
	m, _ = m.Update(keyPress("end"))
	if m.(Model).cursor != 29 {
		t.Fatalf("end: cursor %d, want 29", m.(Model).cursor)
	}
	m, _ = m.Update(keyPress("pgup"))
	if m.(Model).cursor == 29 {
		t.Error("pgup did not move the server cursor")
	}
	m, _ = m.Update(keyPress("home"))
	m, _ = m.Update(keyPress("pgdown"))
	if m.(Model).cursor == 0 {
		t.Error("pgdown did not move the server cursor")
	}
}

func TestRoutesJumpKeys(t *testing.T) {
	profiles := make([]app.ProfileSummary, 20)
	for i := range profiles {
		profiles[i] = app.ProfileSummary{Name: "p" + itoaRich(i)}
	}
	m := tea.Model(screenModel(ScreenRoutes).WithProfiles(profiles).WithSize(90, 24))
	m, _ = m.Update(keyPress("end"))
	if m.(Model).cursor != 19 {
		t.Fatalf("routes end: cursor %d, want 19", m.(Model).cursor)
	}
	m, _ = m.Update(keyPress("pgup"))
	if m.(Model).cursor == 19 {
		t.Error("routes pgup did not move")
	}
	m, _ = m.Update(keyPress("home"))
	m, _ = m.Update(keyPress("pgdown"))
	if m.(Model).cursor == 0 {
		t.Error("routes pgdown did not move")
	}
}

func TestMouseWheelServersSubsPane(t *testing.T) {
	m := groupedModel()
	m.pane = paneSubs
	mm, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if mm.(Model).subCursor == 0 {
		// three subs, step 3 -> clamps to last
		t.Errorf("wheel down did not move the subscription cursor: %d", mm.(Model).subCursor)
	}
	mm, _ = mm.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if mm.(Model).subCursor != 0 {
		t.Errorf("wheel up did not return the subscription cursor: %d", mm.(Model).subCursor)
	}
}
