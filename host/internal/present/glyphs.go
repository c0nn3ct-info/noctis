package present

// Glyphs are chosen before width is measured (§5.10): a check mark is one
// column in Unicode and four as "[OK]" in ASCII, and a layout that measured
// the Unicode form then rendered the ASCII one would misalign. A Glyphs value
// hands back the right form for the resolved mode; user data is never
// transliterated, only these fixed decorations.
type Glyphs struct{ ascii bool }

// NewGlyphs returns a glyph set for the mode.
func NewGlyphs(mode GlyphMode) Glyphs { return Glyphs{ascii: mode == GlyphASCII} }

// pick returns unicode unless the set is ASCII.
func (g Glyphs) pick(unicode, ascii string) string {
	if g.ascii {
		return ascii
	}
	return unicode
}

func (g Glyphs) OK() string       { return g.pick("\u2713", "[OK]") } // check mark
func (g Glyphs) Fail() string     { return g.pick("\u2717", "[X]") }  // ballot X
func (g Glyphs) Arrow() string    { return g.pick("\u2192", "->") }   // rightwards arrow
func (g Glyphs) Ellipsis() string { return g.pick("\u2026", "...") }  // horizontal ellipsis
func (g Glyphs) HLine() string    { return g.pick("\u2500", "-") }    // box drawing horizontal
func (g Glyphs) VLine() string    { return g.pick("\u2502", "|") }    // box drawing vertical

// ASCII reports whether the set uses ASCII forms.
func (g Glyphs) ASCII() bool { return g.ascii }
