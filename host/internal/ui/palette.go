package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/present"
)

// paletteEntry is one line of the command palette: a title to search and show,
// and the key it runs. Running it feeds that key through the normal handler, so
// the palette can never do something the keyboard cannot (§5.5).
type paletteEntry struct {
	nameKey  string
	label    string // the title itself, for an entry the catalog cannot name
	wordsKey string // other words it is found by
	key      string
	// screens is where the entry's key means what its name says; nil is
	// everywhere. Running a palette entry presses its key, and a key means
	// different things on different screens — `a` adds a server here and creates
	// a profile there — so an entry that does not apply is not offered rather
	// than offered and silently doing something else.
	screens []Screen
	// off is why the entry cannot run now; it is still listed, dimmed, with the
	// reason. A command that vanishes teaches the reader it does not exist.
	off func(Model) string
	// when, if set, further restricts the entry to a state of the model; run, if
	// set, replaces pressing key. Both exist for a command that has no key of
	// its own: removing a subscription is `d` on a pane a narrow terminal never
	// focuses, so the palette is the only way to it there.
	when func(Model) bool
	run  func(Model) (tea.Model, tea.Cmd)
}

// title is the entry's name as shown.
func (e paletteEntry) title(m Model) string {
	if e.label != "" {
		return e.label
	}
	return m.cat.T(e.nameKey)
}

// blocked is why the entry cannot run now, or "".
func (e paletteEntry) blocked(m Model) string {
	if e.off == nil {
		return ""
	}
	return e.off(m)
}

// paletteAll is every action the palette offers, in order: what is most often
// wanted first, the screens last, drawn from the registry (§5.5) so a palette
// entry and its key cannot drift.
func paletteAll() []paletteEntry {
	var out []paletteEntry
	// The actions the palette offers, by id. Each is named as a command rather
	// than described as a key, the way aria2t's palette reads.
	for _, id := range []string{
		"server.connect", "server.fastest", "session.disconnect", "session.setMode",
		"session.copyAddress", "session.check", "server.add", "ui.filter", "servers.sort", "server.ping",
		"subscription.refresh", "server.details", "server.edit", "server.copyUri",
		"server.remove", "ui.undo", "rule.add", "rule.use", "profile.select", "profile.rules", "profile.create", "profile.fork",
		"routing.global", "routing.rules", "routing.direct", "log.export",
	} {
		a := act(id)
		e := paletteEntry{nameKey: a.cmdKey, wordsKey: a.wordsKey, key: a.key, screens: a.screens, off: a.off}
		if id == "session.disconnect" {
			// The key acts on the row under the cursor on the Tunnels screen; the
			// command is about the interface's own session wherever it is run.
			e.run = Model.disconnectOwn
		}
		out = append(out, e)
	}
	out = append(out, paletteEntry{
		nameKey: "tui.cmd.removeSub",
		screens: []Screen{ScreenServers},
		// The manual bucket is not a subscription and has nothing to remove.
		when: func(m Model) bool { return strings.HasPrefix(m.selectedSubKey(), "sub:") },
		run:  Model.askRemoveSubscription,
	})
	for s := ScreenServers; s <= screenCount; s++ {
		out = append(out, paletteEntry{nameKey: screenKey(s), wordsKey: "tui.words.screen", key: numLabel(int(s))})
	}
	for _, id := range []string{"ui.help", "ui.quit"} {
		a := act(id)
		out = append(out, paletteEntry{nameKey: a.cmdKey, wordsKey: a.wordsKey, key: a.key})
	}
	return out
}

// maxPaletteRows is the most commands shown at once; past it a list is scrolled
// or, better, searched.
const maxPaletteRows = 12

// paletteRowCount is how many commands fit at once: the flat path spends four
// rows on the title, the query, a blank line and the buttons; the rich modal
// spends four more on its border, padding and the blank above the buttons.
func (m Model) paletteRowCount() int {
	n := m.height - 4
	if m.rich {
		n = m.height - 8
	}
	return clamp(n, 3, maxPaletteRows)
}

// paletteWindow is the slice of matches on screen, kept around the cursor so
// moving down a long list scrolls it rather than running off the end.
func (m Model) paletteWindow(entries []paletteEntry) (int, []paletteEntry) {
	start, end := windowAround(m.paletteCursor, len(entries), m.paletteRowCount())
	return start, entries[start:end]
}

// matchWords reports whether every word of the query is found in text, in any
// order: "copy address" and "address copy" are the same wish.
func matchWords(query, text string) bool {
	text = strings.ToLower(text)
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// maxPaletteServers bounds the servers a query brings up beside the commands.
const maxPaletteServers = 20

// paletteFiltered is the entries that apply here and match the query: the ones
// that can run, then the servers it names, then the ones that cannot run now.
func (m Model) paletteFiltered() []paletteEntry {
	q := strings.TrimSpace(m.paletteInput.value)
	var ready, blocked []paletteEntry
	for _, e := range paletteAll() {
		if !e.appliesTo(m.place()) || (e.when != nil && !e.when(m)) {
			continue
		}
		text := e.title(m)
		if e.wordsKey != "" {
			text += " " + m.cat.T(e.wordsKey)
		}
		switch {
		case !matchWords(q, text):
		case e.blocked(m) != "":
			blocked = append(blocked, e)
		default:
			ready = append(ready, e)
		}
	}
	if q != "" {
		ready = append(ready, m.paletteServers(q)...)
	}
	return append(ready, blocked...)
}

// paletteServers is the servers a query names, whatever screen is showing and
// whatever group they are in: with a few hundred of them, typing part of a name is
// the shortest way to one.
func (m Model) paletteServers(q string) []paletteEntry {
	if m.connecting || m.stopping {
		return nil
	}
	var out []paletteEntry
	for i := range m.servers {
		s := m.servers[i]
		if len(s.Unsupported) > 0 || (m.conn != nil && m.connMeta.ServerID == s.ID) {
			continue
		}
		label := m.cat.T("tui.cmd.connectTo", "server", present.Line(s.Name))
		if !matchWords(q, label) {
			continue
		}
		out = append(out, paletteEntry{label: label, run: func(m Model) (tea.Model, tea.Cmd) {
			next, _ := m.openScreen(ScreenServers)
			m = next.(Model)
			m.filter, m.filterInput = "", input{}
			m.focusServer(s.ID)
			return m.connectTo(s.ID)
		}})
		if len(out) == maxPaletteServers {
			break
		}
	}
	return out
}

// appliesTo reports whether the entry's key means what its name says on this
// screen.
func (e paletteEntry) appliesTo(s Screen) bool {
	if len(e.screens) == 0 {
		return true
	}
	for _, allowed := range e.screens {
		if allowed == s {
			return true
		}
	}
	return false
}

// paletteKey drives the palette: type to search, arrows to move, Enter to run,
// Esc to close.
func (m Model) paletteKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "ctrl+p":
		m.closePalette()
		return m, nil
	case "up":
		m.paletteCursor--
		m.clampPalette()
		return m, nil
	case "down":
		m.paletteCursor++
		m.clampPalette()
		return m, nil
	case "enter":
		entries := m.paletteFiltered()
		if m.paletteCursor < 0 || m.paletteCursor >= len(entries) {
			m.closePalette()
			return m, nil
		}
		e := entries[m.paletteCursor]
		m.closePalette()
		if e.run != nil {
			return e.run(m)
		}
		return m.key(pressOf(e.key))
	}
	next, changed := m.paletteInput.key(k)
	m.paletteInput = next
	if changed {
		// The list under the query has changed; start from its top.
		m.paletteCursor = 0
	}
	return m, nil
}

func (m *Model) closePalette() {
	m.palette, m.paletteInput, m.paletteCursor = false, input{}, 0
}

func (m *Model) clampPalette() {
	n := len(m.paletteFiltered())
	if n == 0 {
		m.paletteCursor = 0
		return
	}
	if m.paletteCursor < 0 {
		m.paletteCursor = 0
	}
	if m.paletteCursor >= n {
		m.paletteCursor = n - 1
	}
}

// pressOf builds a key press for a single-character keystroke, so the palette
// can replay an action's key through the normal handler.
func pressOf(s string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

// paletteLines is the overlay's content at width w: the query, then the matching
// commands with the cursor marked. The list keeps its height however few match, so
// the box does not jump under the query being typed.
func (m Model) paletteLines(w int) []string {
	prompt, entries := m.cat.T("tui.pal.prompt"), m.paletteFiltered()
	title, place := m.cat.T("tui.pal.title"), ""
	if len(entries) > 0 {
		// The list is longer than the box: the counter says so, as the keybar's
		// does for the lists behind it.
		place = itoaRich(m.paletteCursor+1) + "/" + itoaRich(len(entries))
	}
	lines := []string{
		m.paint(toneStrong, padCol(title, w-present.Width(place), false)) + m.paint(toneDim, place),
		m.paint(toneKey, prompt) + m.paint(toneText, m.paletteInput.view(w-present.Width(prompt))),
		"",
	}
	if len(entries) == 0 {
		lines = append(lines, m.paint(toneDim, m.cat.T("tui.pal.none")))
	}
	start, win := m.paletteWindow(entries)
	for i, e := range win {
		lines = append(lines, m.paletteRow(e, start+i == m.paletteCursor, w))
	}
	for n := len(lines); n < 3+m.paletteRowCount(); n++ {
		lines = append(lines, "")
	}
	return lines
}

// renderPalette draws the palette on the flat path.
func (m Model) renderPalette() string {
	lines := make([]string, 0, 3+maxPaletteRows)
	for _, ln := range m.paletteLines(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// paletteKeyW is the column the keys take, at the start of the line where the eye
// finds them.
const paletteKeyW = 8

// paletteRow is one command: the key that runs it, then its name — the palette
// teaches the keyboard rather than replacing it (§5.5) — and, for one that cannot
// run now, why.
func (m Model) paletteRow(e paletteEntry, focused bool, w int) string {
	mark, name, note := "  ", toneText, ""
	if focused {
		mark, name = m.caretMark(), toneStrong
	}
	if why := e.blocked(m); why != "" {
		name, note = toneDim, "  "+why
	}
	title := truncEllipsis(e.title(m), w-2-paletteKeyW)
	left := m.paintRow(focused, toneKey, mark+padCol(m.keyName(keyGlyph(e.key)), paletteKeyW, false)) + m.paintRow(focused, name, title)
	room := w - 2 - paletteKeyW - present.Width(title)
	return m.selectFlat(focused, left+m.paintRow(focused, toneDim, padCol(truncEllipsis(note, room), room, false)))
}

// keyGlyph is how a key is written for a reader: the same glyphs the keybar and
// the help use, so one key is never spelled two ways.
func keyGlyph(key string) string {
	switch key {
	case "enter":
		return "↵"
	case " ":
		return "space"
	case "ctrl+s":
		return "^s"
	case "right":
		return "→"
	}
	return key
}
