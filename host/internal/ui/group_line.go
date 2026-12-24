package ui

import (
	"regexp"
	"strings"
	"time"

	"noctis/internal/present"
)

// The line over the server table: how the subscription on the screen is doing —
// what is left of its traffic and its time, when it was last fetched, or why the
// last fetch failed. The panel sends all of it with every refresh and the
// interface used to show none of it, so a subscription that had run out looked
// like a list of servers that had stopped working.
//
// On a terminal too narrow for the left pane this line is also the only thing
// that says which group the table is, so there it leads with the name and the
// group's place among the others.

// groupPart is one clause of the line.
type groupPart struct {
	text string
	tone tone
}

// groupLine is the line at width w.
func (m Model) groupLine(w int, split bool) string {
	parts := m.groupParts(split)
	line, used := " ", 1
	for i, p := range parts {
		sep := ""
		if i > 0 {
			sep = " · "
		}
		if n := present.Width(sep + p.text); used+n <= w {
			line += m.paint(toneDim, sep) + m.paint(p.tone, p.text)
			used += n
			continue
		}
		if i == 0 {
			line += m.paint(p.tone, truncEllipsis(p.text, w-used))
		}
		break // whole clauses only: the ones that matter most come first
	}
	return line
}

// groupParts is the line's clauses, the ones that must not be dropped first.
func (m Model) groupParts(split bool) []groupPart {
	subs := m.subscriptions()
	var out []groupPart
	if len(subs) == 0 {
		return nil
	}
	i := clamp(m.subCursor, 0, len(subs)-1)
	if !split {
		name := present.Line(subs[i].name)
		if len(subs) > 1 {
			name = "< " + name + " > " + itoaRich(i+1) + "/" + itoaRich(len(subs))
		}
		out = append(out, groupPart{name, toneStrong})
	}
	if m.filter != "" {
		// What the search came to is what this line is read for while one is on. The
		// other groups have their own counts in the left pane, when there is one.
		out = append(out, groupPart{m.cat.N("tui.group.found", subs[i].count, "found", subs[i].found), toneText})
		if n := m.foundElsewhere(); n > 0 && !split {
			out = append(out, groupPart{m.cat.T("tui.group.elsewhere", "n", n), toneText})
		}
	}
	if m.sortLatency {
		out = append(out, groupPart{m.cat.T("tui.group.sorted"), toneDim})
	}
	count := func() []groupPart {
		if m.filter != "" {
			return out // said already
		}
		return append(out, groupPart{m.cat.N("tui.group.count", subs[i].count), toneDim})
	}
	sum, ok := m.subSummary()
	if !ok {
		return count()
	}
	if e := sum.LastError; e != nil && sum.LastAttemptAt >= sum.LastSucceededAt {
		text := m.cat.T("tui.group.failed")
		if e.Message != "" {
			text = m.cat.T("tui.group.failedWhy", "error", withoutAddress(present.Line(e.Message)))
		}
		out = append(out, groupPart{text, toneBad})
	}
	if u := sum.Usage; u != nil {
		if p, ok := m.usagePart(u.Upload+u.Download, u.Total); ok {
			out = append(out, p)
		}
		if p, ok := m.expiryPart(u.Expire); ok {
			out = append(out, p)
		}
	}
	if d, ok := m.since(unixTime(sum.LastSucceededAt)); ok {
		out = append(out, groupPart{m.cat.T("tui.group.updated", "age", m.fmtAgo(d)), toneDim})
	}
	return count()
}

// requestAddress is how net/http opens a transport error: the method and the full
// address, quoted.
var requestAddress = regexp.MustCompile(`[A-Z][a-z]+ "[a-z]+://[^"]*": `)

// withoutAddress drops the address from a stored error. A subscription's address
// is its password; messages are stored without it now, and ones stored by an
// earlier version are still in the library until the next refresh.
func withoutAddress(s string) string { return requestAddress.ReplaceAllString(s, "") }

// usagePart is the traffic used, of the allowance where there is one. The last
// tenth of it is worth noticing, and so is none left.
func (m Model) usagePart(used, total int64) (groupPart, bool) {
	switch {
	case total <= 0 && used <= 0:
		return groupPart{}, false
	case total <= 0:
		return groupPart{m.cat.T("tui.group.used", "used", fmtBytes(used)), toneDim}, true
	}
	p := groupPart{m.cat.T("tui.group.usedOf", "used", fmtBytes(used), "total", fmtBytes(total)), toneDim}
	switch {
	case used >= total:
		p.tone = toneBad
	case used >= total-total/10:
		p.tone = toneWarn
	}
	return p, true
}

// expiryPart is how long the subscription has left. Whole days are the unit it is
// sold in; the last three stand out.
func (m Model) expiryPart(at int64) (groupPart, bool) {
	if at <= 0 || m.now.IsZero() {
		return groupPart{}, false
	}
	left := unixTime(at).Sub(m.now)
	switch days := int(left.Hours() / 24); {
	case left <= 0:
		return groupPart{m.cat.T("tui.group.expired"), toneBad}, true
	case days < 1:
		return groupPart{m.cat.T("tui.group.expiresToday"), toneBad}, true
	case days <= 3:
		return groupPart{m.cat.N("tui.group.daysLeft", days), toneWarn}, true
	default:
		return groupPart{m.cat.N("tui.group.daysLeft", days), toneDim}, true
	}
}

// unixTime is a stored timestamp, the zero time when there is none.
func unixTime(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// fmtAge is how long something has lasted, in the largest units that still say
// something. It moves once a minute at most: a figure that ticks over every few
// seconds in the corner of the eye is a distraction, not information.
func (m Model) fmtAge(d time.Duration) string {
	mins := int(d.Minutes())
	switch {
	case mins < 1:
		return m.cat.T("tui.age.now")
	case mins < 60:
		return m.cat.T("tui.age.min", "n", mins)
	case mins < 24*60:
		return m.cat.T("tui.age.hour", "h", mins/60, "m", mins%60)
	}
	return m.cat.T("tui.age.day", "d", mins/(24*60), "h", mins/60%24)
}

// fmtAgo is how long ago something happened, one unit of it.
func (m Model) fmtAgo(d time.Duration) string {
	mins := int(d.Minutes())
	switch {
	case mins < 1:
		return m.cat.T("tui.ago.now")
	case mins < 60:
		return m.cat.T("tui.ago.min", "n", mins)
	case mins < 24*60:
		return m.cat.T("tui.ago.hour", "n", mins/60)
	}
	return m.cat.N("tui.ago.day", mins/(24*60))
}

// welcomeLines is the servers screen with an empty library: what to do, in the
// order to do it. It is the first thing a new reader sees, so each step names its
// key and says what happens, and none of them sends the reader to another
// program.
func (m Model) welcomeLines(w int) []string {
	out := []string{"", "  " + m.paint(toneStrong, m.cat.T("tui.empty.servers")), ""}
	const keyW = 8
	for _, step := range [][2]string{
		{"a", "tui.welcome.add"}, {"f", "tui.welcome.choose"}, {"↵", "tui.welcome.connect"},
	} {
		for i, ln := range wrapWidth(m.cat.T(step[1]), w-keyW-2) {
			key := strings.Repeat(" ", keyW)
			if i == 0 {
				key = "  " + m.paint(toneKey, padCol(m.keyName(step[0]), keyW-2, false))
			}
			out = append(out, key+m.paint(toneText, ln))
		}
	}
	out = append(out, "")
	for _, key := range []string{"tui.welcome.paste", "tui.welcome.source"} {
		for _, ln := range wrapWidth(m.cat.T(key), w-4) {
			out = append(out, "  "+m.paint(toneDim, ln))
		}
	}
	return out
}
