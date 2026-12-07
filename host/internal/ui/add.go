package ui

import "strings"

// renderAdd draws the add overlay: a prompt, the value being typed, which kind
// it adds and how to switch, and an error line when the last attempt stored
// nothing. It is a single temporary layer, like the other overlays.
func (m Model) renderAdd() string {
	title, prompt := m.addLabels()
	var lines []string
	lines = append(lines, " "+title)
	lines = append(lines, "")
	lines = append(lines, " "+prompt+m.addInput.view(m.width-4, nil))
	lines = append(lines, "")
	for _, ln := range m.addNote(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// addLabels are the overlay's title and prompt for the kind it is adding.
func (m Model) addLabels() (title, prompt string) {
	if m.addSub {
		return m.cat.T("tui.add.titleSub"), m.cat.T("tui.add.promptSub")
	}
	return m.cat.T("tui.add.title"), m.cat.T("tui.add.prompt")
}

// addNote is what the overlay says under the field, in order of what matters:
// a fetch in flight, then why the last attempt stored nothing, and otherwise
// how to switch the kind.
func (m Model) addNote(w int) []string {
	switch {
	case m.addBusy:
		return []string{m.cat.T("tui.add.fetching")}
	case m.addErr:
		key := "tui.add.invalid"
		if m.addSub {
			key = "tui.add.invalidSub"
		}
		if m.addReason == "" {
			return []string{m.cat.T(key)}
		}
		return append(wrapWidth(m.addReason, max(w, 1)), m.cat.T(key))
	case m.addSub:
		return []string{m.cat.T("tui.add.kindSub")}
	}
	return []string{m.cat.T("tui.add.kind")}
}
