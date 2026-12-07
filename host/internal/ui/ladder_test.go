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

// The height ladder (§5.9): two footer lines at 24 rows, one below it, and the
// row that buys back goes to the work area rather than to blank chrome.
func TestHeightLadderCollapsesTheFooter(t *testing.T) {
	tall, short := ladderModel(80, 24), ladderModel(80, 23)
	if tall.footerRows() != 2 || short.footerRows() != 1 {
		t.Fatalf("footer rows: %d at 24, %d at 23", tall.footerRows(), short.footerRows())
	}
	if got, want := short.visibleRows(), tall.visibleRows(); got != want {
		t.Errorf("the collapsed frame lost a row anyway: %d rows at 23, %d at 24", got, want)
	}
	tallLines, shortLines := strings.Split(tall.render(), "\n"), strings.Split(short.render(), "\n")
	if len(tallLines) != 24 || len(shortLines) != 23 {
		t.Fatalf("frame heights: %d and %d", len(tallLines), len(shortLines))
	}
	// The long status line is what was given up; the state itself is not.
	if !strings.Contains(tallLines[22], "m to change") {
		t.Errorf("the tall frame lost its status line: %q", tallLines[22])
	}
	last := shortLines[22]
	if strings.Contains(last, "m to change") {
		t.Errorf("the collapsed footer kept the long status: %q", last)
	}
	if !strings.Contains(last, "mode 0") || !strings.Contains(last, "↵ connect") {
		t.Errorf("the collapsed footer dropped the state or the actions: %q", last)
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

// A failed connect is critical state: collapsing the footer may not lose it
// (§5.8, §5.9).
func TestCollapsedFooterKeepsAnError(t *testing.T) {
	m := ladderModel(80, 20)
	m.connErr = "no core can run this server"
	if !strings.Contains(m.render(), "no core can run this server") {
		t.Errorf("the collapsed frame hid the connect error:\n%s", m.render())
	}
}

// The Routes screen selects the routing and nothing else shows it, so it rides
// the collapsed footer's lead.
func TestCollapsedFooterKeepsTheRouting(t *testing.T) {
	m := ladderModel(80, 20).WithRouting("global")
	m.screen = ScreenRoutes
	lines := strings.Split(m.render(), "\n")
	if !strings.Contains(lines[len(lines)-1], "routing: global") {
		t.Errorf("the collapsed footer dropped the routing: %q", lines[len(lines)-1])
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
	for i, f := range some {
		if f != all[i] {
			t.Errorf("hint %d changed: %q, want %q", i, f, all[i])
		}
	}
	line := strings.Split(narrow.render(), "\n")
	if got := present.Width(line[len(line)-1]); got != 60 {
		t.Errorf("footer width %d, want 60", got)
	}
	// The first hint is always kept, however narrow the line.
	if got := fitFields([]string{"↵ connect", "a add"}, 4); len(got) != 1 {
		t.Errorf("the first hint was dropped: %q", got)
	}
	if got := hintFields("a one   b two "); len(got) != 2 {
		t.Errorf("hint split: %q", got)
	}
}

// A click on a hint presses the hint that is drawn, not one the width dropped.
func TestFooterClickFollowsTheDrawnHints(t *testing.T) {
	m := ladderModel(80, 20) // collapsed: the state leads, hints follow it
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

// aria2t's rule: the flash is its own line under the keybar, so a "copied"
// notice never takes the hints away.
func TestFlashTakesItsOwnLineUnderTheKeybar(t *testing.T) {
	m := ladderModel(80, 24)
	before := m.visibleRows()
	m.flash = "Copied the share link to the clipboard."
	if m.flashRows() != 1 || m.visibleRows() != before-1 {
		t.Fatalf("the flash did not take a row: rows %d → %d", before, m.visibleRows())
	}
	lines := strings.Split(m.render(), "\n")
	if len(lines) != 24 {
		t.Fatalf("frame height %d", len(lines))
	}
	if !strings.Contains(lines[23], "Copied") {
		t.Errorf("the flash is not the last line: %q", lines[23])
	}
	if !strings.Contains(lines[22], "a add") {
		t.Errorf("the flash replaced the hints: %q", lines[22])
	}
	// A click on the keybar still lands on the keybar, one row higher now.
	if m.keybarRow() != 22 {
		t.Errorf("keybar row %d, want 22", m.keybarRow())
	}
	k, ok := m.footerKeyAt(1)
	if !ok || k.Code != tea.KeyEnter {
		t.Errorf("the first hint is not clickable with a flash up: %v %v", k, ok)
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
	all := hintFields(m.cat.T(actionsKey(m.screen)))
	if len(fields) >= len(all) {
		t.Errorf("nothing was dropped to make room: %d of %d", len(fields), len(all))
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
	if !strings.Contains(typing, "/ on_") || !strings.Contains(typing, "esc clear") {
		t.Errorf("typing bar: %q", typing)
	}
	if strings.Contains(typing, "a add") {
		t.Errorf("hints survived the typing bar: %q", typing)
	}
	m.filtering = false
	held := strings.Split(m.render(), "\n")[23]
	if !strings.Contains(held, "⌕ on") || !strings.Contains(held, "a add") {
		t.Errorf("held bar: %q", held)
	}
	// A click on a hint after the chip presses that hint, not the one under it
	// before the chip appeared.
	lead, _, _ := m.footerLayout()
	if k, ok := m.footerKeyAt(1 + present.Width(lead)); !ok || k.Code != tea.KeyEnter {
		t.Errorf("click past the chip gave %v (ok=%v)", k, ok)
	}
}
