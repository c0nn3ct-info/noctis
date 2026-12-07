package ui

import (
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The Settings screen is a form, not a table (§5.7, and aria2t's own settings
// screen): a sidebar of sections on the left, the section's fields on the right,
// each with a permanent label. A table of name/value/description could show what
// the preferences were; it could not show what they are for, group them, or let
// a value be edited in place.
//
// Edits are collected and applied together on ^s. That is the state machine §5.7
// asks for — dirty → validating → committing → saved | error — and it is why a
// half-typed port never reaches the store. A value the store rejects keeps its
// field and says why, right there.

// settingsPane is which side of the form has focus.
type settingsPane int

const (
	paneSections settingsPane = iota
	paneFields
)

// settingKind is how one preference is edited.
type settingKind int

const (
	settingText   settingKind = iota // a free-form value: a port, an interface
	settingToggle                    // a true/false switch
	settingChoice                    // one of a fixed list
)

// kindOf reads the edit shape out of a setting's own definition: two choices
// that are true and false are a switch, any other list is a cycle, and no list
// is a field to type in.
func kindOf(e app.ConfigEntry) settingKind {
	if len(e.Choices) == 0 {
		return settingText
	}
	if len(e.Choices) == 2 && e.Choices[0] == "true" && e.Choices[1] == "false" {
		return settingToggle
	}
	return settingChoice
}

// settingsSection is one sidebar entry and the settings under it.
type settingsSection struct {
	group  string
	fields []app.ConfigEntry
}

// settingsSections groups the effective config the way the registry declares it,
// in a fixed order so the sidebar does not reshuffle between reads. A setting
// with no group of its own still shows, under "other" — a preference that fell
// out of the form would be a preference nobody could find.
func (m Model) settingsSections() []settingsSection {
	order := []string{"connection", "library", "interface"}
	byGroup := map[string][]app.ConfigEntry{}
	var extra []string
	for _, e := range m.config {
		g := e.Group
		if g == "" {
			g = "other"
		}
		if _, seen := byGroup[g]; !seen && !hasString(order, g) {
			extra = append(extra, g)
		}
		byGroup[g] = append(byGroup[g], e)
	}
	sort.Strings(extra)
	out := make([]settingsSection, 0, len(order)+len(extra))
	for _, g := range append(order, extra...) {
		if fields := byGroup[g]; len(fields) > 0 {
			out = append(out, settingsSection{group: g, fields: fields})
		}
	}
	return out
}

func hasString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// settingsFields is the focused section's settings.
func (m Model) settingsFields() []app.ConfigEntry {
	secs := m.settingsSections()
	if len(secs) == 0 {
		return nil
	}
	return secs[clamp(m.setSection, 0, len(secs)-1)].fields
}

// focusedSetting is the setting under the form's cursor.
func (m Model) focusedSetting() (app.ConfigEntry, bool) {
	fields := m.settingsFields()
	if len(fields) == 0 {
		return app.ConfigEntry{}, false
	}
	return fields[clamp(m.setField, 0, len(fields)-1)], true
}

// settingValue is a setting's value as the form holds it: the edited one when it
// has been touched, the stored one otherwise.
func (m Model) settingValue(e app.ConfigEntry) string {
	if v, ok := m.setEdits[e.Name]; ok {
		return v
	}
	return e.Value
}

// settingsKey drives the form. The sidebar and the fields are two panes: ↑↓ move
// within the focused one, ← → and tab cross between them, space toggles or
// cycles, and typing goes into a text field only while one is open for editing —
// so `q` is still quit until the reader has said they are editing.
func (m Model) settingsKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	if m.screen != ScreenSettings {
		return m, nil, false
	}
	if m.setEditing {
		return m.settingsEditKey(k)
	}
	secs := m.settingsSections()
	if len(secs) == 0 {
		return m, nil, false
	}
	fields := m.settingsFields()
	switch k.String() {
	case "ctrl+s":
		return m.saveSettings()
	case "tab":
		if m.setPane == paneSections {
			m.setPane, m.setField = paneFields, 0
		} else if m.setField+1 < len(fields) {
			m.setField++
		} else {
			m.setPane, m.setField = paneSections, 0
		}
		return m, nil, true
	case "shift+tab":
		if m.setPane == paneFields && m.setField > 0 {
			m.setField--
		} else {
			m.setPane, m.setField = paneSections, 0
		}
		return m, nil, true
	case "left", "h":
		m.setPane = paneSections
		return m, nil, true
	case "right", "l", "enter":
		if m.setPane == paneSections {
			if len(fields) > 0 {
				m.setPane, m.setField = paneFields, 0
			}
			return m, nil, true
		}
		return m.beginEdit()
	case "up", "k":
		if m.setPane == paneSections {
			m.setSection = clamp(m.setSection-1, 0, len(secs)-1)
			m.setField = 0
		} else {
			m.setField = clamp(m.setField-1, 0, len(fields)-1)
		}
		return m, nil, true
	case "down", "j":
		if m.setPane == paneSections {
			m.setSection = clamp(m.setSection+1, 0, len(secs)-1)
			m.setField = 0
		} else {
			m.setField = clamp(m.setField+1, 0, len(fields)-1)
		}
		return m, nil, true
	case " ", "space":
		return m.cycleSetting()
	case "esc":
		if len(m.setEdits) > 0 {
			// Escape drops the draft, one layer at a time (§5.4): the first press
			// clears the unsaved edits, and only then does it leave.
			m.setEdits, m.setErr = nil, ""
			return m, nil, true
		}
	}
	return m, nil, false
}

// beginEdit opens the focused text field for typing. A toggle or a choice has
// nothing to type into: Enter cycles it, the same as space.
func (m Model) beginEdit() (tea.Model, tea.Cmd, bool) {
	e, ok := m.focusedSetting()
	if !ok {
		return m, nil, true
	}
	if kindOf(e) != settingText {
		return m.cycleSetting()
	}
	m.setEditing, m.setErr = true, ""
	m.setInput = newInput(m.settingValue(e), false)
	return m, nil, true
}

// settingsEditKey is the keyboard while a text field is open: the field has
// priority over every single-key command (§5.4), Enter keeps the draft and Esc
// throws it away.
func (m Model) settingsEditKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	switch k.String() {
	case "esc":
		m.setEditing = false
		return m, nil, true
	case "enter":
		e, ok := m.focusedSetting()
		if !ok {
			m.setEditing = false
			return m, nil, true
		}
		m.setEditing = false
		m.setDraft(e.Name, m.setInput.value)
		return m, nil, true
	}
	next, changed := m.setInput.key(k)
	m.setInput = next
	_ = changed
	return m, nil, true
}

// cycleSetting advances a toggle or a choice to its next value. It edits the
// draft, not the store: nothing is written until ^s.
func (m Model) cycleSetting() (tea.Model, tea.Cmd, bool) {
	e, ok := m.focusedSetting()
	if !ok || len(e.Choices) == 0 {
		return m, nil, true
	}
	m.setDraft(e.Name, nextChoice(e.Choices, m.settingValue(e)))
	return m, nil, true
}

// setDraft records an edit, or forgets it when the value is back to the stored
// one — a form that reports itself dirty after an edit was undone is lying.
//
// It replaces the map rather than writing into it. The model is a value that
// Bubble Tea copies on every update, and a map field is shared by every copy:
// editing in place would reach back into the model the edit was made from, so a
// draft could be undone by a keystroke the reader took back.
func (m *Model) setDraft(name, value string) {
	next := make(map[string]string, len(m.setEdits)+1)
	for k, v := range m.setEdits {
		next[k] = v
	}
	m.setErr = ""
	stored := ""
	for _, e := range m.config {
		if e.Name == name {
			stored = e.Value
			break
		}
	}
	if stored == value {
		delete(next, name)
	} else {
		next[name] = value
	}
	m.setEdits = next
}

// settingsDirty reports whether there is anything to save.
func (m Model) settingsDirty() bool { return len(m.setEdits) > 0 }

// saveSettings commits every draft. They go one at a time in a stable order, so
// a rejected value names itself rather than leaving the reader to guess which of
// several was refused.
func (m Model) saveSettings() (tea.Model, tea.Cmd, bool) {
	if !m.settingsDirty() {
		m.flash, m.flashErr = m.cat.T("tui.settings.clean"), false
		return m, nil, true
	}
	names := make([]string, 0, len(m.setEdits))
	for name := range m.setEdits {
		names = append(names, name)
	}
	sort.Strings(names)
	edits := make([][2]string, 0, len(names))
	for _, name := range names {
		edits = append(edits, [2]string{name, m.setEdits[name]})
	}
	return m, m.saveSettingsCmd(edits), true
}

// settingsBody is the form: the section list, then the focused section's fields.
// render, when given, paints it for the rich path.
func (m Model) settingsBody(w, h int, rs *richStyles) []string {
	secs := m.settingsSections()
	if len(secs) == 0 {
		if rs != nil {
			return m.emptyRich(w, m.emptyConfig())
		}
		return m.emptyFlat(w, m.emptyConfig())
	}
	paint := func(pick func(richStyles) styleFn, s string) string {
		if rs == nil {
			return s
		}
		return pick(*rs)(s)
	}
	dim := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.dim.Render(v) } }, s)
	}
	text := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.text.Render(v) } }, s)
	}
	title := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.title.Render(v) } }, s)
	}
	sel := func(s string) string {
		return paint(func(r richStyles) styleFn {
			return func(v string) string { return r.rowSel.Render(r.title.Render(v)) }
		}, s)
	}

	sideW := settingsSideW
	if w < sideW+3+settingsMinForm {
		sideW = 0 // too narrow for two panes: the sections become a chip line
	}
	formW := w - sideW - 4
	if formW < 12 {
		formW = 12
	}

	var side []string
	if sideW > 0 {
		for i, s := range secs {
			label := padCol(m.cat.T("tui.group."+s.group), sideW-2, false)
			switch {
			case i == m.setSection && m.setPane == paneSections:
				side = append(side, sel("▸ "+label))
			case i == m.setSection:
				side = append(side, title("▸ "+label))
			default:
				side = append(side, dim("  "+label))
			}
		}
	}

	rows := m.settingsFormRows(formW, secs, dim, text, title, sel)
	if sideW == 0 {
		// One column: the sections as a chip line above the fields.
		chips := make([]string, 0, len(secs))
		for i, s := range secs {
			label := m.cat.T("tui.group." + s.group)
			if i == m.setSection {
				chips = append(chips, title("["+label+"]"))
			} else {
				chips = append(chips, dim(" "+label+" "))
			}
		}
		out := []string{" " + strings.Join(chips, " "), ""}
		for _, r := range rows {
			out = append(out, " "+r)
		}
		return out
	}
	// The same divider the servers screen uses between its panes: without it the
	// sidebar's marker and a focused field's marker read as one column of marks.
	sep := " " + m.glyphs.VLine() + " "
	if rs != nil {
		sep = " " + rs.divider.Render(m.glyphs.VLine()) + " "
	}
	// The divider runs the whole height, as it does between the servers panes: a
	// rule that stops half way reads as the pane ending there.
	n := maxInt(maxInt(len(side), len(rows)), h)
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		l, r := "", ""
		if i < len(side) {
			l = side[i]
		}
		if i < len(rows) {
			r = rows[i]
		}
		out = append(out, " "+padRich(l, sideW)+sep+r)
	}
	return out
}

// styleFn is one of the rich styles applied to a string.
type styleFn func(string) string

// settingsSideW and settingsMinForm are the sidebar's width and the narrowest
// form worth putting beside it.
const (
	settingsSideW   = 16
	settingsMinForm = 44
)

// settingsFormRows is the focused section: its caption, then a row per setting —
// the label, the value as it will be saved, and the one line on what it does.
func (m Model) settingsFormRows(w int, secs []settingsSection, dim, text, title, sel func(string) string) []string {
	sec := secs[clamp(m.setSection, 0, len(secs)-1)]
	out := []string{dim(strings.ToUpper(m.cat.T("tui.group." + sec.group)))}
	nameW := 30
	if nameW > w/2 {
		nameW = w / 2
	}
	valW := w - nameW - 3
	if valW < 8 {
		valW = 8
	}
	for i, e := range sec.fields {
		focused := m.setPane == paneFields && i == clamp(m.setField, 0, len(sec.fields)-1)
		label := padCol(e.Name, nameW, false)
		value := m.settingCell(e, valW, focused, dim, text)
		row := "  " + label + " " + value
		switch {
		case focused && m.setEditing:
			out = append(out, sel("▸ "+padCol(e.Name, nameW, false))+" "+value)
		case focused:
			out = append(out, sel("▸ "+padCol(e.Name, nameW, false)+" "+padRich(value, valW)))
		default:
			out = append(out, text(row))
		}
		if focused {
			// The help belongs under the field it explains, not in a column that
			// pushes every value out of alignment (§5.7: a permanent label and a
			// hint for the field).
			for _, ln := range wrapWidth(e.Help, w-4) {
				out = append(out, dim("    "+ln))
			}
			if m.setErr != "" && m.setErrName == e.Name {
				out = append(out, "    "+m.settingsErrLine())
			}
		}
	}
	return out
}

// settingCell is how one setting's value is drawn: a switch, a cycle with its
// arrows, or the text as typed with its cursor while it is being edited.
func (m Model) settingCell(e app.ConfigEntry, w int, focused bool, dim, text func(string) string) string {
	v := m.settingValue(e)
	switch kindOf(e) {
	case settingToggle:
		box := "[ ]"
		if v == "true" {
			box = "[x]"
		}
		return box
	case settingChoice:
		if focused {
			return "‹ " + v + " ›"
		}
		return "  " + v
	}
	if focused && m.setEditing {
		return "[" + m.setInput.view(w-2, nil) + "]"
	}
	return truncEllipsis(v, w)
}

// settingsErrLine is the rejected value's reason, at the field it belongs to.
func (m Model) settingsErrLine() string {
	return m.cat.T("tui.settings.rejected", "error", present.Line(m.setErr))
}

// padRich pads a possibly-styled string to w columns, counting glyphs and not
// escape bytes.
func padRich(s string, w int) string {
	if gap := w - lipgloss.Width(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}
