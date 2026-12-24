package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func screenModel(screen Screen) Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII, Theme: "dark"}
	m := New(i18n.Default, prof).WithSize(90, 20)
	m.screen = screen
	return m
}

func TestRoutesScreen(t *testing.T) {
	m := screenModel(ScreenRoutes).WithProfiles([]app.ProfileSummary{
		{ID: "p1", Name: "Work", Source: "user", Rules: 3, Active: true},
		{ID: "p2", Name: "Home", Source: "imported", Rules: 0},
	})
	out := m.render()
	if !strings.Contains(out, "[2 Routes]") || !strings.Contains(out, "Work") || !strings.Contains(out, "subscription") {
		t.Errorf("routes:\n%s", out)
	}
	// Empty profiles show the guidance line.
	if e := screenModel(ScreenRoutes).render(); !strings.Contains(e, "No routing profiles") {
		t.Errorf("empty routes:\n%s", e)
	}
}

func TestTunnelsScreen(t *testing.T) {
	m := screenModel(ScreenTunnels).WithSessions([]Session{
		{ID: "abcdef1234", Surface: "system", Core: "sing-box", Mode: 2, Lifecycle: "active", Alive: true},
		{ID: "99887766aa", Surface: "run", Core: "xray", Mode: 1, Lifecycle: "stopping", Alive: false},
	})
	out := m.render()
	if !strings.Contains(out, "[5 Tunnels]") || !strings.Contains(out, "System proxy") || !strings.Contains(out, "active") {
		t.Errorf("tunnels:\n%s", out)
	}
	if !strings.Contains(out, "not running") {
		t.Errorf("dead session not marked stale:\n%s", out)
	}
	if e := screenModel(ScreenTunnels).render(); !strings.Contains(e, "Nothing is connected") {
		t.Errorf("empty tunnels:\n%s", e)
	}
}

func TestSettingsScreen(t *testing.T) {
	m := screenModel(ScreenSettings).WithConfig([]app.ConfigEntry{
		{Group: "interface", Name: "theme", Value: "dark", Help: "interface theme"},
		{Group: "interface", Name: "speedUnit", Value: "bytes", Help: "throughput unit"},
	})
	m.setPane = paneFields
	out := m.render()
	// The form shows its section, its fields, and the help for the focused one.
	for _, want := range []string{"[6 Settings]", "INTERFACE", "Theme", "Speed unit", "asks for the background colour", "noctis config name: theme"} {
		if !strings.Contains(out, want) {
			t.Errorf("settings missing %q:\n%s", want, out)
		}
	}
	// The help of a field that is not focused stays out of the way.
	if strings.Contains(out, "How speeds are shown") {
		t.Errorf("an unfocused field showed its help:\n%s", out)
	}
	if e := screenModel(ScreenSettings).render(); !strings.Contains(e, "No settings") {
		t.Errorf("empty settings:\n%s", e)
	}
}

func TestScreensWidthStable(t *testing.T) {
	// Every screen fills exactly the width on every line.
	for _, s := range []Screen{ScreenRoutes, ScreenTunnels, ScreenSettings} {
		m := screenModel(s).
			WithProfiles([]app.ProfileSummary{{Name: "P", Source: "user"}}).
			WithSessions([]Session{{ID: "x", Surface: "run", Core: "c", Lifecycle: "active", Alive: true}}).
			WithConfig([]app.ConfigEntry{{Name: "n", Value: "v", Help: "h"}})
		for i, ln := range strings.Split(m.render(), "\n") {
			if present.Width(ln) != 90 {
				t.Errorf("screen %d line %d width %d", s, i, present.Width(ln))
			}
		}
	}
}

func TestShortID(t *testing.T) {
	if short("abcdefghij") != "abcdefgh" || short("ab") != "ab" {
		t.Error("short id")
	}
}

func TestRoutesCursorMoves(t *testing.T) {
	m := tea.Model(screenModel(ScreenRoutes).WithProfiles([]app.ProfileSummary{
		{ID: "p1", Name: "Work", Source: "user"},
		{ID: "p2", Name: "Home", Source: "user"},
	}))
	// The caret starts on the first profile.
	if !strings.HasPrefix(focusedRow(m.(Model).render()), ">") || !strings.Contains(focusedRow(m.(Model).render()), "Work") {
		t.Errorf("routes caret: %q", focusedRow(m.(Model).render()))
	}
	m, _ = m.Update(keyPress("down"))
	if !strings.Contains(focusedRow(m.(Model).render()), "Home") {
		t.Errorf("routes caret did not move: %q", focusedRow(m.(Model).render()))
	}
}

func TestTunnelsCursorMoves(t *testing.T) {
	m := tea.Model(screenModel(ScreenTunnels).WithSessions([]Session{
		{ID: "aaaa1111", Surface: "system", Core: "sing-box", Lifecycle: "active", Alive: true},
		{ID: "bbbb2222", Surface: "run", Core: "xray", Lifecycle: "idle", Alive: true},
	}))
	m, _ = m.Update(keyPress("down"))
	if !strings.Contains(focusedRow(m.(Model).render()), "bbbb2222") {
		t.Errorf("tunnels caret did not move: %q", focusedRow(m.(Model).render()))
	}
}

func TestFooterIsScreenSpecific(t *testing.T) {
	base := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 16)
	footer := func(m Model) string {
		lines := strings.Split(m.render(), "\n")
		return lines[len(lines)-1]
	}
	srv := base
	srv.screen = ScreenServers
	if !strings.Contains(footer(srv), "add") || !strings.Contains(footer(srv), "connect") {
		t.Errorf("servers footer: %q", footer(srv))
	}
	tun := base.WithSessions(goldenSessions)
	tun.screen = ScreenTunnels
	if !strings.Contains(footer(tun), "stop") || strings.Contains(footer(tun), "add") {
		t.Errorf("tunnels footer: %q", footer(tun))
	}
	set := base
	set.screen = ScreenSettings
	if !strings.Contains(footer(set), "help") || strings.Contains(footer(set), "ping") {
		t.Errorf("settings footer: %q", footer(set))
	}
}

// A screen with nothing on it says what to do about it, not just that it is
// empty: a title, then the key that fills it (aria2t's welcome panel).
func TestEmptyStatesNameTheWayOut(t *testing.T) {
	empty := func(s Screen) string {
		m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24)
		m.screen = s
		return m.render()
	}
	cases := []struct {
		screen Screen
		want   []string
	}{
		{ScreenServers, []string{"No servers yet", "a     Add servers", "The first time, noctis asks"}},
		{ScreenRoutes, []string{"No routing profiles yet", "Press a to create one"}},
		{ScreenTunnels, []string{"Nothing is connected", "whoever started them"}},
		{ScreenSettings, []string{"No settings to show"}},
	}
	for _, c := range cases {
		out := empty(c.screen)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("screen %d empty state missing %q:\n%s", c.screen, w, out)
			}
		}
	}
}

// A filter that matches nothing is a different state from a subscription with
// no servers, and it says which one the reader is looking at.
func TestEmptyFilterIsNotAnEmptyList(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 24).WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
	m.filter = "zzz"
	out := m.render()
	if !strings.Contains(out, `No server matches "zzz"`) || !strings.Contains(out, "Esc to clear") {
		t.Errorf("filter empty state:\n%s", out)
	}
	if strings.Contains(out, "No servers yet") {
		t.Errorf("a filtered list claimed to be empty:\n%s", out)
	}
	// The sentences wrap to the pane rather than being cut at its edge.
	narrow := m
	narrow.width = 60
	for _, ln := range strings.Split(narrow.render(), "\n") {
		if present.Width(ln) != 60 {
			t.Errorf("line width %d, want 60: %q", present.Width(ln), ln)
		}
	}
}

// A subscription with no servers is its own state: the list is not empty, this
// bucket is, and the way out is to refresh it or add one by hand.
func TestEmptyGroupIsNotAnEmptyLibrary(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless", SubscriptionID: "s1", Subscription: "acme"},
	})
	// Drop the only server from the snapshot but keep the subscription selected.
	m.servers = append(m.servers, app.ServerSummary{ID: "2", Name: "two", Protocol: "vless", SubscriptionID: "s2", Subscription: "beta"})
	m.servers = m.servers[:1]
	m.filter = "zzz" // the filter empties the bucket without emptying the library
	if !strings.Contains(m.render(), "No server matches") {
		t.Errorf("filtered bucket:\n%s", m.render())
	}
	m.filter = ""
	m.subCursor = 0
	m.servers = []app.ServerSummary{{ID: "3", Name: "three", Protocol: "vless", SubscriptionID: "s9", Subscription: "gamma"}}
	m.servers[0].Name = "three"
	// A bucket that exists but holds nothing after a refresh.
	m.servers = nil
	m.profiles = nil
	if !strings.Contains(m.render(), "No servers yet") {
		t.Errorf("empty library:\n%s", m.render())
	}
	// The group state itself, exercised directly: no filter, no servers under
	// the selected subscription.
	g := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 24)
	if got := g.emptyGroupState().title; got == "" {
		t.Error("the empty-group state has no title")
	}
	if !strings.Contains(strings.Join(g.emptyLines(80, g.emptyGroupState()), "\n"), "Press r to fetch it again") {
		t.Errorf("empty group: %v", g.emptyLines(80, g.emptyGroupState()))
	}
	// A very narrow pane still wraps rather than dividing by nothing.
	if got := g.emptyLines(4, g.emptyGroupState()); len(got) < 3 {
		t.Errorf("narrow empty state: %v", got)
	}
}

// The line under the routing choice says where the rest goes, and that is the
// profile's to decide.
func TestRoutesSaysWhereTheRestGoes(t *testing.T) {
	for final, want := range map[string]string{"direct": "other sites go direct.", "proxy": "other sites go through the server."} {
		m := screenModel(ScreenRoutes).WithRouting("rules").
			WithProfiles([]app.ProfileSummary{{ID: "p1", Name: "work", Active: true, Rules: 2, Final: final}})
		if out := m.render(); !strings.Contains(out, `The rules of "work" decide; `+want) {
			t.Errorf("final %s:\n%s", final, out)
		}
	}
}
