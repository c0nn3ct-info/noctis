package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// paletteEntry is one action in the command palette: a title to search and show,
// and the key it runs. Running it feeds that key through the normal handler, so
// the palette can never do something the keyboard cannot (§5.5).
type paletteEntry struct {
	nameKey string
	key     string
	// screens is where the entry's key means what its name says; nil is
	// everywhere. Running a palette entry presses its key, and a key means
	// different things on different screens — `a` adds a server here and creates
	// a profile there — so an entry that does not apply is not offered rather
	// than offered and silently doing something else.
	screens []Screen
	// when, if set, further restricts the entry to a state of the model; run, if
	// set, replaces pressing key. Both exist for a command that has no key of
	// its own: removing a subscription is `d` on a pane a narrow terminal never
	// focuses, so the palette is the only way to it there.
	when func(Model) bool
	run  func(Model) (tea.Model, tea.Cmd)
}

// paletteAll is every action the palette offers, in order: the six screens,
// then the server actions, drawn from the registry (§5.5) so a palette entry and
// its key cannot drift.
func paletteAll() []paletteEntry {
	out := []paletteEntry{
		{nameKey: "tui.screen.servers", key: "1"},
		{nameKey: "tui.screen.routes", key: "2"},
		{nameKey: "tui.screen.traffic", key: "3"},
		{nameKey: "tui.screen.log", key: "4"},
		{nameKey: "tui.screen.tunnels", key: "5"},
		{nameKey: "tui.screen.settings", key: "6"},
	}
	// The actions the palette offers, by id. Each is named as a command rather
	// than described as a key, the way aria2t's palette reads.
	for _, id := range []string{
		"server.connect", "server.add", "server.edit", "server.ping",
		"subscription.refresh", "session.setMode", "session.disconnect",
		"server.details", "server.copyUri", "server.remove", "ui.undo",
		"ui.filter", "profile.select", "profile.create", "profile.fork",
		"log.export", "ui.help", "ui.quit",
	} {
		a := act(id)
		out = append(out, paletteEntry{nameKey: a.cmdKey, key: a.key, screens: a.screens})
	}
	out = append(out, paletteEntry{
		nameKey: "tui.cmd.removeSub",
		screens: []Screen{ScreenServers},
		// The manual bucket is not a subscription and has nothing to remove.
		when: func(m Model) bool { return strings.HasPrefix(m.selectedSubKey(), "sub:") },
		run:  Model.askRemoveSubscription,
	})
	return out
}

// paletteRowCount is how many commands fit at once: the flat path spends four
// rows on the title, the query, a blank line and the buttons; the rich modal
// spends four more on its border, padding and the blank above the buttons.
func (m Model) paletteRowCount() int {
	n := m.height - 4
	if m.rich {
		n = m.height - 8
	}
	if n < 3 {
		return 3
	}
	return n
}

// paletteWindow is the slice of matches on screen, kept around the cursor so
// moving down a long list scrolls it rather than running off the end.
func (m Model) paletteWindow(entries []paletteEntry) (int, []paletteEntry) {
	start, end := windowAround(m.paletteCursor, len(entries), m.paletteRowCount())
	return start, entries[start:end]
}

// paletteFiltered is the entries that apply here and match the query,
// case-insensitively.
func (m Model) paletteFiltered() []paletteEntry {
	q := strings.ToLower(m.paletteInput.value)
	all := paletteAll()
	out := make([]paletteEntry, 0, len(all))
	for _, e := range all {
		if !e.appliesTo(m.screen) || (e.when != nil && !e.when(m)) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(m.cat.T(e.nameKey)), q) {
			continue
		}
		out = append(out, e)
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

// renderPalette draws the palette overlay: the query, then the matching actions
// with the cursor marked.
func (m Model) renderPalette() string {
	lines := []string{
		" " + m.cat.T("tui.pal.title"),
		" " + m.cat.T("tui.pal.prompt") + m.paletteInput.view(m.width-4, nil),
		"",
	}
	entries := m.paletteFiltered()
	if len(entries) == 0 {
		lines = append(lines, " "+m.cat.T("tui.pal.none"))
	}
	start, win := m.paletteWindow(entries)
	for i, e := range win {
		lines = append(lines, caret(start+i == m.paletteCursor)+m.paletteRow(e))
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// paletteNameW is the column the command names occupy, so every key lands in
// the same place down the list.
const paletteNameW = 36

// paletteRow is one command: its name, then the key that runs it — the palette
// teaches the keyboard rather than replacing it (§5.5).
func (m Model) paletteRow(e paletteEntry) string {
	return padCol(m.cat.T(e.nameKey), paletteNameW, false) + keyGlyph(e.key)
}

// keyGlyph is how a key is written for a reader: the same glyphs the keybar and
// the help use, so one key is never spelled two ways.
func keyGlyph(key string) string {
	if key == "enter" {
		return "↵"
	}
	return key
}
