package ui

import "strings"

// Symbols set to plain ASCII is a promise about the whole screen, made for a
// terminal or a screen reader that spells out anything else. The rules and marks
// were already drawn from an ASCII set; the punctuation in the words and the
// names of the keys go through here.

// asciiMarks replaces the interface's punctuation column for column, so it can
// run on a finished frame: no width changes, and no click target moves. A name
// from a subscription keeps its own script; only these marks are folded in it.
// An ellipsis with room after it, as at the end of a sentence, is written out; one
// that marks a cut name in a column has none and becomes a tilde. The chart's bars
// become the usual ramp from thin to dense.
var asciiMarks = strings.NewReplacer("…   ", "... ", "…", "~",
	"·", "-", "«", `"`, "»", `"`, "—", "-", "→", ">", "×", "x",
	"▼", "v", "▲", "^", "▪", "*",
	"▁", ".", "▂", ":", "▃", "-", "▄", "=", "▅", "+", "▆", "*", "▇", "%", "█", "#")

// asciiKeys names the keys a glyph stands for. These get wider, so they are
// replaced before anything is measured.
var asciiKeys = strings.NewReplacer("↵", "Enter", "↑↓", "arrows", "←→", "arrows", "→", "right", "←", "left")

// keyName is a key as this terminal can show it.
func (m Model) keyName(s string) string {
	if m.glyphs.ASCII() {
		return asciiKeys.Replace(s)
	}
	return s
}
