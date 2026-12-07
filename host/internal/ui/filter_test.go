package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func filterModel() tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(70, 20).WithServers([]app.ServerSummary{
		{ID: "1", Name: "nl-ams-1", Protocol: "vless"},
		{ID: "2", Name: "de-fra-2", Protocol: "vless"},
		{ID: "3", Name: "nl-ams-2", Protocol: "trojan"},
	}))
}

func typeKeys(m tea.Model, s string) tea.Model {
	for _, r := range s {
		m, _ = m.Update(keyPress(string(r)))
	}
	return m
}

func TestFilterNarrows(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	if !m.(Model).filtering {
		t.Fatal("slash did not enter filter mode")
	}
	m = typeKeys(m, "ams")
	out := m.(Model).render()
	if !strings.Contains(out, "nl-ams-1") || !strings.Contains(out, "nl-ams-2") {
		t.Errorf("matches missing:\n%s", out)
	}
	if strings.Contains(out, "de-fra-2") {
		t.Errorf("non-match shown:\n%s", out)
	}
	// Typing takes the whole keybar: the query and the two keys that end it.
	if !strings.Contains(out, "/ ams_") || !strings.Contains(out, "esc clear") {
		t.Errorf("filter prompt missing:\n%s", out)
	}
}

func TestFilterCaseInsensitive(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "FRA")
	out := m.(Model).render()
	if !strings.Contains(out, "de-fra-2") || strings.Contains(out, "nl-ams-1") {
		t.Errorf("case-insensitive match failed:\n%s", out)
	}
}

func TestFilterBackspaceAndEnter(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "amsx") // no match
	if !strings.Contains(m.(Model).render(), "No server matches") {
		t.Errorf("no-match line missing")
	}
	m, _ = m.Update(keyPress("backspace")) // "ams" again
	out := m.(Model).render()
	if !strings.Contains(out, "nl-ams-1") {
		t.Errorf("backspace did not restore matches:\n%s", out)
	}
	// Enter keeps the filter but leaves text entry.
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).filtering {
		t.Error("enter did not leave filter typing")
	}
	// Held, the query becomes a chip and the hints come back.
	out = m.(Model).render()
	if !strings.Contains(out, "⌕ ams") {
		t.Errorf("held filter not shown:\n%s", out)
	}
	if !strings.Contains(out, "a add") {
		t.Errorf("a held filter took the hints away:\n%s", out)
	}
}

func TestFilterEscClears(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "ams")
	// Esc while typing clears and exits.
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).filtering || m.(Model).filter != "" {
		t.Errorf("esc did not clear: filtering=%v filter=%q", m.(Model).filtering, m.(Model).filter)
	}
	if !strings.Contains(m.(Model).render(), "de-fra-2") {
		t.Error("all servers not restored after clear")
	}
	// Set a held filter, then a single Esc (not typing) clears it.
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "fra")
	m, _ = m.Update(keyPress("enter")) // held
	m, _ = m.Update(keyPress("esc"))   // clear held filter
	if m.(Model).filter != "" {
		t.Errorf("held filter not cleared by esc: %q", m.(Model).filter)
	}
}

func TestFilterDisablesCommands(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	// Typing "q" adds a character; it does not quit.
	next, cmd := m.Update(keyPress("q"))
	if cmd != nil {
		t.Error("q while filtering issued a command")
	}
	if next.(Model).filter != "q" {
		t.Errorf("q not typed into filter: %q", next.(Model).filter)
	}
	// A digit types too, it does not switch screens.
	next, _ = next.Update(keyPress("2"))
	if next.(Model).screen != ScreenServers {
		t.Error("digit switched screens while filtering")
	}
	if next.(Model).filter != "q2" {
		t.Errorf("digit not typed: %q", next.(Model).filter)
	}
}

func TestFilterOnlyOnServers(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("2")) // Routes
	m, _ = m.Update(keyPress("/"))
	if m.(Model).filtering {
		t.Error("filter opened on a non-servers screen")
	}
}

func TestFilterCtrlCStillQuits(t *testing.T) {
	m := filterModel()
	m, _ = m.Update(keyPress("/"))
	_, cmd := m.Update(keyPress("ctrl+c"))
	if cmd == nil {
		t.Error("ctrl+c did not quit while filtering")
	}
}
