package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/i18n"
	"noctis/internal/present"
)

func helpModel() tea.Model {
	return tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 44))
}

func TestHelpOpensAndCloses(t *testing.T) {
	m := helpModel()
	m, _ = m.Update(keyPress("?"))
	if !m.(Model).showHelp {
		t.Fatal("? did not open help")
	}
	out := m.(Model).render()
	for _, want := range []string{"Keys & mouse", "Servers", "Everywhere", "switch screen", "check this server", "any key closes"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q:\n%s", want, out)
		}
	}
	// Every line fills the width.
	for i, ln := range strings.Split(out, "\n") {
		if present.Width(ln) != 80 {
			t.Errorf("help line %d width %d", i, present.Width(ln))
		}
	}
	// Any key closes, which is what the footer promises.
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).showHelp {
		t.Error("esc did not close help")
	}
	m, _ = m.Update(keyPress("?"))
	m, _ = m.Update(keyPress("?"))
	if m.(Model).showHelp {
		t.Error("? did not close help")
	}
	m, _ = m.Update(keyPress("?"))
	m, _ = m.Update(keyPress("z"))
	if m.(Model).showHelp {
		t.Error("an unrelated key did not close help")
	}
}

func TestHelpIsModal(t *testing.T) {
	m := helpModel()
	m, _ = m.Update(keyPress("?"))
	// A screen digit does not switch while help is open.
	m, _ = m.Update(keyPress("2"))
	if m.(Model).screen != ScreenServers {
		t.Error("help let a digit switch screens")
	}
	// But ctrl+c still quits.
	if _, cmd := m.Update(keyPress("ctrl+c")); cmd == nil {
		t.Error("ctrl+c did not quit from help")
	}
}

func TestHelpScreenSpecific(t *testing.T) {
	// On a screen with no specific keys, only the global section shows.
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20))
	m, _ = m.Update(keyPress("3")) // Traffic: no screen keys
	m, _ = m.Update(keyPress("?"))
	out := m.(Model).render()
	if strings.Contains(out, "Traffic\n") {
		t.Errorf("traffic help showed a screen section:\n%s", out)
	}
	if !strings.Contains(out, "Everywhere") {
		t.Errorf("everywhere section missing:\n%s", out)
	}
}

// The reference scrolls rather than clipping its tail off a short window.
func TestHelpScrolls(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 16))
	m, _ = m.Update(keyPress("?"))
	first := m.(Model).render()
	if !strings.Contains(first, "arrows scroll") {
		t.Fatalf("a clipped reference did not offer to scroll:\n%s", first)
	}
	if strings.Contains(first, "Everywhere") {
		t.Errorf("the whole reference fitted after all:\n%s", first)
	}
	for i := 0; i < 40; i++ {
		m, _ = m.Update(keyPress("j"))
	}
	end := m.(Model).render()
	if !strings.Contains(end, "Everywhere") {
		t.Errorf("scrolling did not reach the end:\n%s", end)
	}
	if m.(Model).showHelp == false {
		t.Error("scrolling closed the help")
	}
	// Back up past the top and it stays put.
	for i := 0; i < 40; i++ {
		m, _ = m.Update(keyPress("k"))
	}
	if m.(Model).helpTop != 0 {
		t.Errorf("scroll top %d, want 0", m.(Model).helpTop)
	}
}
