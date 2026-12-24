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
	for _, fields := range byGroup {
		sort.SliceStable(fields, func(i, j int) bool { return settingRank(fields[i].Name) < settingRank(fields[j].Name) })
	}
	out := make([]settingsSection, 0, len(order)+len(extra))
	for _, g := range append(order, extra...) {
		if fields := byGroup[g]; len(fields) > 0 {
			out = append(out, settingsSection{group: g, fields: fields})
		}
	}
	return out
}

// settingOrder is the settings as a form lists them: in each section what is
// changed most first, and what one machine in a hundred needs last. A setting not
// named here comes after, under its own name's order.
var settingOrder = []string{
	"defaultMode", "socksPort", "testConnection", "preferredCore", "httpPort", "bindInterface", "tun.ipv6Policy", "tun.lanPolicy",
	"showLatency", "fetchRoute", "keepServerOnSubscriptionDrop", "clipboard",
	"theme", "color", "glyphs", "motion", "mouse", "speedUnit", "language",
}

func settingRank(name string) int {
	for i, s := range settingOrder {
		if s == name {
			return i
		}
	}
	return len(settingOrder)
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
	secs := m.settingsSections()
	if len(secs) == 0 {
		return m, nil, false
	}
	fields := m.settingsFields()
	k = asCommand(k)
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
			m.say(m.cat.T("tui.settings.dropped"))
			return m, nil, true
		}
		if m.setPane == paneFields {
			m.setPane = paneSections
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
	m.setInput, _ = m.setInput.key(k)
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
		m.say(m.cat.T("tui.settings.clean"))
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

// The words a setting goes by. The configuration names are written for a config
// file; on a form a setting has a title, a value in words, and a sentence on what
// it does. A setting added without them still shows, under its own name.

func (m Model) settingTitle(name string) string {
	if m.cat.Has("tui.set." + name) {
		return m.cat.T("tui.set." + name)
	}
	return name
}

func (m Model) settingWord(name, value string) string {
	if m.cat.Has("tui.setval." + name + "." + value) {
		return m.cat.T("tui.setval." + name + "." + value)
	}
	return present.Line(value)
}

func (m Model) settingHelp(e app.ConfigEntry) string {
	if m.cat.Has("tui.sethelp." + e.Name) {
		return m.cat.T("tui.sethelp." + e.Name)
	}
	return e.Help
}

// pref is a stored preference as the interface last read it; "" when unknown.
func (m Model) pref(name string) string {
	for i := range m.config {
		if m.config[i].Name == name {
			return m.config[i].Value
		}
	}
	return ""
}

// settingsBody is the form: the section list, then the focused section's fields,
// h lines tall at most.
func (m Model) settingsBody(w, h int) []string {
	secs := m.settingsSections()
	if len(secs) == 0 {
		return m.emptyLines(w, m.nothing("tui.empty.settings", "tui.empty.settings.why"))
	}
	sideW := settingsSideW
	if w < sideW+3+settingsMinForm {
		sideW = 0 // too narrow for two panes: the sections become a chip line
	}
	if sideW == 0 {
		// One column: the sections as a chip line above the fields.
		chips := make([]string, 0, len(secs))
		for i, s := range secs {
			label := m.cat.T("tui.group." + s.group)
			switch {
			case i == m.setSection && m.setPane == paneSections:
				chips = append(chips, m.paintRow(true, toneStrong, "["+label+"]"))
			case i == m.setSection:
				chips = append(chips, m.paint(toneStrong, "["+label+"]"))
			default:
				chips = append(chips, m.paint(toneDim, " "+label+" "))
			}
		}
		out := []string{" " + strings.Join(chips, " "), ""}
		for _, r := range m.settingsFormRows(w-2, h-2, secs) {
			out = append(out, " "+r)
		}
		return out
	}

	side := make([]string, 0, len(secs))
	for i, s := range secs {
		label := padCol(m.cat.T("tui.group."+s.group), sideW-2, false)
		switch {
		case i == m.setSection && m.setPane == paneSections:
			side = append(side, m.selectFlat(true, m.paintRow(true, toneStrong, m.caretMark()+label)))
		case i == m.setSection:
			side = append(side, m.paint(toneKey, "  "+label))
		default:
			side = append(side, m.paint(toneText, "  "+label))
		}
	}
	rows := m.settingsFormRows(w-sideW-4, h, secs)
	// The same divider the servers screen uses between its panes, the whole way
	// down: a rule that stops half way reads as the pane ending there.
	sep := " " + m.glyphs.VLine() + " "
	if m.rich {
		sep = m.rs.divider.Render(sep)
	}
	left, right := padLines(side, sideW, h), padLines(rows, w-sideW-4, h)
	out := make([]string, h)
	for i := range out {
		out[i] = " " + left[i] + sep + right[i]
	}
	return out
}

// settingsSideW and settingsMinForm are the sidebar's width and the narrowest
// form worth putting beside it.
const (
	settingsSideW   = 16
	settingsMinForm = 44
)

// settingsFormRows is the focused section: its caption, then a row per setting —
// the title, the value as it will be saved, and under the focused one what it does
// and the name it goes by in `noctis config`. A section taller than h scrolls to
// keep the focused setting and its sentence in sight.
func (m Model) settingsFormRows(w, h int, secs []settingsSection) []string {
	sec := secs[clamp(m.setSection, 0, len(secs)-1)]
	caption := m.paint(toneDim, "  "+strings.ToUpper(m.cat.T("tui.group."+sec.group)))
	titleW := 0
	for _, e := range sec.fields {
		titleW = maxInt(titleW, present.Width(m.settingTitle(e.Name)))
	}
	titleW = minInt(titleW, maxInt(w/2, 12))
	valW := maxInt(w-titleW-5, 8)

	var rows []string
	focusTop, focusEnd := 0, 0
	for i, e := range sec.fields {
		focused := m.setPane == paneFields && i == clamp(m.setField, 0, len(sec.fields)-1)
		_, edited := m.setEdits[e.Name]
		mark, title := "  ", toneText
		if focused {
			mark, title, focusTop = m.caretMark(), toneStrong, len(rows)
		}
		dirty := " "
		if edited {
			dirty = m.cardMark(false)
		}
		editing := focused && m.setEditing
		cell := func(t tone, s string) string { return m.paintRow(focused && !editing, t, s) }
		row := cell(toneKey, mark) + cell(title, padCol(truncEllipsis(m.settingTitle(e.Name), titleW), titleW, false)) +
			cell(toneWarn, " "+dirty+" ")
		if editing {
			row += m.paint(toneKey, "[") + m.paint(toneText, m.setInput.view(valW-2)) + m.paint(toneKey, "]")
		} else {
			row += cell(title, padCol(m.settingCell(e, valW, focused), valW, false))
		}
		rows = append(rows, m.selectFlat(focused && !editing, row))
		if !focused {
			continue
		}
		for _, ln := range wrapWidth(m.settingHelp(e), w-4) {
			rows = append(rows, "    "+m.paint(toneText, ln))
		}
		rows = append(rows, "    "+m.paint(toneDim, truncEllipsis(m.cat.T("tui.settings.name", "name", e.Name), w-4)))
		if m.setErr != "" && m.setErrName == e.Name {
			for _, ln := range wrapWidth(m.cat.T("tui.settings.rejected", "error", present.Line(m.setErr)), w-4) {
				rows = append(rows, "    "+m.paint(toneBad, ln))
			}
		}
		focusEnd = len(rows)
	}
	page := maxInt(h-1, 1)
	top := 0
	if focusEnd > page {
		top = minInt(focusEnd-page, focusTop)
	}
	return append([]string{caption}, rows[top:]...)
}

// settingCell is how one setting's value is drawn: a switch, a choice with the
// arrows that say it steps, or the text.
func (m Model) settingCell(e app.ConfigEntry, w int, focused bool) string {
	v := m.settingValue(e)
	switch kindOf(e) {
	case settingToggle:
		if v == "true" {
			return "[x] " + m.cat.T("tui.settings.on")
		}
		return "[ ] " + m.cat.T("tui.settings.off")
	case settingChoice:
		word := m.settingWord(e.Name, v)
		if focused {
			return "< " + truncEllipsis(word, w-4) + " >"
		}
		return "  " + truncEllipsis(word, w-2)
	}
	return "  " + truncEllipsis(m.settingWord(e.Name, v), w-2)
}

// saved takes what the store accepted: the form forgets those drafts, and the ones
// about the interface itself take effect at once — a theme that changed only after
// a restart would look like a setting that does nothing.
func (m Model) saved(edits [][2]string) Model {
	left := map[string]string{}
	for k, v := range m.setEdits {
		left[k] = v
	}
	restart, reconnect := false, false
	for _, e := range edits {
		name, value := e[0], e[1]
		if left[name] == value {
			delete(left, name)
		}
		switch name {
		case "theme":
			if value == "auto" {
				restart = true // the terminal is asked for its background at the start
			} else {
				m = m.withTheme(value)
			}
		case "glyphs":
			m.profile.Glyphs = present.GlyphUnicode
			if value == "ascii" {
				m.profile.Glyphs = present.GlyphASCII
			}
			m.glyphs = present.NewGlyphs(m.profile.Glyphs)
			m = m.withTheme(m.profile.Theme)
		case "mouse":
			m.profile.Mouse = value == "true"
		case "motion":
			m.profile.Motion = value == "true"
		case "clipboard":
			m.clipboard = value == "true"
		case "color", "language":
			restart = true
		case "defaultMode":
			m.firstTime = false // it has been thought about
			if m.conn == nil && !m.connecting {
				m.mode = 0
				m = m.WithMode(int(value[0] - '0'))
			}
		default:
			for _, f := range m.config {
				if f.Name == name && f.Group == "connection" {
					reconnect = m.conn != nil
				}
			}
		}
	}
	m.setEdits = left
	text := m.cat.T("tui.settings.saved")
	if reconnect {
		text += " " + m.cat.T("tui.settings.reconnect")
	}
	if restart {
		text += " " + m.cat.T("tui.settings.restart")
	}
	m.say(text)
	return m
}

// padRich pads a possibly-styled string to w columns, counting glyphs and not
// escape bytes.
func padRich(s string, w int) string {
	if gap := w - lipgloss.Width(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}
