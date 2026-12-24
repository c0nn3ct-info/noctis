package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func themed(themeName string, color present.ColorLevel) Model {
	prof := present.Profile{Color: color, Glyphs: present.GlyphASCII, Theme: themeName}
	return New(i18n.Default, prof).WithSize(80, 16).WithServers([]app.ServerSummary{
		{ID: "1", Name: "nl-ams-1", Protocol: "vless"},
		{ID: "2", Name: "de-fra-2", Protocol: "vless"},
	})
}

func TestThemeColorCarriesANSIAndStripsToPlain(t *testing.T) {
	plain := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 16).WithServers([]app.ServerSummary{
		{ID: "1", Name: "nl-ams-1", Protocol: "vless"},
		{ID: "2", Name: "de-fra-2", Protocol: "vless"},
	}).render()

	for _, name := range []string{"dark", "light", "high-contrast", "mono", "auto"} {
		out := themed(name, present.Color256).render()
		if !strings.Contains(out, "\x1b[") {
			t.Errorf("theme %q emitted no ANSI", name)
		}
		if stripped := xansi.Strip(out); stripped != plain {
			t.Errorf("theme %q changed the text under the colour:\n%q\n%q", name, stripped, plain)
		}
	}
}

func TestThemeNoneIsIdentity(t *testing.T) {
	plain := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 16).WithServers([]app.ServerSummary{{ID: "1", Name: "x", Protocol: "vless"}}).render()
	// A no-colour terminal (not the plain flag) still produces the plain frame.
	none := New(i18n.Default, present.Profile{Color: present.ColorNone, Glyphs: present.GlyphASCII, Theme: "dark"}).
		WithSize(80, 16).WithServers([]app.ServerSummary{{ID: "1", Name: "x", Protocol: "vless"}}).render()
	if strings.Contains(none, "\x1b[") {
		t.Errorf("no-colour profile emitted ANSI")
	}
	if none != plain {
		t.Errorf("no-colour differs from plain")
	}
}

func TestThemeCursorRowStyled(t *testing.T) {
	// The focused row carries the selection style when colour is on.
	m := themed("dark", present.ColorTrue)
	out := m.render()
	// Find the line with the caret; it must contain an ANSI sequence.
	var caretLine string
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(xansi.Strip(ln), ">") && strings.Contains(xansi.Strip(ln), "nl-ams-1") {
			caretLine = ln
		}
	}
	if caretLine == "" {
		t.Fatalf("no caret line found:\n%s", out)
	}
	if !strings.Contains(caretLine, "\x1b[") {
		t.Errorf("cursor row not styled: %q", caretLine)
	}
}

// autoModel is the interface asked for the `auto` theme: the background probe
// is in flight and no theme has been chosen yet (§5.10).
func autoModel() Model {
	prof := present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "auto"}
	return New(i18n.Default, prof).WithSize(80, 24).WithServers([]app.ServerSummary{
		{ID: "1", Name: "nl-ams-1", Protocol: "vless"},
	})
}

// `auto` asks the terminal rather than guessing, and until it answers nothing is
// drawn: whatever it says is drawn in full colour, and a flat frame meanwhile
// would be a different interface flashing past.
func TestAutoThemeProbesAndSettles(t *testing.T) {
	m := autoModel()
	if !m.themeProbing || m.rich {
		t.Fatalf("auto did not start neutral: probing=%v rich=%v", m.themeProbing, m.rich)
	}
	if m.Init() == nil {
		t.Fatal("auto issued no probe")
	}
	if got := m.render(); got != "" {
		t.Errorf("a frame was drawn in colours that are about to change:\n%s", got)
	}
	// Without colour the answer changes nothing, so there is nothing to wait for.
	mono := New(i18n.Default, present.Profile{Glyphs: present.GlyphASCII, Theme: "auto"}).WithSize(80, 24)
	if mono.render() == "" {
		t.Error("a frame without colour waited for the background")
	}
	dark, _ := tea.Model(m).Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#1a1b26")})
	if dark.(Model).themeProbing || dark.(Model).profile.Theme != "dark" || !dark.(Model).rich {
		t.Errorf("a dark background did not settle on the dark theme: %+v", dark.(Model).profile)
	}
	light, _ := tea.Model(autoModel()).Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#e1e2e7")})
	if light.(Model).profile.Theme != "light" || !light.(Model).rich {
		t.Errorf("a light background did not settle on the light theme: %+v", light.(Model).profile)
	}
}

// A terminal that never answers must not hold the interface: the budget closes
// the question with the environment's hint, or dark, which most terminals are.
func TestAutoThemeBudgetDoesNotBlock(t *testing.T) {
	m, _ := tea.Model(autoModel()).Update(themeProbeTimeoutMsg{})
	if m.(Model).themeProbing || m.(Model).profile.Theme != "dark" || !m.(Model).rich {
		t.Errorf("the budget did not settle: %+v", m.(Model).profile)
	}
	hinted, _ := tea.Model(autoModel().WithThemeFallback("light")).Update(themeProbeTimeoutMsg{})
	if hinted.(Model).profile.Theme != "light" {
		t.Errorf("the hint was not taken: %q", hinted.(Model).profile.Theme)
	}
	if again, _ := m.Update(themeProbeTimeoutMsg{}); again.(Model).profile.Theme != "dark" {
		t.Error("a second timeout changed the theme")
	}
	if themeProbeCmd()() == nil {
		t.Error("the budget command produced no message")
	}
	// A late answer, after the budget, does not repaint out from under the reader.
	late, _ := m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#e1e2e7")})
	if late.(Model).profile.Theme != "dark" {
		t.Errorf("a late answer changed the theme: %q", late.(Model).profile.Theme)
	}
}

// An explicit theme is never probed: it was already decided.
func TestExplicitThemeIsNotProbed(t *testing.T) {
	m := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"})
	if m.themeProbing {
		t.Error("an explicit theme started a probe")
	}
	if m.Init() != nil {
		t.Error("an explicit theme with no service issued a command")
	}
}
