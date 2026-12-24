package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

// ladderModel is the servers screen at a given size, flat.
func ladderModel(w, h int) Model {
	return New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(w, h).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	})
}

// The height ladder (§5.9): the card has three lines at 24 rows, two at 18, and
// below that none; what it gives up goes to the list.
func TestHeightLadder(t *testing.T) {
	for _, c := range []struct{ h, card, footer int }{
		{40, 3, 1}, {24, 3, 1}, {23, 2, 1}, {18, 2, 1}, {17, 0, 1}, {14, 0, 1},
	} {
		m := ladderModel(80, c.h)
		if m.cardLines() != c.card || m.footerRows() != c.footer {
			t.Errorf("at %d rows: card %d, footer %d, want %d and %d", c.h, m.cardLines(), m.footerRows(), c.card, c.footer)
		}
		lines := strings.Split(m.render(), "\n")
		if len(lines) != c.h {
			t.Errorf("at %d rows the frame is %d", c.h, len(lines))
		}
		if !strings.Contains(m.render(), "Not connected") || !strings.Contains(m.render(), "Local proxy") {
			t.Errorf("at %d rows the state or the reach is lost:\n%s", c.h, m.render())
		}
		if !strings.Contains(lines[c.h-1], "q quit") || !strings.Contains(lines[c.h-1], "connect") {
			t.Errorf("at %d rows the keybar lost its ends: %q", c.h, lines[c.h-1])
		}
	}
	// A screen without the card has the status in a line of its own when there is
	// room for one.
	tall, short := ladderModel(80, 24), ladderModel(80, 23)
	tall.screen, short.screen = ScreenRoutes, ScreenRoutes
	if tall.footerRows() != 2 || short.footerRows() != 1 {
		t.Errorf("footer rows: %d at 24, %d at 23", tall.footerRows(), short.footerRows())
	}
}

// Nothing the state does moves the list: the same frame height gives the list the
// same rows whether the connection is idle, coming up, live or has failed, and
// with a message on the rule or without.
func TestStateDoesNotMoveTheList(t *testing.T) {
	for _, h := range []int{14, 18, 24, 40} {
		for _, prof := range []present.Profile{{Plain: true, Glyphs: present.GlyphASCII}, richProfile()} {
			base := New(i18n.Default, prof).WithSize(80, h).WithServers(manyServers(50))
			top, rows := base.dataTop(), base.visibleRows()
			states := map[string]func(*Model){
				"connecting": func(m *Model) { m.connecting, m.connectID = true, "1" },
				"connected": func(m *Model) {
					m.conn = newFakeConn("one")
					m.connMeta = m.conn.Meta()
				},
				"failed":    func(m *Model) { m.fail("1", "one", strings.Repeat("a long reason ", 20), errAdd) },
				"message":   func(m *Model) { m.say("Copied.") },
				"checking":  func(m *Model) { m.pinging = map[string]bool{"1": true} },
				"searching": func(m *Model) { m.filtering = true },
			}
			for name, set := range states {
				m := base
				set(&m)
				if m.dataTop() != top || m.visibleRows() != rows {
					t.Errorf("%s at %d rows moved the list: top %d→%d, rows %d→%d", name, h, top, m.dataTop(), rows, m.visibleRows())
				}
			}
		}
	}
}

// The rich frame carries its state in the header, so its footer is the keybar
// alone at any height and the chrome does not move.
func TestRichFooterIsOneLineAtEveryHeight(t *testing.T) {
	prof := present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}
	rich := New(i18n.Default, prof).WithSize(80, 20).WithServers(nil)
	if rich.footerRows() != 1 || rich.chromeRows() != 5 {
		t.Errorf("rich chrome moved: %d footer rows, %d chrome rows", rich.footerRows(), rich.chromeRows())
	}
}

// A failed connect is critical state: a frame with no room for the card may not
// lose it (§5.8, §5.9), nor may another screen.
func TestCollapsedFooterKeepsAnError(t *testing.T) {
	m := ladderModel(100, 14)
	m.fail("1", "one", "no core can run this server", errAdd)
	if !strings.Contains(m.render(), "Could not connect to one") {
		t.Errorf("the collapsed frame hid the connect error:\n%s", m.render())
	}
	m = m.WithSize(100, 24)
	m.screen = ScreenLog
	if got := m.render(); !strings.Contains(got, "no core can run this server") {
		t.Errorf("the log screen hid the connect error:\n%s", got)
	}
}

// Hints go whole or not at all: a half-written key is worse than a missing one.
func TestFooterHintsAreDroppedFromTheTail(t *testing.T) {
	wide := ladderModel(140, 24)
	_, all, _ := wide.footerLayout()
	narrow := ladderModel(60, 24)
	_, some, _ := narrow.footerLayout()
	if len(some) >= len(all) {
		t.Fatalf("narrow kept %d of %d hints", len(some), len(all))
	}
	n := len(some) - len(narrow.pinnedHints())
	for i, f := range some[:n] {
		if f != all[i] {
			t.Errorf("hint %d changed: %q, want %q", i, f, all[i])
		}
	}
	if some[n].key != "?" || some[n+1].key != "q" {
		t.Errorf("the way out is not at the end: %q", some)
	}
	line := strings.Split(narrow.render(), "\n")
	if got := present.Width(line[len(line)-1]); got != 60 {
		t.Errorf("footer width %d, want 60", got)
	}
	// The first hint is kept however narrow the line, and so are the two that are
	// always there.
	own, pinned := []hint{{"↵", "connect"}, {"a", "add"}}, []hint{{"?", "help"}, {"q", "quit"}}
	got := fitHints(own, pinned, 4)
	if len(got) != 3 || got[0] != own[0] || got[1] != pinned[0] || got[2] != pinned[1] {
		t.Errorf("fitHints: %v", got)
	}
}

// A click on a hint presses the hint that is drawn, not one the width dropped.
func TestFooterClickFollowsTheDrawnHints(t *testing.T) {
	m := ladderModel(80, 14) // collapsed: the state leads, hints follow it
	lead, fields, _ := m.footerLayout()
	if lead == "" || len(fields) == 0 {
		t.Fatalf("no collapsed footer to click: lead %q fields %q", lead, fields)
	}
	x := 1 + present.Width(lead) // the first hint's first column
	k, ok := m.footerKeyAt(x)
	if !ok || k.Code != tea.KeyEnter {
		t.Errorf("click on the first hint gave %v (ok=%v), want Enter", k, ok)
	}
	// Inside the lead is state, not a hint.
	if _, ok := m.footerKeyAt(1); ok {
		t.Error("a click on the state pressed a key")
	}
}

// A message goes on the rule over the keybar: it takes no row from the list and
// no hint off the bar.
func TestMessageSitsOnTheRule(t *testing.T) {
	m := ladderModel(80, 24)
	rows, keybar := m.visibleRows(), strings.Split(m.render(), "\n")[23]
	m.say("Copied the share link to the clipboard.")
	lines := strings.Split(m.render(), "\n")
	if len(lines) != 24 || m.visibleRows() != rows {
		t.Fatalf("the message moved the frame: %d lines, %d rows", len(lines), m.visibleRows())
	}
	if !strings.Contains(lines[22], "- Copied the share link") {
		t.Errorf("the message is not on the rule: %q", lines[22])
	}
	if lines[23] != keybar {
		t.Errorf("the message changed the keybar: %q", lines[23])
	}
	// A key press takes it away.
	next, _ := tea.Model(m).Update(keyPress("down"))
	if strings.Contains(next.(Model).render(), "Copied") {
		t.Error("the message outlived the next key")
	}
	// What is on its way is said there too, and gives way to a message.
	m.flash, m.pinging = "", map[string]bool{"1": true, "2": true}
	if got := strings.Split(m.render(), "\n")[22]; !strings.Contains(got, "Checking 2 servers") {
		t.Errorf("the check is not on the rule: %q", got)
	}
	// A message longer than the frame is cut to it.
	m.say(strings.Repeat("long ", 40))
	if got := strings.Split(m.render(), "\n")[22]; present.Width(got) != 80 {
		t.Errorf("the rule is %d wide", present.Width(got))
	}
}

// The cursor counter is reserved before the hints, so a long hint set loses its
// tail rather than the counter.
func TestTrailerSurvivesALongHintSet(t *testing.T) {
	m := ladderModel(80, 24)
	_, fields, trailer := m.footerLayout()
	if trailer != "1/2" {
		t.Fatalf("trailer %q, want 1/2", trailer)
	}
	if n := len(m.hints()) + len(m.pinnedHints()); len(fields) > n {
		t.Errorf("%d hints drawn of %d", len(fields), n)
	}
	last := strings.Split(m.render(), "\n")[23]
	if !strings.HasSuffix(strings.TrimRight(last, " "), "1/2") {
		t.Errorf("the counter is not on the keybar: %q", last)
	}
	// A screen with no list has no counter.
	m.screen = ScreenTraffic
	if _, _, tr := m.footerLayout(); tr != "" {
		t.Errorf("a screen with no cursor showed a counter: %q", tr)
	}
}

// Typing a filter takes the whole bar; holding one leaves the hints alone.
func TestFilterChipKeepsTheHints(t *testing.T) {
	m := ladderModel(80, 24)
	m.filtering, m.filter = true, "on"
	typing := strings.Split(m.render(), "\n")[23]
	if !strings.Contains(typing, "/ ") || !strings.Contains(typing, "esc clear") {
		t.Errorf("typing bar: %q", typing)
	}
	if strings.Contains(typing, "a add") {
		t.Errorf("hints survived the typing bar: %q", typing)
	}
	m.filtering = false
	held := strings.Split(m.render(), "\n")[23]
	if !strings.Contains(held, "/on") || !strings.Contains(held, "a add") {
		t.Errorf("held bar: %q", held)
	}
	// A click on a hint after the chip presses that hint, not the one under it
	// before the chip appeared.
	lead, _, _ := m.footerLayout()
	if k, ok := m.footerKeyAt(1 + present.Width(lead)); !ok || k.Code != tea.KeyEnter {
		t.Errorf("click past the chip gave %v (ok=%v)", k, ok)
	}
}
