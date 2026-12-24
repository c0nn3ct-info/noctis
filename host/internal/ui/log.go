package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/present"
)

// The Log screen's window. A core's line is often longer than the terminal is
// wide, and what is cut off is its end, which is where the reason stands; so long
// lines go on to the next row. The view still moves by whole lines: its position
// is the first line shown, and only the lines on the screen are ever wrapped.

// logIndent is the columns before a line, and a line's continuation has two more.
const logIndent = 2

// logWrap is one line as rows no wider than w, broken at spaces, and inside a
// word that is wider than a row by itself, as an address can be.
func logWrap(line string, w int) []string {
	// A character takes at least as many bytes as columns, so a line of few bytes
	// needs no measuring.
	if len(line) <= w || present.Width(line) <= w {
		return []string{line}
	}
	w = maxInt(w-2, 1) // the continuation's own indent
	var rows []string
	row := ""
	for _, word := range strings.Fields(line) {
		if row != "" && present.Width(row)+1+present.Width(word) <= w {
			row += " " + word
			continue
		}
		if row != "" {
			rows = append(rows, row)
		}
		// Four bytes is the most a character takes, so a word of more than that a
		// column is too wide without being measured, which a long one is dear to.
		for len(word) > 4*w || present.Width(word) > w {
			head := present.TruncateWidth(word, w)
			if head == "" {
				break
			}
			rows = append(rows, head)
			word = word[len(head):]
		}
		row = word
	}
	if row != "" {
		rows = append(rows, row)
	}
	for i := 1; i < len(rows); i++ {
		rows[i] = "  " + rows[i]
	}
	return rows
}

// logW is the width of a log row.
func (m Model) logW() int { return maxInt(m.bodyWidth()-logIndent, 1) }

// logPage is how many rows of the log are on the screen.
func (m Model) logPage() int { return maxInt(m.visibleRows(), 1) }

// logBack is the line a page that ends just before line `end` begins with: as
// many whole lines as fit in it, and one at least.
func (m Model) logBack(lines []string, end int) int {
	w, room := m.logW(), m.logPage()
	start := end
	for start > 0 {
		if room -= len(logWrap(lines[start-1], w)); room < 0 && start < end {
			break
		}
		start--
	}
	return start
}

// logForward is the line after the last one a page beginning at start shows
// whole.
func (m Model) logForward(lines []string, start int) int {
	w, room := m.logW(), m.logPage()
	end := start
	for end < len(lines) {
		if room -= len(logWrap(lines[end], w)); room < 0 && end > start {
			break
		}
		end++
	}
	return end
}

// logStart is the first line the Log screen shows whole: the tail's while it
// follows, the held scroll position otherwise.
func (m Model) logStart() int {
	lines := m.logLines()
	tail := m.logBack(lines, len(lines))
	if m.logFollow {
		return tail
	}
	return clamp(m.logTop, 0, tail)
}

// logRow is one row of the log, and the tone of the line it belongs to.
type logRow struct {
	text string
	tone tone
}

// logRows is the rows on the screen. The last page has room left when a line
// before it is taller than that room; the end of that line fills it, so the view
// stays full and the newest line at the bottom.
func (m Model) logRows(n int) []logRow {
	lines, w := m.logLines(), m.logW()
	start := m.logStart()
	var out []logRow
	for i := start; i < len(lines) && len(out) < n; i++ {
		for _, r := range logWrap(lines[i], w) {
			out = append(out, logRow{r, logTone(lines[i])})
		}
	}
	if len(out) > n {
		if m.logFollow && start == len(lines)-1 {
			return out[len(out)-n:] // one line taller than the page: its end is the news
		}
		return out[:n]
	}
	for i := start - 1; i >= 0 && len(out) < n; i-- {
		rows := logWrap(lines[i], w)
		rows = rows[maxInt(len(rows)-(n-len(out)), 0):]
		above := make([]logRow, 0, n)
		for _, r := range rows {
			above = append(above, logRow{r, logTone(lines[i])})
		}
		out = append(above, out...)
	}
	return out
}

// navigateLog scrolls the Log screen. The log has no cursor — there is no row to
// act on — so the keys move the view itself: logTop is the first visible line.
// Any move up or back releases the follow, which is what "follow until a manual
// scroll" means (§5.14); End and G take it back to the tail and re-follow.
func (m Model) navigateLog(k tea.KeyPressMsg) Model {
	lines, at := m.logLines(), m.logStart()
	switch k.String() {
	case "up", "k":
		m.logTop, m.logFollow = at-1, false
	case "down", "j":
		m.logTop, m.logFollow = at+1, false
	case "pgup":
		m.logTop, m.logFollow = m.logBack(lines, at), false
	case "pgdown":
		m.logTop, m.logFollow = m.logForward(lines, at), false
	case "home", "g":
		m.logTop, m.logFollow = 0, false
	case "end", "G":
		m.logTop, m.logFollow = len(lines), true
	default:
		return m
	}
	m.clampLogTop()
	return m
}

// clampLogTop keeps the held scroll position inside the log, so a level change
// or an eviction cannot leave the view pointing past the end.
func (m *Model) clampLogTop() {
	if m.logFollow {
		return // the position is the tail's until something holds it
	}
	m.logTop = m.logStart()
}
