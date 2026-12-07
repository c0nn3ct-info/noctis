package present

import "testing"

func TestWidthAndGraphemes(t *testing.T) {
	if Width("abc") != 3 {
		t.Errorf("ascii width = %d", Width("abc"))
	}
	// Two CJK ideographs are two columns each.
	if w := Width("\u4e16\u754c"); w != 4 {
		t.Errorf("cjk width = %d, want 4", w)
	}
	if g := Graphemes("\u4e16\u754c"); g != 2 {
		t.Errorf("cjk graphemes = %d, want 2", g)
	}
}

func TestLabel(t *testing.T) {
	// Sanitises then caps at grapheme clusters.
	if got := Label("\x1b[31mred", 0); got != "red" {
		t.Errorf("label = %q", got)
	}
	if got := Label("hello", 3); got != "hel" {
		t.Errorf("label = %q", got)
	}
	if got := Label("hi", 10); got != "hi" {
		t.Errorf("label = %q", got)
	}
}

func TestTruncateGraphemes(t *testing.T) {
	if got := TruncateGraphemes("hello", 2); got != "he" {
		t.Errorf("got %q", got)
	}
	if got := TruncateGraphemes("hello", 0); got != "" {
		t.Errorf("got %q", got)
	}
	if got := TruncateGraphemes("hi", 9); got != "hi" {
		t.Errorf("got %q", got)
	}
}

func TestTruncateWidth(t *testing.T) {
	// A wide character is never split: at width 3 only the first fits.
	if got := TruncateWidth("\u4e16\u754c", 3); got != "\u4e16" {
		t.Errorf("got %q", got)
	}
	if got := TruncateWidth("\u4e16\u754c", 4); got != "\u4e16\u754c" {
		t.Errorf("got %q", got)
	}
	if got := TruncateWidth("abc", 0); got != "" {
		t.Errorf("got %q", got)
	}
	if got := TruncateWidth("abc", 9); got != "abc" {
		t.Errorf("got %q", got)
	}
}

func TestFlagWidthDefaultsToTheWidthTables(t *testing.T) {
	defer SetFlagWidth(0)
	SetFlagWidth(0)
	if got := FlagWidth(); got != 2 {
		t.Errorf("FlagWidth = %d, want the tables' 2 until a terminal says otherwise", got)
	}
	if got := Width("🇺🇸 US"); got != 5 {
		t.Errorf("Width = %d, want 5", got)
	}
}

func TestFlagWidthFollowsTheTerminal(t *testing.T) {
	defer SetFlagWidth(0)
	SetFlagWidth(1)
	if got := Width("🇫🇷 FR via 🇷🇺 RU"); got != 13 {
		t.Errorf("Width at one column a flag = %d, want 13", got)
	}
	if got := TruncateWidth("🇺🇸 US via 🇷🇺 RU", 4); got != "🇺🇸 US" {
		t.Errorf("TruncateWidth = %q, want %q", got, "🇺🇸 US")
	}
	SetFlagWidth(2)
	if got := Width("🇫🇷 FR via 🇷🇺 RU"); got != 15 {
		t.Errorf("Width at two columns a flag = %d, want 15", got)
	}
}

func TestSetFlagWidthIgnoresNonsense(t *testing.T) {
	defer SetFlagWidth(0)
	SetFlagWidth(1)
	for _, n := range []int{-1, 3, 99} {
		SetFlagWidth(n)
		if got := FlagWidth(); got != 1 {
			t.Errorf("SetFlagWidth(%d) changed the width to %d; a misread reply must be ignored", n, got)
		}
	}
}
