package ui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func richModel(w, h int) Model {
	return New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(w, h).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	})
}

func stripped(m Model) string { return xansi.Strip(m.render()) }

func TestRichIsOnForDarkColorUnicode(t *testing.T) {
	if !richModel(80, 24).rich {
		t.Fatal("dark + colour + unicode is not rich")
	}
	// Plain, no-colour, ASCII and the a11y themes stay flat.
	flat := []present.Profile{
		{Plain: true, Glyphs: present.GlyphUnicode, Theme: "dark"},
		{Color: present.ColorNone, Glyphs: present.GlyphUnicode, Theme: "dark"},
		{Color: present.ColorTrue, Glyphs: present.GlyphASCII, Theme: "dark"},
		{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "mono"},
		{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "high-contrast"},
	}
	for i, p := range flat {
		if New(i18n.Default, p).rich {
			t.Errorf("profile %d should be flat, got rich", i)
		}
	}
}

func TestRichEmitsANSIAndRules(t *testing.T) {
	out := richModel(80, 24).render()
	if !strings.Contains(out, "\x1b[") {
		t.Error("rich frame emitted no ANSI")
	}
	// The work area is framed by full-width horizontal rules, not a side border
	// (a right border cannot stay aligned with wide-drawn emoji).
	if !strings.Contains(out, "────") {
		t.Error("rich frame has no framing rule")
	}
}

func TestRichConnectingStatus(t *testing.T) {
	m := richModel(80, 24)
	m.connecting = true
	m.connectID = "1"
	if !strings.Contains(stripped(m), "Connecting to one") {
		t.Errorf("the card does not say what it is connecting to:\n%s", stripped(m))
	}
}

func TestRichErrorStatus(t *testing.T) {
	m := richModel(80, 24)
	m.connErr = "no core"
	if !strings.Contains(stripped(m), "no core") {
		t.Errorf("error status not in header:\n%s", stripped(m))
	}
}

func TestRichKeybarFilter(t *testing.T) {
	m := richModel(80, 24)
	m.filtering, m.filter, m.filterInput = true, "on", newInput("on", false)
	if !strings.Contains(stripped(m), "/ on") || !strings.Contains(stripped(m), "esc clear") {
		t.Errorf("filtering prompt not in keybar:\n%s", stripped(m))
	}
	m.filtering = false
	// Held, it stays in sight and the hints come back to the keybar.
	if !strings.Contains(stripped(m), "/on") {
		t.Errorf("held filter chip missing:\n%s", stripped(m))
	}
	if !strings.Contains(stripped(m), "a add") {
		t.Errorf("a held filter took the hints away:\n%s", stripped(m))
	}
}

func TestRichHeaderSpeedsFitAndPad(t *testing.T) {
	m := richModel(80, 24)
	m = connected(m, "sing-box")
	m.trafOK = true
	m.trafDown, m.trafUp = 1024, 2048
	lines := strings.Split(m.render(), "\n")
	if !strings.Contains(xansi.Strip(lines[0]), "▼") {
		t.Errorf("no down-speed in header:\n%s", xansi.Strip(lines[0]))
	}
	if lipgloss.Width(lines[0]) != 80 {
		t.Errorf("header width %d, want 80", lipgloss.Width(lines[0]))
	}
}

func TestRichHeaderTightDrops(t *testing.T) {
	// A narrow rich frame cannot fit both the status and the speeds; the header
	// still fills the width exactly.
	m := richModel(60, 24)
	m = connected(m, "sing-box")
	m.trafOK = true
	m.trafDown, m.trafUp = 1<<30, 1<<30
	lines := strings.Split(m.render(), "\n")
	if lipgloss.Width(lines[0]) != 60 {
		t.Errorf("tight header width %d, want 60", lipgloss.Width(lines[0]))
	}
}

func TestRichModalsRender(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*Model)
		want  string
	}{
		{"help", func(m *Model) { m.showHelp = true }, "Keys & mouse"},
		{"palette", func(m *Model) { m.palette = true }, "Commands"},
		{"add", func(m *Model) { m.adding, m.addInput = true, newInput("vless://x", false) }, "Add servers"},
		{"editor", func(m *Model) {
			*m = m.buildEditor(&domain.Server{ID: "1", Name: "one", Protocol: "vless", Host: "h", Port: 443})
		}, "Edit server"},
		{"detail", func(m *Model) { m.showDetail = true }, "one"},
	}
	for _, c := range cases {
		m := richModel(80, 24)
		c.setup(&m)
		out := stripped(m)
		if !strings.Contains(out, c.want) {
			t.Errorf("%s modal missing %q:\n%s", c.name, c.want, out)
		}
		// The backdrop is composited: the frame is still full height and width.
		lines := strings.Split(m.render(), "\n")
		if len(lines) != 24 {
			t.Errorf("%s: %d lines, want 24", c.name, len(lines))
		}
	}
}

func TestRichSettingFieldModal(t *testing.T) {
	m := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(80, 24).WithConfig([]app.ConfigEntry{{Name: "socksPort", Value: "1080", Help: "port"}})
	m.screen = ScreenSettings
	m.renaming, m.renameKind, m.renameID, m.renameInput = true, renameLogPath, "", newInput("noctis-log.txt", false)
	out := stripped(m)
	// The setting is named in words, and the layer over it by what it does.
	if !strings.Contains(out, "Proxy port") || !strings.Contains(out, "Export the log") {
		t.Errorf("setting field modal missing name:\n%s", out)
	}
}

func TestRichDetailOnRoutesAndTunnels(t *testing.T) {
	mr := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(80, 24).WithProfiles([]app.ProfileSummary{{Name: "work", Source: "imported", Rules: 3}})
	mr.screen = ScreenRoutes
	mr.showDetail = true
	if !strings.Contains(stripped(mr), "work") {
		t.Errorf("rich routes detail missing:\n%s", stripped(mr))
	}
	mt := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(80, 24).WithSessions([]Session{{ID: "abcd1234", Surface: "socks", Core: "sing-box", Alive: true}})
	mt.screen = ScreenTunnels
	mt.showDetail = true
	if !strings.Contains(stripped(mt), "abcd1234") {
		t.Errorf("rich tunnels detail missing:\n%s", stripped(mt))
	}
}

func TestItoaRich(t *testing.T) {
	for _, c := range []struct {
		in   int
		want string
	}{{0, "0"}, {7, "7"}, {42, "42"}, {1000, "1000"}} {
		if got := itoaRich(c.in); got != c.want {
			t.Errorf("itoaRich(%d) = %q", c.in, got)
		}
	}
}
