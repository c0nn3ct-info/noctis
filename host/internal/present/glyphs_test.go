package present

import "testing"

func TestGlyphsUnicode(t *testing.T) {
	g := NewGlyphs(GlyphUnicode)
	if g.ASCII() {
		t.Error("unicode set reports ascii")
	}
	cases := map[string]string{
		g.OK(): "\u2713", g.Fail(): "\u2717", g.Arrow(): "\u2192",
		g.Ellipsis(): "\u2026", g.HLine(): "\u2500", g.VLine(): "\u2502",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("glyph = %q, want %q", got, want)
		}
	}
}

func TestGlyphsASCII(t *testing.T) {
	g := NewGlyphs(GlyphASCII)
	if !g.ASCII() {
		t.Error("ascii set reports unicode")
	}
	want := []string{"[OK]", "[X]", "->", "...", "-", "|"}
	got := []string{g.OK(), g.Fail(), g.Arrow(), g.Ellipsis(), g.HLine(), g.VLine()}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ascii glyph %d = %q, want %q", i, got[i], want[i])
		}
	}
}
