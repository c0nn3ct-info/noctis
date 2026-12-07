package present

import (
	"strings"
	"sync/atomic"

	"github.com/rivo/uniseg"
)

// Width is the number of terminal columns text occupies, counted by grapheme
// cluster and east-asian width, with one correction the tables get wrong (see
// clusterWidth). It assumes the text is already sanitised — a control sequence
// would make a column count meaningless.
func Width(s string) int {
	// Only a flag needs the per-cluster walk; without one, uniseg is both right
	// and quicker. Regional indicators are the only three-byte prefix to look
	// for, and most names have none.
	if !strings.Contains(s, riPrefix) {
		return uniseg.StringWidth(s)
	}
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		w += clusterWidth(g)
	}
	return w
}

// clusterWidth is the columns one grapheme cluster occupies. It is uniseg's
// answer everywhere except a flag.
//
// A regional-indicator pair is the one grapheme terminals genuinely disagree
// about, and not one of them is simply wrong — it follows from how the line is
// laid out. A terminal that hands the line to the system text shaper lets the
// font ligate RI+RI into one flag picture one column wide; a terminal drawing
// cell by cell spends the two its grid counted. Measured both ways in the same
// terminal either side of a font change.
//
// So there is no right constant, and no query returns it: what a terminal
// reports for a flag is its grid, which is not what it paints. FlagWidth is
// therefore settled from the environment before the interface draws — see
// cmd/noctis/flagwidth.go, which carries the measurements.
func clusterWidth(g *uniseg.Graphemes) int {
	if rs := g.Runes(); len(rs) == 2 && isRegionalIndicator(rs[0]) && isRegionalIndicator(rs[1]) {
		return FlagWidth()
	}
	return g.Width()
}

// flagCols is what a flag costs. It is set once, before the interface draws, and
// read from every render, so it is atomic rather than a plain int.
var flagCols atomic.Int32

// FlagWidth is the columns a flag occupies: two until a terminal says otherwise.
func FlagWidth() int {
	if n := flagCols.Load(); n > 0 {
		return int(n)
	}
	return 2
}

// SetFlagWidth records what this terminal spends on a flag. One and two are the
// only answers it can have; anything else is ignored, so a bad value leaves the
// width tables' answer standing. Zero restores it.
func SetFlagWidth(n int) {
	if n < 0 || n > 2 {
		return
	}
	flagCols.Store(int32(n))
}

// isRegionalIndicator reports whether r is one half of a flag.
func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// riPrefix is the three UTF-8 bytes every regional indicator starts with, so a
// string can be skipped without decoding it.
const riPrefix = "\xf0\x9f\x87"

// Graphemes counts grapheme clusters — user-perceived characters — which is the
// unit the plan bounds a label by, not bytes or runes.
func Graphemes(s string) int { return uniseg.GraphemeClusterCount(s) }

// Label sanitises a name to a single line and caps it at maxGraphemes grapheme
// clusters (0 means no cap), the derived representation a label is shown and
// stored as — never its identity.
func Label(s string, maxGraphemes int) string {
	s = Line(s)
	if maxGraphemes <= 0 {
		return s
	}
	return TruncateGraphemes(s, maxGraphemes)
}

// TruncateGraphemes returns the first n grapheme clusters of s.
func TruncateGraphemes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	g := uniseg.NewGraphemes(s)
	end := 0
	for g.Next() {
		if count == n {
			return s[:end]
		}
		_, to := g.Positions()
		end = to
		count++
	}
	return s
}

// TruncateWidth returns the longest prefix of s whose width is at most w
// columns, by grapheme cluster so a wide character is never split.
func TruncateWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	used := 0
	g := uniseg.NewGraphemes(s)
	end := 0
	for g.Next() {
		cw := clusterWidth(g)
		if used+cw > w {
			return s[:end]
		}
		used += cw
		_, to := g.Positions()
		end = to
	}
	return s
}
