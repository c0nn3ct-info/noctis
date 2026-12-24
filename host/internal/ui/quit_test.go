package ui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

// runQuitCmd runs the commands inside a tea.Sequence, which the program would
// otherwise run one after another. The quit path is a sequence — stop the
// session, then leave — so this is how a test sees the stop actually happen.
func runQuitCmd(cmd tea.Cmd) {
	v := reflect.ValueOf(cmd())
	if v.Kind() != reflect.Slice {
		return
	}
	for i := 0; i < v.Len(); i++ {
		if inner, ok := v.Index(i).Interface().(tea.Cmd); ok && inner != nil {
			inner()
		}
	}
}

// quitModel is a model with a live session in the given mode, so the quit path
// can be exercised on both sides of the confirmation.
func quitModel(mode int) Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 24).WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
	m.conn = newFakeConn("one")
	m.connMeta = ConnMeta{ServerID: "1", Server: "one", Mode: mode}
	return m
}

// q with a session that changed the machine asks first (§5.4, §5.8): mode 2
// points the system proxy at this process, and only leaving puts it back.
func TestQuitAsksWhenTheSessionChangedTheSystem(t *testing.T) {
	m, cmd := tea.Model(quitModel(2)).Update(keyPress("q"))
	if cmd != nil {
		t.Error("q quit outright instead of asking")
	}
	if m.(Model).confirm != confirmQuit || m.(Model).quitting {
		t.Fatalf("no quit confirmation pending: %v", m.(Model).confirm)
	}
	frame := m.(Model).render()
	if !strings.Contains(frame, "one") || !strings.Contains(frame, "system proxy") {
		t.Errorf("the question does not name the rollback:\n%s", frame)
	}
	if !strings.Contains(frame, "Quit  y") || !strings.Contains(frame, "Stay  n") {
		t.Errorf("the question does not say how to answer:\n%s", frame)
	}
	// n keeps the session and the program.
	back, _ := m.Update(keyPress("n"))
	if back.(Model).confirm != confirmNone || back.(Model).quitting {
		t.Error("n did not cancel the quit")
	}
	// y goes through, stopping the session on the way out.
	out, cmd := m.Update(keyPress("y"))
	if !out.(Model).quitting || cmd == nil {
		t.Fatal("y did not quit")
	}
	runQuitCmd(cmd)
	if !m.(Model).conn.(*fakeConn).stopped {
		t.Error("quitting left the core running")
	}
}

// A listener is asked about too: the programs pointed at its address lose the
// network the moment it goes, and `q` is one key away from `esc`. The question
// names what that reach costs, and with nothing connected there is none.
func TestQuitAsksForEveryReach(t *testing.T) {
	for mode, want := range map[int]string{0: "proxy address", 2: "system proxy settings", 3: "virtual interface"} {
		m, cmd := tea.Model(quitModel(mode)).Update(keyPress("q"))
		if m.(Model).confirm != confirmQuit || m.(Model).quitting || cmd != nil {
			t.Fatalf("mode %d: q did not ask", mode)
		}
		if out := oneLine(m.(Model).render()); !strings.Contains(out, want) {
			t.Errorf("mode %d: the question does not name what goes (%q):\n%s", mode, want, m.(Model).render())
		}
	}
	idle := quitModel(0)
	idle.conn = nil
	m, cmd := tea.Model(idle).Update(keyPress("q"))
	if m.(Model).confirm != confirmNone || !m.(Model).quitting || cmd == nil {
		t.Error("q with nothing connected did not simply leave")
	}
}

// oneLine is a frame with its line breaks and padding folded, for text a layer
// may have wrapped.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Ctrl+C is the interrupt, not the menu: it leaves without asking, and the
// rollback still runs.
func TestCtrlCQuitsWithoutAsking(t *testing.T) {
	m, cmd := tea.Model(quitModel(2)).Update(keyPress("ctrl+c"))
	if m.(Model).confirm != confirmNone {
		t.Error("ctrl+c opened a confirmation")
	}
	if !m.(Model).quitting || cmd == nil {
		t.Fatal("ctrl+c did not quit")
	}
	runQuitCmd(cmd)
	if !m.(Model).conn.(*fakeConn).stopped {
		t.Error("ctrl+c left the core running")
	}
}

// A question the reader cannot finish reading is not a question: the
// confirmation wraps rather than being cut at the frame's edge (§5.7).
func TestConfirmQuestionWraps(t *testing.T) {
	m := quitModel(2)
	m.confirm, m.confirmName = confirmQuit, "one"
	if !strings.Contains(oneLine(m.render()), "back to what they were.") {
		t.Errorf("the end of the question was cut off:\n%s", m.render())
	}
	// A word longer than the line is cut, since nothing else can be done with
	// it; a line with no room at all wraps to nothing.
	if got := wrapWidth("shortish "+strings.Repeat("x", 40), 10); len(got) != 2 || got[1] != strings.Repeat("x", 10) {
		t.Errorf("long word wrap: %q", got)
	}
	if got := wrapWidth("anything", 0); got != nil {
		t.Errorf("a zero-width wrap produced %q", got)
	}
	// The rich modal never goes below a floor, however narrow the terminal.
	narrow := quitModel(2)
	narrow.width = 10
	if got := narrow.modalWidth(); got != 8 {
		t.Errorf("modal width floor = %d, want 8", got)
	}
}

// Below the minimum size the question is a linear prompt, not an invisible
// modal that has quietly taken the keyboard (§5.9).
func TestQuitConfirmBelowTheMinimumIsALinearPrompt(t *testing.T) {
	m := quitModel(2)
	m.confirm, m.confirmName = confirmQuit, "one"
	m.width, m.height = 50, 10
	frame := m.render()
	if strings.Contains(frame, "\n") {
		t.Errorf("the prompt below the minimum is more than a line:\n%s", frame)
	}
	if !strings.Contains(frame, "Quit  y") {
		t.Errorf("the prompt does not say how to answer: %q", frame)
	}
	if present.Width(frame) > 50 {
		t.Errorf("the prompt overflows the terminal: %q", frame)
	}
	// With no size at all the text is still whole rather than cut to nothing.
	m.width, m.height = 0, 0
	if !strings.Contains(m.render(), "Quit  y") {
		t.Errorf("the zero-size prompt lost its answer: %q", m.render())
	}
}

// aria2t answers its confirmations with the safe choice on the reflex key:
// Enter backs out, and so do n, Esc and q. Only y goes ahead (§5.8).
func TestConfirmDefaultsToTheSafeAnswer(t *testing.T) {
	for _, key := range []string{"enter", "esc", "n", "q"} {
		m := quitModel(2)
		m.confirm, m.confirmID, m.confirmName = confirmRemove, "1", "one"
		out, cmd := tea.Model(m).Update(keyPress(key))
		if out.(Model).confirm != confirmNone {
			t.Errorf("%q left the confirmation open", key)
		}
		if cmd != nil {
			t.Errorf("%q ran the action", key)
		}
	}
	m := quitModel(2).WithService(&fakeService{})
	m.confirm, m.confirmID, m.confirmName = confirmRemove, "1", "one"
	if _, cmd := tea.Model(m).Update(keyPress("y")); cmd == nil {
		t.Error("y did not run the removal")
	}
}

// The overlay footers are buttons, and a destructive one turns the modal red.
func TestOverlayButtons(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*Model)
		want  []string
		bad   bool
	}{
		{"remove", func(m *Model) { m.confirm, m.confirmName = confirmRemove, "one" }, []string{"Cancel  n", "Remove  y"}, true},
		{"quit", func(m *Model) { m.confirm, m.confirmName = confirmQuit, "one" }, []string{"Stay  n", "Quit  y"}, true},
		{"add", func(m *Model) { m.adding = true }, []string{"Cancel  esc", "Add  Enter"}, false},
		{"rename", func(m *Model) { m.renaming, m.renameKind = true, renameProfile }, []string{"Cancel  esc", "Save  Enter"}, false},
		{"palette", func(m *Model) { m.palette = true }, []string{"Close  esc", "Run  Enter"}, false},
	}
	for _, c := range cases {
		m := quitModel(0)
		c.setup(&m)
		if m.destructive() != c.bad {
			t.Errorf("%s: destructive %v, want %v", c.name, m.destructive(), c.bad)
		}
		out := m.render()
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: button %q missing:\n%s", c.name, w, out)
			}
		}
		// The rich modal draws the same words, filled rather than bracketed.
		rich := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
			WithSize(90, 26).WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
		rich.conn, rich.connMeta = m.conn, m.connMeta
		c.setup(&rich)
		if got := xansi.Strip(rich.render()); !strings.Contains(got, c.want[0]) {
			t.Errorf("%s: rich button %q missing:\n%s", c.name, c.want[0], got)
		}
	}
	// A read-only overlay has no buttons: it closes on any key and says so.
	m := quitModel(0)
	m.showHelp = true
	if len(m.buttons()) != 0 {
		t.Error("the help overlay grew buttons")
	}
}
