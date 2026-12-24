package ui

import (
	"fmt"
	"strings"
	"testing"

	"noctis/internal/present"
)

func TestLogWrap(t *testing.T) {
	for _, c := range []struct {
		line string
		w    int
		want []string
	}{
		{"short", 10, []string{"short"}},
		{"exactly 10", 10, []string{"exactly 10"}},
		{"a line that goes on", 10, []string{"a line", "  that", "  goes on"}},
		{"see " + strings.Repeat("x", 20), 10, []string{"see", "  xxxxxxxx", "  xxxxxxxx", "  xxxx"}},
		{"сервер не ответил", 12, []string{"сервер не", "  ответил"}},
		{"日本語日本語", 5, []string{"日", "  本", "  語", "  日", "  本", "  語"}},
		{"日本", 1, []string{"日本"}}, // no row holds a character: the frame cuts it
	} {
		if got := logWrap(c.line, c.w); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%q at %d = %q, want %q", c.line, c.w, got, c.want)
		}
	}
}

// longLog is a log whose every third line takes several rows.
func longLog(n int) Model {
	m := logModel()
	for i := 0; i < n; i++ {
		line := fmt.Sprintf("INFO line %d.", i)
		if i%3 == 0 {
			line = fmt.Sprintf("ERROR line %d: %s end of %d.", i, strings.Repeat("a reason that goes on ", 9), i)
		}
		m.appendLog(line)
	}
	return m
}

// The end of a long line is where its reason stands, so it is on the screen; and
// the newest line is the last row whatever the lines before it take.
func TestLogShowsWholeLines(t *testing.T) {
	for _, prof := range []present.Profile{plainASCII, richDark} {
		for n := 10; n < 16; n++ {
			m := longLog(n)
			m.profile, m.rich, m.glyphs = prof, richFor(prof), present.NewGlyphs(prof.Glyphs)
			rows := m.logRows(m.logPage())
			if len(rows) != m.logPage() {
				t.Fatalf("%d lines fill %d rows of %d", n, len(rows), m.logPage())
			}
			last := rows[len(rows)-1].text
			if want := fmt.Sprintf(" %d.", n-1); !strings.HasSuffix(last, want) {
				t.Errorf("%d lines: the last row is %q", n, last)
			}
			for _, r := range rows {
				if present.Width(r.text) > m.logW() {
					t.Errorf("a row of %d columns in %d: %q", present.Width(r.text), m.logW(), r.text)
				}
			}
		}
	}
}

// Paging through goes over every line, in both directions.
func TestLogPagesOverEveryLine(t *testing.T) {
	const n = 60
	seen := func(m Model, into map[int]bool) {
		text := ""
		for _, r := range m.logRows(m.logPage()) {
			text += r.text + "\n"
		}
		for i := 0; i < n; i++ {
			if strings.Contains(text, fmt.Sprintf(" %d.", i)) {
				into[i] = true
			}
		}
	}
	m := longLog(n)
	back, forward := map[int]bool{}, map[int]bool{}
	seen(m, back)
	for i := 0; i < 40; i++ {
		m = m.navigateLog(keyPress("pgup"))
		seen(m, back)
	}
	if m.logStart() != 0 || len(back) != n {
		t.Errorf("up: stopped at %d, saw %d lines of %d", m.logStart(), len(back), n)
	}
	seen(m, forward)
	for i := 0; i < 40; i++ {
		m = m.navigateLog(keyPress("pgdown"))
		seen(m, forward)
	}
	if len(forward) != n {
		t.Errorf("down: saw %d lines of %d", len(forward), n)
	}
}

// A line taller than the page by itself: its end while the tail is followed, its
// beginning once the view is held.
func TestLogLineTallerThanThePage(t *testing.T) {
	m := logModel("INFO first", "ERROR start "+strings.Repeat("word ", 800)+"finish")
	if rows := m.logRows(m.logPage()); !strings.Contains(rows[len(rows)-1].text, "finish") {
		t.Errorf("following: %q", rows[len(rows)-1].text)
	}
	m = m.navigateLog(keyPress("down"))
	if rows := m.logRows(m.logPage()); !strings.HasPrefix(rows[0].text, "ERROR start") {
		t.Errorf("held: %q", rows[0].text)
	}
}
