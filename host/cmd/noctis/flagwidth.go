package main

import (
	"os"
	"strconv"
	"strings"

	"noctis/internal/present"
)

// How wide is a flag? Every width table says a regional-indicator pair is two
// columns. Measured, three terminals on one machine disagreed with the table and
// with each other — and, worse, disagreed with themselves:
//
//	terminal        CSI 6n says   actually painted
//	Warp             2             2
//	macOS Terminal   2             1
//	PyCharm          4             1
//
// The split is not arbitrary. A terminal that lays a line out with the OS text
// shaper (CoreText, JetBrains' JediTerm) lets the font ligate RI+RI into one
// flag picture with a one-cell advance, and the rest of the line moves with it;
// its own grid still counts two, or four. A terminal drawing cell by cell puts
// the pair in the two cells it counted — which is what Warp does now that its
// font has no flag glyph and it falls back to two lettered tiles.
//
// So the number that matters is what is *painted*, and nothing reports it. A
// cursor-position probe was built and measured: it reads the grid, agreed with
// the paint in one terminal of three, and never told us anything the default did
// not. It was removed rather than kept as a signal that looks authoritative and
// is not.
//
// What is left is a short list of terminals known to shape rather than grid, and
// an override for everything else.

// flagWidthShaped is what a flag costs on a terminal that lets the font ligate
// it; flagWidthGrid is the width tables' answer, right for a cell-by-cell one.
const (
	flagWidthShaped = 1
	flagWidthGrid   = 2
)

// resolveFlagWidth settles what a flag costs before the interface draws.
func resolveFlagWidth() { present.SetFlagWidth(flagWidth(os.Getenv)) }

// flagWidth reads the answer out of the environment: the override first, then
// the terminals known to shape their lines, then the width tables.
func flagWidth(getenv func(string) string) int {
	if n, ok := flagWidthFromEnv(getenv("NOCTIS_FLAG_WIDTH")); ok {
		return n
	}
	if shapesLines(getenv) {
		return flagWidthShaped
	}
	return flagWidthGrid
}

// shapesLines reports whether this terminal is one of the two measured to hand
// a whole line to the system text shaper. The list is short and stays short:
// a terminal that is not on it and gets flags wrong is a NOCTIS_FLAG_WIDTH away
// from right, which is a better trade than guessing from $TERM.
func shapesLines(getenv func(string) string) bool {
	if getenv("TERM_PROGRAM") == "Apple_Terminal" {
		return true
	}
	// JediTerm — the terminal inside every JetBrains IDE — leaves TERM_PROGRAM
	// empty and names itself here.
	return strings.HasPrefix(getenv("TERMINAL_EMULATOR"), "JetBrains")
}

// flagWidthFromEnv reads an override. One and two are the only widths a flag can
// have; anything else is ignored rather than argued with.
func flagWidthFromEnv(v string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < flagWidthShaped || n > flagWidthGrid {
		return 0, false
	}
	return n, true
}
