package ui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"noctis/internal/present"
)

// Overlay footers are button rows, the way aria2t draws them: the choices are
// controls with their key written into the label, not a sentence about which
// key to press. The order is secondary first, primary last, and the colour says
// which is which — green is the safe or expected choice, red the consequential
// one, and a plain fill a way out that costs nothing. A destructive dialog swaps
// them, so the green button is the way out and the red one is what you came to
// do; its modal border turns red too. Red is kept for that: a Cancel drawn in it
// made every form look like a warning.
//
// The flat path has no fill to colour with, so it brackets each button instead.
// Both paths render the same words, which is what the theme test checks.

// btnVariant selects a button's colour role.
type btnVariant int

const (
	btnGreen btnVariant = iota // the safe or expected choice
	btnRed                     // the consequential one
	btnQuiet                   // a control that is there without asking to be pressed
)

// button is one control in an overlay footer. token is the key a click
// synthesises, so clicking a button runs exactly the path its key runs; key is
// the glyph shown inside the label.
type button struct {
	token   string
	label   string
	key     string
	variant btnVariant
}

// text is the button's words, without any styling: "Cancel  esc".
func (b button) text() string { return b.label + "  " + b.key }

// width is the columns the button occupies as drawn: the flat path brackets it,
// the rich one pads the fill by two on each side.
func (m Model) buttonWidth(b button) int {
	if m.rich {
		return present.Width(b.text()) + 4
	}
	return present.Width(b.text()) + 2
}

// buttonAt maps a click to the button under it. The geometry is recomputed from
// the same values the renderer used rather than recorded while drawing: one
// function decides where a button is, so the picture and the click cannot
// disagree — the same reason the keybar's hints are laid out once and read twice.
func (m Model) buttonAt(x, y int) (button, bool) {
	buttons := m.buttons()
	if len(buttons) == 0 {
		return button{}, false
	}
	originX, row := 1, m.height-1
	if m.rich {
		modal := m.richModal()
		if modal == "" {
			return button{}, false
		}
		mw, mh := lipgloss.Width(modal), lipgloss.Height(modal)
		offX, offY := (m.rw()-mw)/2, (m.height-mh)/2
		if offX < 0 {
			offX = 0
		}
		if offY < 0 {
			offY = 0
		}
		// Inside the rounded border and the modal's padding, on its last
		// content line — where buttonRowRich is always drawn.
		originX, row = offX+3, offY+mh-3
	}
	if y != row {
		return button{}, false
	}
	cursor := originX
	for _, b := range buttons {
		w := m.buttonWidth(b)
		if x >= cursor && x < cursor+w {
			return b, true
		}
		cursor += w + 3 // the three spaces between buttons
	}
	return button{}, false
}

// buttons is the footer for the overlay that is open, or nil for one that only
// reads (help and the detail panel close on any key and say so in a line).
func (m Model) buttons() []button {
	out := m.overlayButtons()
	for i := range out {
		out[i].key = m.keyName(out[i].key)
	}
	return out
}

// overlayButtons is buttons before their keys are named for this terminal.
func (m Model) overlayButtons() []button {
	switch {
	case m.confirm == confirmQuit:
		return []button{
			{"n", m.cat.T("tui.btn.stay"), "n", btnGreen},
			{"y", m.cat.T("tui.btn.quit"), "y", btnRed},
		}
	case m.confirm == confirmRemove || m.confirm == confirmRemoveProfile || m.confirm == confirmRemoveSub:
		return []button{
			{"n", m.cat.T("tui.btn.cancel"), "n", btnGreen},
			{"y", m.cat.T("tui.btn.remove"), "y", btnRed},
		}
	case m.confirm == confirmRestoreTUN:
		return []button{
			{"n", m.cat.T("tui.btn.cancel"), "n", btnGreen},
			{"y", m.cat.T("tui.tun.restore"), "y", btnRed},
		}
	case m.confirm == confirmQuitRestore:
		return []button{
			{"n", m.cat.T("tui.btn.cancel"), "n", btnGreen},
			{"y", m.cat.T("tui.btn.restoreQuit"), "y", btnRed},
		}
	case m.tunModal():
		return m.tunButtons()
	case m.editing:
		return []button{
			{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			{"↵", m.cat.T("tui.btn.save"), "↵", btnGreen},
		}
	case m.adding:
		return []button{
			{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			{"↵", m.cat.T("tui.btn.add"), "↵", btnGreen},
		}
	case m.renaming:
		save := "tui.btn.save"
		if m.renameKind == renameLogPath {
			save = "tui.btn.export"
		}
		return []button{
			{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			{"↵", m.cat.T(save), "↵", btnGreen},
		}
	case m.ruleForm.open:
		save := "tui.btn.add"
		if m.ruleForm.from != nil {
			save = "tui.btn.save"
		}
		return []button{
			{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			{"↵", m.cat.T(save), "↵", btnGreen},
		}
	case m.picking:
		choose := "tui.btn.choose"
		if m.pickFor != "" {
			choose = "tui.btn.connect"
		}
		return []button{
			{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			{"↵", m.cat.T(choose), "↵", btnGreen},
		}
	case m.palette:
		return []button{
			{"esc", m.cat.T("tui.btn.close"), "esc", btnQuiet},
			{"↵", m.cat.T("tui.btn.run"), "↵", btnGreen},
		}
	}
	return nil
}

// destructive reports whether the open overlay is the consequential kind, which
// turns the modal's border red. A mode-3 fault is: it is an alarm, and the
// machine's traffic is either stopped or outside the tunnel.
func (m Model) destructive() bool { return m.confirm != confirmNone || m.tunModal() }

// buttonRowFlat is the footer for the flat path: each button bracketed, three
// spaces between, so the controls read as controls with no colour to help.
func (m Model) buttonRowFlat(buttons []button) string {
	parts := make([]string, 0, len(buttons))
	for _, b := range buttons {
		parts = append(parts, m.drawButton(b))
	}
	return strings.Join(parts, "   ")
}

// buttonRowRich is the footer for the rich path: filled labels, three spaces
// between. The fill is safe here where a modal's own background is not — each
// button is a single short span whose colour resets before its neighbour, so it
// cannot band across the row.
func (m Model) buttonRowRich(buttons []button) string {
	parts := make([]string, 0, len(buttons))
	for _, b := range buttons {
		parts = append(parts, m.drawButton(b))
	}
	return strings.Join(parts, "   ")
}

// drawButton is one button as the path in use draws it.
func (m Model) drawButton(b button) string {
	if !m.rich {
		return "[" + b.text() + "]"
	}
	style := m.rs.btnGreen
	switch b.variant {
	case btnRed:
		style = m.rs.btnRed
	case btnQuiet:
		style = m.rs.btnQuiet
	}
	return style.Render(b.text())
}
