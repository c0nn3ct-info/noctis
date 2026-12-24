package ui

import (
	"strings"

	"noctis/internal/present"
)

// renderRename draws the rename overlay: a prompt, the name being edited, and an
// error line when the store rejected the last name. It is a single temporary
// layer, like the other overlays (§5.7).
func (m Model) renderRename() string {
	titleKey, promptKey, invalidKey := m.renameKeys()
	var lines []string
	lines = append(lines, " "+m.cat.T(titleKey, "name", present.Line(m.renameID)))
	lines = append(lines, "")
	lines = append(lines, " "+m.cat.T(promptKey)+m.renameInput.view(m.width-2-present.Width(m.cat.T(promptKey))))
	if m.renameErr {
		lines = append(lines, "")
		lines = append(lines, " "+m.cat.T(invalidKey))
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// renameKeys is the catalog keys for whichever thing the single field edits: a
// server's name, a free-form setting, or the path a log export writes to.
func (m Model) renameKeys() (title, prompt, invalid string) {
	switch m.renameKind {
	case renameLogPath:
		return "tui.export.title", "tui.export.prompt", "tui.export.invalid"
	case renameProfileOut:
		return "tui.profile.export.title", "tui.export.prompt", "tui.export.invalid"
	case renameProfileIn:
		return "tui.profile.import.title", "tui.export.prompt", "tui.export.invalid"
	case renameNewProfile:
		return "tui.profile.new.title", "tui.profile.prompt", "tui.profile.invalid"
	case renameForkedFrom:
		return "tui.profile.fork.title", "tui.profile.prompt", "tui.profile.invalid"
	}
	return "tui.profile.title", "tui.profile.prompt", "tui.profile.invalid"
}
