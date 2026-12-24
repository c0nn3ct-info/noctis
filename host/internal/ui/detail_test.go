package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func detailServers() []app.ServerSummary {
	return []app.ServerSummary{
		{ID: "1", Name: "nl-ams-1", Protocol: "vless", Host: "nl.example", Port: 443, Transport: "ws", Security: "tls", Cores: []string{"sing-box", "xray"}},
		{ID: "2", Name: "de-fra-2", Protocol: "shadowsocks", Host: "de.example", Port: 8388, Unsupported: []string{"no core"}},
	}
}

func wideModel() tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(100, 20).WithServers(detailServers()))
}

func TestMasterDetailShownWhenWide(t *testing.T) {
	m := wideModel()
	out := m.(Model).render()
	// The two panes are separated on the body lines.
	if !strings.Contains(out, " | ") {
		t.Errorf("no split separator:\n%s", out)
	}
	// The left pane names the subscriptions bucket; the right pane's table has the
	// transport column and its values.
	if !strings.Contains(out, "SUBSCRIPTIONS") || !strings.Contains(out, "TRANSPORT") || !strings.Contains(out, "ws") {
		t.Errorf("master-detail fields missing:\n%s", out)
	}
	// Every line is exactly the width.
	for i, ln := range strings.Split(out, "\n") {
		if present.Width(ln) != 100 {
			t.Errorf("line %d width %d, want 100", i, present.Width(ln))
		}
	}
}

func TestOverlayFollowsCursor(t *testing.T) {
	m := wideModel()
	// o opens the detail overlay on the focused server (the first).
	m, _ = m.Update(keyPress("o"))
	if !strings.Contains(m.(Model).render(), "nl.example:443") {
		t.Errorf("overlay did not show the first server's endpoint:\n%s", m.(Model).render())
	}
	m, _ = m.Update(keyPress("o")) // close
	m, _ = m.Update(keyPress("down"))
	m, _ = m.Update(keyPress("o"))
	out := m.(Model).render()
	if !strings.Contains(out, "de.example:8388") || !strings.Contains(out, "no core") {
		t.Errorf("overlay did not follow the cursor:\n%s", out)
	}
}

func TestNoDetailWhenNarrow(t *testing.T) {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	m := New(i18n.Default, prof).WithSize(60, 20).WithServers(detailServers())
	out := m.render()
	if strings.Contains(out, " | ") {
		t.Errorf("narrow terminal drew a detail panel:\n%s", out)
	}
}

func TestDetailShowsLatency(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 20).WithServers(detailServers())
	m.latency["1"] = app.PingResult{ID: "1", OK: true, LatencyMs: 21}
	if !strings.Contains(m.render(), "21 ms") {
		t.Errorf("panel did not show latency")
	}
}

func TestRightPaneEmptyWhenFilteredOut(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 20).WithServers(detailServers()))
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "zzz")
	out := m.(Model).render()
	if !strings.Contains(out, "matches") { // "No server matches «zzz»."
		t.Errorf("filtered-out right pane:\n%s", out)
	}
}

func TestDetailOverlay(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 18).
		WithServers([]app.ServerSummary{
			{ID: "1", Name: "nl-ams-1", Protocol: "vless", Host: "nl.example", Port: 443,
				Transport: "ws", Security: "tls", Cores: []string{"sing-box"}, Unsupported: nil,
				Source: "manual", Subscription: "Home", Fingerprint: "fp-abc-123"},
		}))
	mm := m.(Model)
	mm.latency["1"] = app.PingResult{ID: "1", OK: true, LatencyMs: 33}
	m = tea.Model(mm)
	m, _ = m.Update(keyPress("o"))
	if !m.(Model).showDetail {
		t.Fatal("o did not open the detail overlay")
	}
	out := m.(Model).render()
	// The overlay carries the fingerprint the list and side panel omit.
	if !strings.Contains(out, "fp-abc-123") || !strings.Contains(out, "nl.example:443") || !strings.Contains(out, "ws") || !strings.Contains(out, "Home") || !strings.Contains(out, "33 ms") {
		t.Errorf("detail overlay:\n%s", out)
	}
	// o and Esc close it.
	m, _ = m.Update(keyPress("o"))
	if m.(Model).showDetail {
		t.Error("o did not close the overlay")
	}
	m, _ = m.Update(keyPress("o"))
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).showDetail {
		t.Error("esc did not close the overlay")
	}
}

func TestDetailOverlayModalAndGuards(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 18).
		WithServers([]app.ServerSummary{{ID: "1", Name: "x", Protocol: "vless"}}))
	m, _ = m.Update(keyPress("o"))
	// A digit does not switch screens while the overlay is up; ctrl+c quits.
	m, _ = m.Update(keyPress("2"))
	if m.(Model).screen != ScreenServers {
		t.Error("overlay let a digit switch screens")
	}
	if _, cmd := m.Update(keyPress("ctrl+c")); cmd == nil {
		t.Error("ctrl+c did not quit from the overlay")
	}
	// o on an empty list opens nothing.
	empty := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(60, 18))
	empty, _ = empty.Update(keyPress("o"))
	if empty.(Model).showDetail {
		t.Error("o opened the overlay on an empty list")
	}
	// o off the servers screen does nothing.
	other := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(60, 18).
		WithServers([]app.ServerSummary{{ID: "1", Name: "x"}}))
	other, _ = other.Update(keyPress("3"))
	other, _ = other.Update(keyPress("o"))
	if other.(Model).showDetail {
		t.Error("o opened the overlay off the servers screen")
	}
}

func TestDetailOverlayNoneWhenFiltered(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 18).
		WithServers([]app.ServerSummary{{ID: "1", Name: "keep", Protocol: "vless"}}))
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "zzz")
	m, _ = m.Update(keyPress("enter"))
	// Cursor is past the empty filtered list, so o does not open.
	m, _ = m.Update(keyPress("o"))
	if m.(Model).showDetail {
		t.Error("o opened the overlay with no focused server")
	}
}

func TestDetailOverlayNoneRender(t *testing.T) {
	// The overlay open with no focused server renders the "none" line.
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 18)
	m.showDetail = true
	if !strings.Contains(m.render(), "Nothing is selected") {
		t.Errorf("none render:\n%s", m.render())
	}
}

func TestRoutesDetailPanel(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithProfiles([]app.ProfileSummary{
		{ID: "p1", Name: "work", Source: "imported", Rules: 40, Final: "proxy", Subscription: "acme"},
	})
	m.screen = ScreenRoutes
	out := m.render()
	if !strings.Contains(out, "work") || !strings.Contains(out, "subscription: acme") || strings.Contains(out, "source:") || !strings.Contains(out, "rest: through the server") {
		t.Errorf("routes detail panel missing fields:\n%s", out)
	}
}

func TestRoutesDetailNoneWhenEmpty(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(100, 24)
	m.screen = ScreenRoutes
	// With no profile there is nothing to detail: the screen says how to get one
	// across its whole width, and no panel beside it is empty.
	out := m.render()
	if !strings.Contains(out, "No routing profiles yet") || strings.Contains(out, "Nothing is selected") || strings.Contains(out, " | ") {
		t.Errorf("empty routes detail:\n%s", out)
	}
}

func TestTunnelsDetailPanel(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithSessions([]Session{
		{ID: "abcdef12", Surface: "socks", Core: "sing-box", Mode: 2, Lifecycle: "active", Alive: true},
	})
	m.screen = ScreenTunnels
	out := m.render()
	if !strings.Contains(out, "abcdef12") || !strings.Contains(out, "core: sing-box") || !strings.Contains(out, "reach: System proxy") {
		t.Errorf("tunnels detail panel missing fields:\n%s", out)
	}
}

func TestTunnelsDetailStale(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithSessions([]Session{
		{ID: "dead0001", Surface: "system", Core: "xray", Mode: 0, Lifecycle: "active", Alive: false},
	})
	m.screen = ScreenTunnels
	if !strings.Contains(m.render(), "not running") {
		t.Errorf("a dead session is not shown stale:\n%s", m.render())
	}
}

func TestDetailOverlayOnTunnels(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(60, 18).WithSessions([]Session{
		{ID: "sess1234", Surface: "socks", Core: "sing-box", Mode: 0, Lifecycle: "active", Alive: true},
	})
	m.screen = ScreenTunnels
	mm, _ := m.Update(keyPress("o"))
	if !mm.(Model).showDetail {
		t.Fatal("o did not open the session detail overlay")
	}
	out := mm.(Model).render()
	if !strings.Contains(out, "sess1234") || !strings.Contains(out, "core: sing-box") {
		t.Errorf("session detail overlay missing fields:\n%s", out)
	}
}

func TestDetailOverlayOnRoutes(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(60, 18).WithProfiles([]app.ProfileSummary{{Name: "work", Source: "imported", Rules: 40}})
	m.screen = ScreenRoutes
	mm, _ := m.Update(keyPress("o"))
	if !mm.(Model).showDetail {
		t.Fatal("o did not open the profile detail overlay")
	}
	if !strings.Contains(mm.(Model).render(), "work") {
		t.Errorf("profile detail overlay missing name:\n%s", mm.(Model).render())
	}
}

// A profile that belongs to no subscription says where it is from, in words.
func TestProfileSource(t *testing.T) {
	m := plainModel()
	for source, want := range map[string]string{"user": "own", "imported": "subscription", "system": "built in", "later": "later"} {
		if got := m.profileSource(source); got != want {
			t.Errorf("%s is %q, want %q", source, got, want)
		}
	}
	m = m.WithSize(100, 24).WithProfiles([]app.ProfileSummary{{ID: "p1", Name: "work", Source: "user"}})
	m.screen = ScreenRoutes
	if out := m.render(); !strings.Contains(out, "source: own") {
		t.Errorf("the panel says:\n%s", out)
	}
}
