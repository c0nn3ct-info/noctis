package present

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLinePlain(t *testing.T) {
	if got := Line("hello world"); got != "hello world" {
		t.Errorf("got %q", got)
	}
}

func TestLineStripsSequences(t *testing.T) {
	cases := map[string]string{
		"\x1b[31mred\x1b[0m":        "red",
		"\x1b]0;title\x07after":     "after",
		"\x1b]0;title\x1b\\after":   "after",
		"\x1bPq...data...\x1b\\end": "end",
		"\x1b_apc\x1b\\z":           "z",
		"\x1b^pm\x1b\\z":            "z",
		"\x1bXsos\x1b\\z":           "z",
		"\x1bc":                     "",
		"a\x1b":                     "a",
		"a\tb":                      "a b",
		"a\r\nb":                    "ab",
		"a\x00b\x07c":               "abc",
		"a\x7fb":                    "ab",
		"a\u0085b":                  "ab",
		"\u202eevil":                "evil",
		"\u2066iso\u2069":           "iso",
	}
	for in, want := range cases {
		if got := Line(in); got != want {
			t.Errorf("Line(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLineInvalidUTF8(t *testing.T) {
	got := Line("a\xffb")
	if got != "a\ufffdb" {
		t.Errorf("got %q", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("output is not valid UTF-8: %q", got)
	}
}

func TestLineCSIAbortedByControl(t *testing.T) {
	if got := Line("\x1b[3\x07X"); got != "X" {
		t.Errorf("got %q", got)
	}
}

func TestBlockKeepsLinesAndCaps(t *testing.T) {
	text, dropped := Block("one\ntwo\nthree\nfour", 2)
	if text != "one\ntwo" || dropped != 2 {
		t.Errorf("text %q dropped %d", text, dropped)
	}
	text, dropped = Block("a\x1b[31m\nb", 0)
	if text != "a\nb" || dropped != 0 {
		t.Errorf("text %q dropped %d", text, dropped)
	}
}

func TestLogLineTruncates(t *testing.T) {
	long := strings.Repeat("x", 100)
	got, truncated := LogLine(long, 10)
	if !truncated || len(got) != 10 {
		t.Errorf("got %d bytes, truncated=%v", len(got), truncated)
	}
	if got, truncated := LogLine("short", 100); truncated || got != "short" {
		t.Errorf("short: %q %v", got, truncated)
	}
}

func TestLogLineTruncatesOnRuneBoundary(t *testing.T) {
	s := "a" + strings.Repeat("\u00e9", 20)
	got, _ := LogLine(s, 4)
	if !utf8.ValidString(got) {
		t.Errorf("cut produced invalid UTF-8: %q", got)
	}
}

func TestStreamCarriesSplitEscape(t *testing.T) {
	s := NewStream()
	out := s.Write([]byte("\x1b[3"))
	out += s.Write([]byte("1mABC"))
	out += s.Flush()
	if out != "ABC" {
		t.Errorf("got %q", out)
	}
}

func TestStreamCarriesSplitRune(t *testing.T) {
	s := NewStream()
	out := s.Write([]byte{0xc3})
	out += s.Write([]byte{0xa9, 'z'})
	out += s.Flush()
	if out != "\u00e9z" {
		t.Errorf("got %q", out)
	}
}

func TestStreamAbandonsRunawayEscape(t *testing.T) {
	s := NewStream()
	s.Write(append([]byte("\x1b]0;"), []byte(strings.Repeat("A", maxUnfinished+50))...))
	out := s.Write([]byte("clean"))
	out += s.Flush()
	if !strings.Contains(out, "clean") {
		t.Errorf("runaway escape swallowed later text: %q", out)
	}
}

func TestStreamKeepsLFWhenAsked(t *testing.T) {
	s := NewLogStream()
	out := s.Write([]byte("a\nb"))
	out += s.Flush()
	if out != "a\nb" {
		t.Errorf("got %q", out)
	}
}

func TestFlushDropsLoneEscape(t *testing.T) {
	s := NewStream()
	s.Write([]byte("ok\x1b"))
	if out := s.Flush(); out != "" {
		t.Errorf("flush = %q", out)
	}
}

func TestFlushEmpty(t *testing.T) {
	s := NewStream()
	if out := s.Flush(); out != "" {
		t.Errorf("flush = %q", out)
	}
}

func FuzzLine(f *testing.F) {
	seeds := []string{"", "hello", "\x1b[31mred\x1b[0m", "\x1b]0;t\x07", "\xff\xfe", "a\tb\nc", "\u202eX", "\x1bP\x1b\\"}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := Line(s)
		if !utf8.ValidString(out) {
			t.Fatalf("invalid UTF-8 out of %q: %q", s, out)
		}
		for _, r := range out {
			if r == 0x1b || r == 0x7f || (r < 0x20 && r != '\n') || (r >= 0x80 && r <= 0x9f) {
				t.Fatalf("control %U survived from %q: %q", r, s, out)
			}
			if dropRune(r) {
				t.Fatalf("dropped rune %U survived from %q", r, s)
			}
		}
		if strings.ContainsRune(out, '\n') {
			t.Fatalf("Line kept a newline: %q", out)
		}
		if again := Line(out); again != out {
			t.Fatalf("not idempotent: %q -> %q -> %q", s, out, again)
		}
	})
}

func FuzzStreamNoControls(f *testing.F) {
	f.Add("\x1b[31mred\x1b[0m plain \xff text", 3)
	f.Fuzz(func(t *testing.T, s string, chunk int) {
		if chunk < 1 {
			chunk = 1
		}
		st := NewLogStream()
		var b strings.Builder
		data := []byte(s)
		for i := 0; i < len(data); i += chunk {
			end := i + chunk
			if end > len(data) {
				end = len(data)
			}
			b.WriteString(st.Write(data[i:end]))
		}
		b.WriteString(st.Flush())
		out := b.String()
		if !utf8.ValidString(out) {
			t.Fatalf("stream produced invalid UTF-8 from %q chunk %d: %q", s, chunk, out)
		}
		for _, r := range out {
			if r == 0x1b || (r >= 0x80 && r <= 0x9f) || dropRune(r) {
				t.Fatalf("stream leaked %U from %q chunk %d", r, s, chunk)
			}
		}
	})
}

func TestLineMoreEdges(t *testing.T) {
	cases := map[string]string{
		"\x1b]0;t\x1bZ":  "",   // OSC then ESC that is not ST, then more -> unterminated, dropped
		"\u200ea\u061cb": "ab", // LRM and ALM bidi marks
		"\x1b]0;t\x1b":   "",   // OSC ending on a lone ESC at end of input
	}
	for in, want := range cases {
		if got := Line(in); got != want {
			t.Errorf("Line(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBlockUnderCap(t *testing.T) {
	text, dropped := Block("a\nb", 5)
	if text != "a\nb" || dropped != 0 {
		t.Errorf("text %q dropped %d", text, dropped)
	}
}
