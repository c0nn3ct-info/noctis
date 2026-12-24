package ui

import (
	"charm.land/lipgloss/v2"

	"noctis/internal/present"
)

// One layout, two renderers. A block that carries more than one colour — the
// connection card, the line over the server table, the traffic page — is laid
// out once, with each piece of text tagged by what it means, and paint decides
// what that looks like: a colour on the rich path, nothing at all on the flat
// one. The words are therefore the same words in both, which is the rule the
// theme test holds the interface to.

// tone is what a piece of text means, not what colour it is.
type tone int

const (
	toneText   tone = iota // ordinary reading text
	toneStrong             // the thing the line is about
	toneDim                // supporting detail
	toneGood               // it is on, it worked
	toneBusy               // it is on its way
	toneWarn               // worth a look
	toneBad                // it failed
	toneKey                // a key to press
	toneDown               // download
	toneUp                 // upload
)

// style is the rich style a tone takes.
func (rs richStyles) style(t tone) lipgloss.Style {
	switch t {
	case toneStrong:
		return rs.title
	case toneDim:
		return rs.dim
	case toneGood:
		return rs.green
	case toneBusy, toneWarn:
		return rs.yellow
	case toneBad:
		return rs.red
	case toneKey:
		return rs.key
	case toneDown:
		return rs.cyan
	case toneUp:
		return rs.magenta
	}
	return rs.text
}

// paint styles s for the path being drawn. On the flat path it is the identity:
// whatever colour a flat theme has goes on whole lines, in theme.go.
func (m Model) paint(t tone, s string) string {
	if !m.rich || s == "" {
		return s
	}
	return m.rs.style(t).Render(s)
}

// paintRow is paint for a cell of a table row. On the focused row every cell
// carries the selection background itself: a background laid over the whole row
// would end at the first cell's reset, and a row drawn in one plain colour — what
// this did before — lost the state and the latency exactly where the reader was
// looking.
func (m Model) paintRow(focused bool, t tone, s string) string {
	if !m.rich || s == "" {
		return s
	}
	st := m.rs.style(t)
	if !focused {
		return st.Render(s)
	}
	p := m.rs.p
	switch t {
	case toneGood:
		st = st.Foreground(lipgloss.Color(p.greenSel))
	case toneBusy, toneWarn:
		st = st.Foreground(lipgloss.Color(p.yellowSel))
	case toneBad:
		st = st.Foreground(lipgloss.Color(p.redSel))
	default:
		st = m.rs.title
	}
	return st.Background(lipgloss.Color(p.sel)).Render(s)
}

// fitText is the first of the given wordings that fits in w columns, or the last
// one cut to it. A sentence that has to lose something loses a clause the writer
// chose rather than whatever the edge of the frame cut off.
func fitText(w int, texts ...string) string {
	for _, t := range texts {
		if present.Width(t) <= w {
			return t
		}
	}
	if len(texts) == 0 {
		return ""
	}
	return truncEllipsis(texts[len(texts)-1], w)
}
