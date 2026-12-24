package ui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"noctis/internal/present"
)

// A text field with a real cursor. What was here before was a string with an
// underscore drawn after it: you could only ever type at the end, backspace was
// the only edit, and a pasted value had to be retyped to fix a character in the
// middle of it.
//
// Movement and deletion go by grapheme, not by rune (§5.11). A rune-wise
// backspace on "é" written as e + combining acute leaves the bare accent behind,
// and on a flag or a ZWJ emoji it leaves half a sequence — a field the user
// cannot repair by pressing backspace again, because each press breaks it
// further.
//
// The cursor is the terminal's own, put at the insertion point (§5.6). A drawn
// mark looks the same and is not: a screen magnifier follows the real cursor, a
// screen reader reads from it, and an input method opens its candidates there. A
// field therefore leaves an invisible marker where the cursor belongs, whatever
// box it is drawn into, and the frame gives the marker's place to the terminal.

// input is an editable single-line value.
type input struct {
	value  string
	cursor int  // insertion point, in runes
	masked bool // draw the value as stars (a credential)
}

// newInput starts a field with its value and the cursor at the end, where an
// editor is expected to resume.
func newInput(value string, masked bool) input {
	value = fieldText(value)
	return input{value: value, cursor: len([]rune(value)), masked: masked}
}

// bounds are the grapheme boundaries of the value, as rune offsets.
func (in input) bounds() []int {
	out := []int{0}
	pos := 0
	g := uniseg.NewGraphemes(in.value)
	for g.Next() {
		pos += len(g.Runes())
		out = append(out, pos)
	}
	return out
}

// prev is the boundary before the cursor, next the one after.
func (in input) prev() int {
	last := 0
	for _, b := range in.bounds() {
		if b >= in.cursor {
			break
		}
		last = b
	}
	return last
}

func (in input) next() int {
	for _, b := range in.bounds() {
		if b > in.cursor {
			return b
		}
	}
	return len([]rune(in.value))
}

// key applies one key press and reports whether the value changed, so a form
// can mark itself dirty on an edit but not on a cursor move.
func (in input) key(k tea.KeyPressMsg) (input, bool) {
	runes := []rune(in.value)
	switch k.String() {
	case "left", "ctrl+b":
		in.cursor = in.prev()
		return in, false
	case "right", "ctrl+f":
		in.cursor = in.next()
		return in, false
	case "home", "ctrl+a":
		in.cursor = 0
		return in, false
	case "end", "ctrl+e":
		in.cursor = len(runes)
		return in, false
	case "backspace", "ctrl+h":
		if in.cursor == 0 {
			return in, false
		}
		start := in.prev()
		in.value = string(append(append([]rune{}, runes[:start]...), runes[in.cursor:]...))
		in.cursor = start
		return in, true
	case "delete", "ctrl+d":
		if in.cursor >= len(runes) {
			return in, false
		}
		end := in.next()
		in.value = string(append(append([]rune{}, runes[:in.cursor]...), runes[end:]...))
		return in, true
	case "ctrl+u":
		// Clear to the start, the shell's own gesture for "start over".
		in.value = string(runes[in.cursor:])
		in.cursor = 0
		return in, true
	case "ctrl+k":
		in.value = string(runes[:in.cursor])
		return in, true
	}
	// A printable key inserts at the cursor. Shift is part of typing it, and so
	// are the locks: a terminal reports a capital letter with the key that made
	// it one.
	if k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModMeta|tea.ModSuper|tea.ModHyper) == 0 {
		return in.insert(k.Text)
	}
	return in, false
}

// maxPaste bounds what one paste may put into a field (§5.12: paste is limited
// by the size of the field). A subscription body or a page of links fits; a
// file dropped on the terminal by mistake does not become a field nobody can
// scroll through.
const maxPaste = 64 << 10

// paste puts a pasted block in at the cursor. It arrives whole rather than as
// key presses, line breaks and all: each run of whitespace becomes one space,
// so a column of share links lands as a row of them the add field can still
// split.
func (in input) paste(text string) (input, bool) {
	if len(text) > maxPaste {
		cut := maxPaste
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut-- // never leave half a character at the end
		}
		text = text[:cut]
	}
	return in.insert(strings.Join(strings.Fields(text), " "))
}

// insert puts text in at the cursor, as typing it would.
func (in input) insert(text string) (input, bool) {
	text = fieldText(text)
	if text == "" {
		return in, false
	}
	runes := []rune(in.value)
	tr := []rune(text)
	next := append(append(append([]rune{}, runes[:in.cursor]...), tr...), runes[in.cursor:]...)
	in.value = string(next)
	in.cursor += len(tr)
	return in, true
}

// cursorMark is where a field wants the cursor: characters with no width in any
// of the libraries that measure a frame. fieldText keeps them out of a value, so
// the only marker in a field is the field's own.
const cursorMark = "\u2060\u2063\u2060"

// fieldText is text as a field holds it: one line, no control sequences (§5.12),
// and none of the invisible separator the cursor's marker is made of.
func fieldText(s string) string { return strings.ReplaceAll(present.Line(s), "\u2063", "") }

// takeCursor finds the cursor's marker in a drawn frame, takes it out, and says
// where it was. ok is false for a frame with no field open.
func takeCursor(frame string) (clean string, x, y int, ok bool) {
	at := strings.Index(frame, cursorMark)
	if at < 0 {
		return frame, 0, 0, false
	}
	before := frame[:at]
	line := before[strings.LastIndexByte(before, '\n')+1:]
	return strings.ReplaceAll(frame, cursorMark, ""), lipgloss.Width(line), strings.Count(before, "\n"), true
}

// view renders the field to at most w columns, scrolled so the cursor stays in
// sight. One column is kept for the cursor to stand in after the last character.
func (in input) view(w int) string {
	runes := []rune(in.shown())
	cursor := in.cursor
	if cursor > len(runes) {
		cursor = len(runes)
	}
	left, right := string(runes[:cursor]), string(runes[cursor:])
	// Keep the cursor visible: drop from the left of the value, never from the
	// right, so what is being typed is what is shown.
	if avail := w - 1; avail > 0 {
		for present.Width(left)+present.Width(right) > avail {
			if lr := []rune(left); len(lr) > 0 {
				left = string(lr[1:])
				continue
			}
			rr := []rune(right)
			if len(rr) == 0 {
				break
			}
			right = string(rr[:len(rr)-1])
		}
	}
	return left + cursorMark + right
}

// shown is the value as drawn: stars for a masked field, so a credential is not
// left on screen behind whoever is standing there (§5.7).
func (in input) shown() string {
	if !in.masked {
		return in.value
	}
	return strings.Repeat("*", uniseg.GraphemeClusterCount(in.value))
}
