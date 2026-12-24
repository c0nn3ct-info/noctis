package ui

import (
	"strings"
	"testing"

	"noctis/internal/present"
)

// Plain ASCII means the whole interface: every screen, layer and card state, with
// only what came from outside (a server's own name) left in its script.
func TestPlainASCIIIsASCII(t *testing.T) {
	for name, m := range goldenCases() {
		if !m.glyphs.ASCII() {
			continue
		}
		for _, ln := range strings.Split(m.render(), "\n") {
			for _, r := range ln {
				if r > 0x7e && !strings.ContainsRune(foreignInGoldens, r) {
					t.Errorf("%s: %q (%U) in %q", name, r, r, strings.TrimSpace(ln))
					break
				}
			}
		}
	}
}

// foreignInGoldens is what the golden frames' own data brings in: names a
// provider wrote.
const foreignInGoldens = "🇳🇱🇩🇪🇯🇵"

// Folding a finished frame must not move anything: every mark is replaced by as
// many columns as it took.
func TestASCIIMarksKeepTheWidth(t *testing.T) {
	for _, s := range []string{"a · b", "«x» — y", "Working…    ", "nl-amst…  12 ms", "a → b × c", "cut…"} {
		got := asciiMarks.Replace(s)
		if present.Width(got) != present.Width(s) {
			t.Errorf("%q became %q: %d columns, want %d", s, got, present.Width(got), present.Width(s))
		}
	}
	if got := asciiMarks.Replace("Working…    "); got != "Working...  " {
		t.Errorf("a sentence's ellipsis: %q", got)
	}
}

// A click on a key's written-out name presses the same key.
func TestASCIIKeyNamesAreClickable(t *testing.T) {
	m := base(plainASCII, 100, 24)
	lines := strings.Split(m.render(), "\n")
	row := len(lines) - 1
	col := strings.Index(lines[row], "Enter connect")
	if col < 0 {
		t.Fatalf("no Enter hint in %q", lines[row])
	}
	for x := col; x < col+len("Enter connect"); x++ {
		if k, ok := m.footerKeyAt(x); !ok || k.String() != "enter" {
			t.Fatalf("column %d of the hint presses %q (%v)", x, k.String(), ok)
		}
	}
}
