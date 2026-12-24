package ui

import "noctis/internal/present"

// A screen with nothing on it says what to do about it, the way aria2t's
// welcome panel does: a title, then a sentence or two naming the key that fills
// it. A bare dim line of prose is a dead end — it tells the reader the list is
// empty, which they can already see.
//
// The panel aria2t draws around its welcome is deliberately not copied: a box
// inside the work area would sit right after content that can carry flags and
// emoji, and a terminal that draws those wider than they measure shoves the
// border out of line (TUI-HANDOFF §7). The rules the rich frame already draws do
// the framing, and the sentences wrap to the width instead of being cut at it.

// emptyState is a screen's nothing-here message, already resolved: a title and
// the sentences under it.
type emptyState struct {
	title string
	body  []string
}

// nothing builds an empty state from catalog keys.
func (m Model) nothing(titleKey string, bodyKeys ...string) emptyState {
	e := emptyState{title: m.cat.T(titleKey)}
	for _, k := range bodyKeys {
		e.body = append(e.body, m.cat.T(k))
	}
	return e
}

// emptyLines lays an empty state out at width w: a blank line, the title, a blank
// line, then the body wrapped to fit. The width is the pane's, not the frame's —
// the servers screen shows an empty state inside its right pane, and wrapping to
// the whole frame there would put the wrap in the wrong place.
func (m Model) emptyLines(w int, e emptyState) []string {
	if w -= 2; w < 8 {
		w = 8
	}
	out := []string{"", "  " + m.paint(toneStrong, present.TruncateWidth(e.title, w)), ""}
	for _, s := range e.body {
		for _, ln := range wrapWidth(s, w) {
			out = append(out, "  "+m.paint(toneText, ln))
		}
	}
	return out
}

// emptyGroupState is what the servers pane says with nothing in it: a filter
// that matches nothing is a different thing from a subscription with no
// servers, and the reader needs to know which they are looking at.
func (m Model) emptyGroupState() emptyState {
	if m.filter != "" {
		if n := m.foundElsewhere(); n > 0 {
			where := "tui.empty.filter.toNext"
			if m.serversSplit() {
				where = "tui.empty.filter.toPane"
			}
			return emptyState{
				title: m.cat.T("tui.empty.filter.here", "query", present.Line(m.filter)),
				body:  []string{m.cat.N("tui.empty.filter.elsewhere", n) + " " + m.keyName(m.cat.T(where))},
			}
		}
		e := emptyState{
			title: m.cat.T("tui.empty.filter", "query", present.Line(m.filter)),
			body:  []string{m.cat.T("tui.empty.filter.by")},
		}
		if !m.filtering {
			// While it is being typed the field itself says how it ends.
			e.body = append(e.body, m.cat.T("tui.empty.filter.clear"))
		}
		return e
	}
	return m.nothing("tui.empty.group", "tui.empty.group.add")
}
