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

// lines lays an empty state out at width w: a blank line, the title, a blank
// line, then the body wrapped to fit. render applies each line's style.
func (e emptyState) lines(w int, render func(bool, string) string) []string {
	if w -= 2; w < 8 {
		w = 8
	}
	out := []string{"", render(true, "  "+present.TruncateWidth(e.title, w)), ""}
	for _, s := range e.body {
		for _, ln := range wrapWidth(s, w) {
			out = append(out, render(false, "  "+ln))
		}
	}
	return out
}

// emptyFlat is the flat path's rendering at width w: the words with no styling.
// The width is the pane's, not the frame's — the servers screen shows an empty
// state inside its right pane, and wrapping to the whole frame there would put
// the wrap in the wrong place.
func (m Model) emptyFlat(w int, e emptyState) []string {
	return e.lines(w, func(_ bool, s string) string { return s })
}

// emptyRich is the same words with the title bright and the body in the text
// colour.
func (m Model) emptyRich(w int, e emptyState) []string {
	rs := m.rs
	return e.lines(w, func(title bool, s string) string {
		if title {
			return rs.title.Render(s)
		}
		return rs.text.Render(s)
	})
}

// The empty states each screen shows. They name the key that ends the emptiness
// where there is one, and say plainly where there is not.
func (m Model) emptyServers() emptyState {
	return m.nothing("tui.empty.servers", "tui.empty.servers.add", "tui.empty.servers.subs")
}

func (m Model) emptyRoutes() emptyState {
	return m.nothing("tui.empty.routes", "tui.empty.routes.make")
}

func (m Model) emptyTunnels() emptyState {
	return m.nothing("tui.empty.tunnels", "tui.empty.tunnels.why")
}

func (m Model) emptyConfig() emptyState {
	return m.nothing("tui.empty.settings", "tui.empty.settings.why")
}

// emptyGroupState is what the servers pane says with nothing in it: a filter
// that matches nothing is a different thing from a subscription with no
// servers, and the reader needs to know which they are looking at.
func (m Model) emptyGroupState() emptyState {
	if m.filter != "" {
		return emptyState{
			title: m.cat.T("tui.empty.filter", "query", present.Line(m.filter)),
			body:  []string{m.cat.T("tui.empty.filter.clear")},
		}
	}
	return m.nothing("tui.empty.group", "tui.empty.group.add")
}
