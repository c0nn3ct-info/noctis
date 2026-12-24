package ui

import (
	"encoding/base64"
	"strings"

	"noctis/internal/present"
)

// Adding: one field for everything that can be added. A reader holding a string
// from a panel rarely knows whether it is a subscription or a server, and asking
// them to say so first is asking them to do the program's work. The field reads
// what is in it and says what it took it for; Tab overrides the one guess that can
// be wrong, an http link, which is a subscription's address as often as a proxy.

// addKind is what the add field holds, as far as it can be told.
type addKind int

const (
	addNothing addKind = iota
	addSubscription
	addLinks // one or more share links
	addText  // a subscription's body, or the start of something
)

// addWhat reads the field.
func (m Model) addWhat() (addKind, int) {
	fields := splitLinks(m.addInput.value)
	switch {
	case len(fields) == 0:
		return addNothing, 0
	case m.addSub:
		return addSubscription, 1
	}
	links := 0
	for _, f := range fields {
		if strings.Contains(f, "://") {
			links++
		}
	}
	if links > 0 {
		return addLinks, links
	}
	return addText, 0
}

// addSwitchable reports whether Tab changes anything: only an http link has two
// readings.
func (m Model) addSwitchable() bool {
	fields := strings.Fields(m.addInput.value)
	return len(fields) == 1 && (strings.HasPrefix(fields[0], "http://") || strings.HasPrefix(fields[0], "https://"))
}

// addNote is what the overlay says under the field, in order of what matters: a
// fetch in flight, then why the last attempt stored nothing, and otherwise what
// the field is being read as.
func (m Model) addNote(w int) ([]string, tone) {
	switch {
	case m.addBusy:
		text := m.cat.T("tui.add.fetching")
		if mark := m.spinner(""); mark != "" {
			text = mark + " " + text
		}
		return []string{text}, toneBusy
	case m.addErr:
		key := "tui.add.invalid"
		if m.addSub {
			key = "tui.add.invalidSub"
		}
		var out []string
		if m.addReason != "" {
			out = wrapWidth(m.addReason, w)
		}
		return append(out, wrapWidth(m.cat.T(key), w)...), toneBad
	}
	switch kind, n := m.addWhat(); kind {
	case addSubscription:
		return m.addRead("tui.add.is.sub", "tui.add.tab.link", w), toneGood
	case addLinks:
		if m.addSwitchable() {
			return m.addRead("tui.add.is.proxy", "tui.add.tab.sub", w), toneGood
		}
		return wrapWidth(m.cat.N("tui.add.is.links", n), w), toneGood
	case addText:
		if looksLikeBase64(m.addInput.value) {
			return wrapWidth(m.cat.T("tui.add.is.text"), w), toneGood
		}
		return wrapWidth(m.cat.T("tui.add.is.unknown"), w), toneDim
	}
	return wrapWidth(m.cat.T("tui.add.what"), w), toneDim
}

// addRead is a reading and, where Tab can change it, how.
func (m Model) addRead(key, tabKey string, w int) []string {
	out := wrapWidth(m.cat.T(key), w)
	if m.addSwitchable() {
		out = append(out, wrapWidth(m.cat.T(tabKey), w)...)
	}
	return out
}

// looksLikeBase64 reports whether s could be a subscription's body copied out of a
// panel: one long run of the alphabet.
func looksLikeBase64(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 24 || strings.ContainsAny(s, " .") {
		return false
	}
	s = strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(s), "=")
	_, err := base64.RawStdEncoding.DecodeString(s)
	return err == nil
}

// addLines is the overlay's content at width w: the title, the field, the note.
// The note keeps its two lines whatever it says, so the box does not change height
// under the text being typed.
func (m Model) addLines(w int) []string {
	prompt := m.cat.T("tui.add.prompt")
	lines := []string{
		m.paint(toneStrong, m.cat.T("tui.add.title")), "",
		m.paint(toneKey, prompt) + m.paint(toneText, m.addInput.view(w-present.Width(prompt))),
		"",
	}
	note, tone := m.addNote(w)
	for _, ln := range note {
		lines = append(lines, m.paint(tone, ln))
	}
	for i := len(note); i < 2; i++ {
		lines = append(lines, "")
	}
	return lines
}

// renderAdd draws the add overlay on the flat path: a single temporary layer, like
// the others.
func (m Model) renderAdd() string {
	lines := make([]string, 0, 8)
	for _, ln := range m.addLines(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}
