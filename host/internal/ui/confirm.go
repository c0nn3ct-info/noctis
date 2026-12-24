package ui

import (
	"strings"

	"noctis/internal/present"
)

// renderConfirm draws the confirmation overlay for a destructive action (§5.8):
// the question, then the choice. It fills the frame as a single temporary layer
// so the answer is unmistakable, and it names what is at stake.
func (m Model) renderConfirm() string {
	lines := []string{" " + m.cat.T("tui.confirm.title"), ""}
	for _, ln := range wrapWidth(m.confirmQuestion(), m.width-1) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// confirmQuestion is the sentence for the pending action. It names what is at
// stake: what goes, or what leaving puts back.
func (m Model) confirmQuestion() string {
	switch m.confirm {
	case confirmRemove:
		return m.cat.T("tui.confirm.remove", "name", m.confirmName)
	case confirmRemoveProfile:
		return m.cat.T("tui.confirm.profile", "name", m.confirmName)
	case confirmRemoveSub:
		return m.cat.N("tui.confirm.sub", m.confirmCount, "name", m.confirmName)
	case confirmQuit:
		return m.quitQuestion()
	case confirmRestoreTUN, confirmQuitRestore:
		return m.cat.T("tui.tun.restoreWarn")
	}
	return ""
}

// quitQuestion says what leaving does to the session that is up, which depends on
// how far it reaches.
func (m Model) quitQuestion() string {
	switch m.connMeta.Mode {
	case 2:
		return m.cat.T("tui.confirm.quit.system", "name", m.confirmName)
	case 3:
		return m.cat.T("tui.confirm.quit.machine", "name", m.confirmName)
	}
	return m.cat.T("tui.confirm.quit.local", "name", m.confirmName)
}

// wrapWidth breaks a sentence into lines no wider than w, on spaces. A question
// the reader cannot finish reading is not a question: the confirmation names
// what is at stake, so it wraps rather than being cut at the frame's edge
// (§5.7). A single word longer than the line is cut, since nothing else can be
// done with it.
func wrapWidth(s string, w int) []string {
	if w < 1 {
		return nil
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		switch {
		case line == "":
			line = word
		case present.Width(line)+1+present.Width(word) <= w:
			line += " " + word
		default:
			out = append(out, present.TruncateWidth(line, w))
			line = word
		}
	}
	if line != "" {
		out = append(out, present.TruncateWidth(line, w))
	}
	return out
}
