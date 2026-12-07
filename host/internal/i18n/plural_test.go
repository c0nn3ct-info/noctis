package i18n

import (
	"strings"
	"testing"
)

// A count picks the form, not the message: English on one, Russian on the last
// two digits, and a locale with neither falls back rather than showing a key.
func TestPluralForms(t *testing.T) {
	c := New(map[string]map[string]string{
		Base: {"x.one": "{n} thing", "x.other": "{n} things", "bare": "{n} bare"},
		"ru": {"x.one": "{n} штука", "x.few": "{n} штуки", "x.many": "{n} штук"},
	})
	if got := c.N("x", 1); got != "1 thing" {
		t.Errorf("one = %q", got)
	}
	if got := c.N("x", 0); got != "0 things" {
		t.Errorf("zero = %q", got)
	}
	if got := c.N("x", 5); got != "5 things" {
		t.Errorf("many = %q", got)
	}
	// A key with no family renders rather than showing its own name.
	if got := c.N("bare", 3); got != "3 bare" {
		t.Errorf("bare = %q", got)
	}
	if got := c.N("missing", 3); !strings.HasPrefix(got, "[") {
		t.Errorf("a missing family = %q", got)
	}

	c.Use("ru")
	for _, tc := range []struct {
		n    int
		want string
	}{
		{1, "1 штука"}, {21, "21 штука"}, {2, "2 штуки"}, {24, "24 штуки"},
		{5, "5 штук"}, {11, "11 штук"}, {14, "14 штук"}, {111, "111 штук"},
		{-1, "-1 штука"}, {0, "0 штук"},
	} {
		if got := c.N("x", tc.n); got != tc.want {
			t.Errorf("ru %d = %q, want %q", tc.n, got, tc.want)
		}
	}
	// A form the locale lacks falls back to the base locale's other.
	c.Use("ru")
	if got := c.N("bare", 2); got != "2 bare" {
		t.Errorf("ru fallback = %q", got)
	}
	if got := base("ru-RU"); got != "ru" {
		t.Errorf("base = %q", got)
	}
}

// The pseudolocale expands and accents, leaves placeholders alone, and stays one
// column per glyph so a layout measured against it measures like a real one.
func TestPseudoLocale(t *testing.T) {
	src := map[string]string{
		"a": "Connect",
		"b": "Remove server «{name}»?",
		"c": "",
		"d": strings.Repeat("word ", 40),
	}
	got := PseudoLocale(src)
	if got["a"] == src["a"] {
		t.Error("the pseudolocale left a message untouched")
	}
	if !strings.Contains(got["a"], "Çóññéçṭ") {
		t.Errorf("accents = %q", got["a"])
	}
	// It grows by about half.
	if grew := len([]rune(got["a"])) - len([]rune(src["a"])); grew < 3 || grew > 6 {
		t.Errorf("%q grew by %d", got["a"], grew)
	}
	// A placeholder is copied exactly: substituting inside it would break the
	// substitution.
	if !strings.Contains(got["b"], "{name}") {
		t.Errorf("placeholder mangled: %q", got["b"])
	}
	if strings.Contains(got["b"], "{ñáṃé}") {
		t.Errorf("the placeholder was accented: %q", got["b"])
	}
	// An empty message stays empty rather than becoming pad.
	if got["c"] != "" {
		t.Errorf("empty = %q", got["c"])
	}
	// The pad is bounded: a long message does not double.
	if len([]rune(got["d"])) > len([]rune(src["d"]))+45 {
		t.Errorf("a long message grew by %d", len([]rune(got["d"]))-len([]rune(src["d"])))
	}
	// The shipped catalog carries it, and it is not English.
	if !Default.Use(Pseudo) {
		t.Fatal("the pseudolocale is not registered")
	}
	defer Default.Use(Base)
	if Default.T("tui.screen.servers") == English["tui.screen.servers"] {
		t.Error("the pseudolocale renders English")
	}
}
