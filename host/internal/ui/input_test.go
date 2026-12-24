package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func typeInto(in input, s string) input {
	for _, r := range s {
		in, _ = in.key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return in
}

// The cursor is real: text goes in where it is, not only at the end.
func TestInputEditsAnywhere(t *testing.T) {
	in := newInput("abcd", false)
	if in.cursor != 4 {
		t.Fatalf("a new field starts the cursor at %d, want the end", in.cursor)
	}
	in, _ = in.key(keyPress("left"))
	in, _ = in.key(keyPress("left"))
	in = typeInto(in, "X")
	if in.value != "abXcd" {
		t.Errorf("insert at the cursor: %q", in.value)
	}
	in, _ = in.key(keyPress("home"))
	in = typeInto(in, "0")
	if in.value != "0abXcd" {
		t.Errorf("insert at the start: %q", in.value)
	}
	in, _ = in.key(keyPress("end"))
	in, _ = in.key(keyPress("backspace"))
	if in.value != "0abXc" {
		t.Errorf("backspace at the end: %q", in.value)
	}
	in, _ = in.key(keyPress("home"))
	in, _ = in.key(keyPress("delete"))
	if in.value != "abXc" {
		t.Errorf("delete at the start: %q", in.value)
	}
	// The shell's own line edits.
	in, _ = in.key(keyPress("end"))
	in, _ = in.key(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if in.value != "" {
		t.Errorf("ctrl+u did not clear to the start: %q", in.value)
	}
	in = typeInto(in, "keepdrop")
	for i := 0; i < 4; i++ {
		in, _ = in.key(keyPress("left"))
	}
	in, _ = in.key(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	if in.value != "keep" {
		t.Errorf("ctrl+k did not clear to the end: %q", in.value)
	}
	// Edits at the edges do nothing rather than panicking.
	in, changed := in.key(keyPress("home"))
	if changed {
		t.Error("a cursor move reported an edit")
	}
	if next, changed := in.key(keyPress("backspace")); changed || next.value != "keep" {
		t.Errorf("backspace at the start changed %q", next.value)
	}
	in, _ = in.key(keyPress("end"))
	if next, changed := in.key(keyPress("delete")); changed || next.value != "keep" {
		t.Errorf("delete at the end changed %q", next.value)
	}
	// A control key is not a character.
	if next, changed := in.key(tea.KeyPressMsg{Code: tea.KeyTab}); changed || next.value != "keep" {
		t.Errorf("tab typed itself: %q", next.value)
	}
}

// Deletion moves by grapheme: a flag is one press, not four, and never leaves
// half a sequence behind (§5.11).
func TestInputDeletesWholeGraphemes(t *testing.T) {
	in := newInput("ab🇮🇹", false)
	in, _ = in.key(keyPress("backspace"))
	if in.value != "ab" {
		t.Errorf("backspace over a flag left %q", in.value)
	}
	// A combining mark goes with its base letter.
	in = newInput("café", false)
	in, _ = in.key(keyPress("backspace"))
	if in.value != "caf" {
		t.Errorf("backspace over a combining mark left %q", in.value)
	}
	// Moving left over one steps the whole cluster.
	in = newInput("a🇮🇹b", false)
	in, _ = in.key(keyPress("left"))
	in, _ = in.key(keyPress("left"))
	in = typeInto(in, "X")
	if in.value != "aX🇮🇹b" {
		t.Errorf("left over a flag: %q", in.value)
	}
}

// A pasted control sequence never reaches the value (§5.12).
func TestInputSanitisesInput(t *testing.T) {
	in := newInput("", false)
	in, changed := in.key(tea.KeyPressMsg{Code: 'x', Text: "\x1b[31mred"})
	if !changed || strings.Contains(in.value, "\x1b") {
		t.Errorf("an escape sequence reached the value: %q", in.value)
	}
	// Text that sanitises to nothing is not an edit.
	if _, changed := in.key(tea.KeyPressMsg{Code: 'y', Text: "\x00"}); changed {
		t.Error("a control character counted as an edit")
	}
	if got := newInput("a\x1b[0mb", false).value; strings.Contains(got, "\x1b") {
		t.Errorf("the seed value was not sanitised: %q", got)
	}
}

// The view scrolls to keep the cursor visible and never overflows its width.
func TestInputViewWindowsAndMasks(t *testing.T) {
	in := newInput(strings.Repeat("x", 40), false)
	got := in.view(10)
	if present.Width(got) > 10 {
		t.Errorf("view %q is wider than its field", got)
	}
	if !strings.HasSuffix(got, cursorMark) {
		t.Errorf("the cursor is not visible at the end: %q", got)
	}
	in, _ = in.key(keyPress("home"))
	got = in.view(10)
	if !strings.HasPrefix(got, cursorMark) {
		t.Errorf("the cursor is not visible at the start: %q", got)
	}
	// A masked field shows stars, one per grapheme, never the value.
	secret := newInput("hunter2", true)
	if v := secret.view(20); strings.Contains(v, "hunter") || !strings.Contains(v, "*******") {
		t.Errorf("a masked field leaked its value: %q", v)
	}
	// A width with no room is not a panic.
	if got := in.view(0); got == "" && in.value != "" {
		t.Log("zero width renders nothing, which is fine")
	}
}

// Moving right, and the view when the value is shorter than the cursor claims.
func TestInputRightAndShortValue(t *testing.T) {
	in := newInput("ab🇮🇹c", false)
	in, _ = in.key(keyPress("home"))
	in, _ = in.key(keyPress("right"))
	in, _ = in.key(keyPress("right"))
	in, _ = in.key(keyPress("right")) // over the flag as one step
	in = typeInto(in, "X")
	if in.value != "ab🇮🇹Xc" {
		t.Errorf("right over a flag: %q", in.value)
	}
	// ctrl+f and ctrl+b are the same movement.
	in, _ = in.key(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	in, _ = in.key(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	if in.cursor == 0 {
		t.Error("ctrl+f/ctrl+b did not move")
	}
	// Right at the end stays at the end.
	in, _ = in.key(keyPress("end"))
	before := in.cursor
	in, _ = in.key(keyPress("right"))
	if in.cursor != before {
		t.Errorf("right past the end moved to %d", in.cursor)
	}
	// A masked view is windowed by graphemes, so a cursor past the stars still
	// renders rather than slicing out of range.
	secret := newInput("🇮🇹🇮🇹🇮🇹", true)
	if got := secret.view(4); present.Width(got) > 4 {
		t.Errorf("masked view %q is too wide", got)
	}
}

// The overlays share the widget, so a share link can be repaired in the middle
// rather than retyped, and a filter query edited rather than only appended to.
func TestOverlayFieldsEditInPlace(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}}))
	// Add: type, go back, fix.
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "vles://x")
	for i := 0; i < 5; i++ {
		m, _ = m.Update(keyPress("left"))
	}
	m = typeKeys(m, "s")
	if got := m.(Model).addInput.value; got != "vless://x" {
		t.Errorf("add field: %q", got)
	}
	m, _ = m.Update(keyPress("esc"))

	// The editor's rows are the same widget.
	m, cmd := m.Update(keyPress("e"))
	m, _ = m.Update(runCmd(cmd))
	m, _ = m.Update(keyPress("home"))
	m = typeKeys(m, "the ")
	if got := m.(Model).editFields[0].value.value; got != "the one" {
		t.Errorf("editor name row: %q", got)
	}
	m, _ = m.Update(keyPress("esc"))

	// Filter: backspace in the middle narrows differently from at the end.
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "onex")
	m, _ = m.Update(keyPress("left"))
	m, _ = m.Update(keyPress("backspace"))
	if got := m.(Model).filter; got != "onx" {
		t.Errorf("filter: %q", got)
	}
	if m.(Model).filterInput.value != m.(Model).filter {
		t.Error("the filter and its field disagree")
	}
	// Esc clears both.
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).filter != "" || m.(Model).filterInput.value != "" {
		t.Error("esc left the filter behind")
	}

	// Palette: the query is a field too.
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "sever")
	for i := 0; i < 3; i++ {
		m, _ = m.Update(keyPress("left"))
	}
	m = typeKeys(m, "r")
	if got := m.(Model).paletteInput.value; got != "server" {
		t.Errorf("palette query: %q", got)
	}
}

// Capitals are typed with Shift or under Caps Lock, and a terminal says so with
// the letter. A key held with Ctrl or Alt is a command, whatever it would type.
func TestInputTakesCapitals(t *testing.T) {
	in := newInput("", false)
	for _, k := range []tea.KeyPressMsg{
		{Code: 'h', ShiftedCode: 'H', Text: "H", Mod: tea.ModShift},
		{Code: 'o', Text: "o"},
		{Code: 'm', ShiftedCode: 'M', Text: "M", Mod: tea.ModCapsLock},
		{Code: '2', ShiftedCode: '@', Text: "@", Mod: tea.ModShift | tea.ModNumLock},
	} {
		in, _ = in.key(k)
	}
	if in.value != "HoM@" {
		t.Errorf("typed %q", in.value)
	}
	for _, mod := range []tea.KeyMod{tea.ModCtrl, tea.ModAlt, tea.ModAlt | tea.ModShift} {
		if next, changed := in.key(tea.KeyPressMsg{Code: 'z', Text: "z", Mod: mod}); changed {
			t.Errorf("a key with modifier %v typed %q", mod, next.value)
		}
	}
}
