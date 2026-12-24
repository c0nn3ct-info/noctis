package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func plainModel() Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII, Theme: "dark"}
	return New(i18n.Default, prof).WithSize(80, 24)
}

// render is the frame as it reaches the terminal, the cursor's marker taken out.
func (m Model) render() string {
	frame, _, _, _ := takeCursor(m.draw())
	return frame
}

func keyPress(s string) tea.KeyPressMsg {
	if s == "ctrl+c" {
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

func TestModelRendersFrame(t *testing.T) {
	m := plainModel().WithServers([]app.ServerSummary{
		{ID: "aaaa1111", Name: "nl-ams-1", Protocol: "vless"},
		{ID: "bbbb2222", Name: "de-fra-2", Protocol: "shadowsocks", Unsupported: []string{"no core"}},
	})
	out := m.render()
	lines := strings.Split(out, "\n")
	if len(lines) != 24 {
		t.Fatalf("got %d lines, want 24", len(lines))
	}
	if !strings.Contains(lines[0], "noctis") || !strings.Contains(lines[0], "[1 Servers]") {
		t.Errorf("header: %q", lines[0])
	}
	body := strings.Join(lines, "\n")
	if !strings.Contains(body, "nl-ams-1") || !strings.Contains(body, "vless") {
		t.Errorf("missing server row:\n%s", out)
	}
	if !strings.Contains(body, "ss") || !strings.Contains(body, "unsupp") {
		t.Errorf("shadowsocks short label or unsupported state missing:\n%s", out)
	}
	if !strings.Contains(lines[len(lines)-1], "quit") {
		t.Errorf("actions line: %q", lines[len(lines)-1])
	}
	// Every line is exactly the width.
	for i, ln := range lines {
		if w := present.Width(ln); w != 80 {
			t.Errorf("line %d width %d, want 80: %q", i, w, ln)
		}
	}
}

func TestModelScreenSwitch(t *testing.T) {
	m := tea.Model(plainModel())
	m, _ = m.Update(keyPress("2"))
	if !strings.Contains(m.(Model).render(), "[2 Routes]") {
		t.Errorf("did not switch to Routes")
	}
	// Screen 3 (Traffic) renders its own content now.
	m, _ = m.Update(keyPress("3"))
	out := m.(Model).render()
	if !strings.Contains(out, "[3 Traffic]") || !strings.Contains(out, "Nothing is connected") {
		t.Errorf("traffic screen:\n%s", out)
	}
}

func TestModelQuit(t *testing.T) {
	m := tea.Model(plainModel())
	next, cmd := m.Update(keyPress("q"))
	if !next.(Model).quitting {
		t.Error("q did not set quitting")
	}
	if cmd == nil {
		t.Error("q returned no command")
	}
	// ctrl+c also quits.
	if _, cmd := m.Update(keyPress("ctrl+c")); cmd == nil {
		t.Error("ctrl+c returned no command")
	}
}

func TestModelResize(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}))
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	out := m.(Model).render()
	if len(strings.Split(out, "\n")) != 30 {
		t.Errorf("resize not applied")
	}
}

func TestModelTooSmall(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(20, 5)
	out := m.render()
	if !strings.Contains(out, "too small") {
		t.Errorf("too-small: %q", out)
	}
	// At 0×0 the output is deferred rather than drawn into a frame that does not
	// exist; the state is untouched (§5.9).
	m0 := New(i18n.Default, present.Profile{}).WithSize(0, 0)
	if m0.render() != "" {
		t.Errorf("zero size drew something: %q", m0.render())
	}
}

func TestModelEmptyServers(t *testing.T) {
	out := plainModel().render()
	if !strings.Contains(out, "No servers yet") {
		t.Errorf("empty list: %s", out)
	}
}

func TestModelUnknownKeyIgnored(t *testing.T) {
	m := tea.Model(plainModel())
	before := m.(Model).render()
	m, _ = m.Update(keyPress("z"))
	if m.(Model).render() != before {
		t.Error("unknown key changed the frame")
	}
	// A non-key message is ignored too.
	if _, cmd := m.Update(struct{}{}); cmd != nil {
		t.Error("unknown message returned a command")
	}
}

func TestInit(t *testing.T) {
	if plainModel().Init() != nil {
		t.Error("Init should be nil for now")
	}
}

func TestView(t *testing.T) {
	v := plainModel().View()
	if !v.AltScreen {
		t.Error("view should use the alternate screen")
	}
	if v.Content == "" {
		t.Error("view content empty")
	}
}

func TestHeaderNarrowKeepsTabs(t *testing.T) {
	// A terminal wide enough to draw but too narrow for the status: the tabs
	// (navigation) survive, truncated to the width.
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 14)
	out := strings.Split(m.render(), "\n")
	if present.Width(out[0]) != 60 {
		t.Errorf("header width %d, want 60", present.Width(out[0]))
	}
}

func TestHeaderStatusShown(t *testing.T) {
	m := plainModel()
	m.conn = newFakeConn("nl-ams-1")
	m.connMeta = m.conn.Meta()
	out := m.render()
	if !strings.Contains(out, "Connected to nl-ams-1") || !strings.Contains(out, "nl-ams-1") {
		t.Errorf("connected status not shown:\n%s", out)
	}
}

// A mode-3 session has no listener for apps: the status says how far it reaches
// and no screen gives an address.
func TestModeThreeShowsCapturedNotAnEndpoint(t *testing.T) {
	m := plainModel()
	m.conn = newFakeConn("nl-ams-1")
	m.connMeta = ConnMeta{Server: "nl-ams-1", Mode: 3, Endpoints: []string{"socks5://127.0.0.1:41001"}}
	if got := m.headerStatus(); !strings.Contains(got, "Whole machine") || strings.Contains(got, "41001") {
		t.Errorf("mode-3 header = %q", got)
	}
	if got := m.firstEndpoint(); got != dash {
		t.Errorf("mode-3 tunnels address = %q", got)
	}
	if out := m.render(); strings.Contains(out, "41001") {
		t.Errorf("a mode-3 frame shows the upstream:\n%s", out)
	}
	m.connMeta.Mode = 0
	if got := m.firstEndpoint(); got != "socks5://127.0.0.1:41001" {
		t.Errorf("mode-0 tunnels address = %q", got)
	}
}

func TestServersNarrowClampsName(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(60, 14).
		WithServers([]app.ServerSummary{{ID: "a", Name: "a-server", Protocol: "vless"}})
	out := m.render()
	for i, ln := range strings.Split(out, "\n") {
		if present.Width(ln) != 60 {
			t.Errorf("line %d width %d, want 60", i, present.Width(ln))
		}
	}
}

func TestScreenKeyUnknown(t *testing.T) {
	if screenKey(Screen(99)) != "" {
		t.Error("unknown screen should have no key")
	}
}

func TestShortProto(t *testing.T) {
	cases := map[string]string{"shadowsocks": "ss", "wireguard": "wg", "shadowtls": "stls", "vless": "vless"}
	for in, want := range cases {
		if got := shortProto(in); got != want {
			t.Errorf("shortProto(%q) = %q, want %q", in, got, want)
		}
	}
}
