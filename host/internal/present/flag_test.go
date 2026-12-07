package present

import "testing"

func TestLineKeepsEmoji(t *testing.T) {
	// Emoji carry meaning in subscription names, so Line keeps every glyph. What
	// it rewrites is invisible: joiners and redundant selectors, never a picture.
	for _, s := range []string{"🇮🇹 🎮 ⚡ ⭐ LTE", "🇳🇱 Torrent ✅", "Россия, Москва", "plain"} {
		if got := Line(s); got != s {
			t.Errorf("Line(%q) = %q, want unchanged", s, got)
		}
	}
}

func TestEmojiSlack(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"plain ascii", 0},
		{"Россия, Москва", 0},
		{"🇮🇹 LTE", 1},             // one flag
		{"🇮🇹 🎮 ⚡️ ⭐️ LTE", 4},     // flag + three emoji
		{"🇷🇺 [🇺🇸 US ⇄ 🇫🇷 FR]", 3}, // three flags, the arrow is not counted
		{"Torrent ✅", 1},
	}
	for _, c := range cases {
		if got := EmojiSlack(c.in); got != c.want {
			t.Errorf("EmojiSlack(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestLineUnjoinsEmojiZWJ(t *testing.T) {
	// A composed emoji is one grapheme two columns wide by the width tables, but
	// a terminal without the composed glyph draws its parts and spends four. Line
	// unjoins it so what noctis measures is what every terminal draws.
	cases := []struct {
		in, want  string
		wantWidth int
	}{
		{"🏴‍☠️ c0nn3ct.xyz", "🏴☠ c0nn3ct.xyz", 15},
		{"👨‍👩‍👧", "👨👩👧", 6},
		{"🇺🇸 US", "🇺🇸 US", 5}, // a flag is a pair, not a join: untouched
	}
	for _, c := range cases {
		got := Line(c.in)
		if got != c.want {
			t.Errorf("Line(%q) = %q, want %q", c.in, got, c.want)
		}
		if w := Width(got); w != c.wantWidth {
			t.Errorf("Width(Line(%q)) = %d, want %d", c.in, w, c.wantWidth)
		}
	}
}

func TestLineKeepsScriptZWJ(t *testing.T) {
	// ZWJ joins letters in Indic and Arabic scripts, where dropping it changes
	// the text; only emoji clusters are unjoined.
	for _, s := range []string{"क‍ष", "ل‍ا"} {
		if got := Line(s); got != s {
			t.Errorf("Line(%q) = %q, want unchanged", s, got)
		}
	}
}

func TestLineDropsVariationSelector(t *testing.T) {
	// A two-codepoint cluster is the shape terminals get wrong; reduced to its
	// base it is one codepoint, drawn at the width it reports. The selector
	// chooses a presentation, not a glyph, so no picture is lost.
	cases := []struct {
		in, want  string
		wantWidth int
	}{
		{"⭐️ Бельгия", "⭐ Бельгия", 10},
		{"🇳🇱 ⚡️ ⭐️ Норвегия", "🇳🇱 ⚡ ⭐ Норвегия", 17},
		{"☠️", "☠", 1},
		{"⬇️ Быстрые", "⬇ Быстрые", 9},
	}
	for _, c := range cases {
		got := Line(c.in)
		if got != c.want {
			t.Errorf("Line(%q) = %q, want %q", c.in, got, c.want)
		}
		if w := Width(got); w != c.wantWidth {
			t.Errorf("Width(Line(%q)) = %d, want %d", c.in, w, c.wantWidth)
		}
	}
}

func TestWidthCountsFlagAsOneColumn(t *testing.T) {
	// A terminal that answered "one column" is taken at its word, everywhere a
	// width is measured — that is what keeps a table's columns under their
	// headers on the terminals that draw a flag as a single glyph.
	SetFlagWidth(1)
	defer SetFlagWidth(0)
	cases := []struct {
		in   string
		want int
	}{
		{"🇺🇸", 1},
		{"🇺🇸 US", 4},
		{"🇫🇷 FR via 🇷🇺 RU", 13},
		{"🇷🇺 [🇺🇸 US ⇄ 🇫🇷 FR] • No Ads", 24},
		{"⭐ ⚡ 🎮", 8}, // single-codepoint emoji keep their two columns
		{"東京", 4},    // and so does CJK
		{"ascii", 5},
		{"🇺", 2}, // a lone indicator is not a flag; uniseg's answer stands
	}
	for _, c := range cases {
		if got := Width(c.in); got != c.want {
			t.Errorf("Width(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestTruncateWidthCountsFlagAsOneColumn(t *testing.T) {
	// TruncateWidth must read the same ruler as Width, or a cell would be cut to
	// a width its own padding then disagrees with.
	SetFlagWidth(1)
	defer SetFlagWidth(0)
	if got := TruncateWidth("🇺🇸 US via 🇷🇺 RU", 4); got != "🇺🇸 US" {
		t.Errorf("TruncateWidth = %q, want %q", got, "🇺🇸 US")
	}
	if got := Width(TruncateWidth("🇷🇺 [🇺🇸 US ⇄ 🇫🇷 FR]", 10)); got > 10 {
		t.Errorf("truncated to %d columns, want at most 10", got)
	}
}
