package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The search looks through every group, not the one on the screen: a reader who
// types a name does not have to know which subscription brought it. The groups
// say how many of theirs match, and when the open one has none the first that has
// some is opened.
//
// A server is found by what the reader knows about it: its name, and beside it
// the protocol, the transport and the country. The country is what the flag in a
// name is for the eye, and nothing at all for the keyboard.

// searchHome is where `/` was pressed: where Escape goes back to, and the group
// kept open for as long as anything in it matches.
type searchHome struct{ group, server string }

// openSearch starts typing a query, from here.
func (m *Model) openSearch() {
	s, _ := m.serverAt(m.cursor)
	m.searchFrom = searchHome{group: m.selectedSubKey(), server: s.ID}
	m.filtering, m.pane = true, paneServers
}

// serverAt is the server in a row of the open group.
func (m Model) serverAt(row int) (app.ServerSummary, bool) {
	ss := m.subServers()
	if row < 0 || row >= len(ss) {
		return app.ServerSummary{}, false
	}
	return ss[row], true
}

// filterKey handles input while the query is being typed. The arrows walk the
// matches meanwhile, so the one that is wanted need not be typed to the end.
func (m Model) filterKey(k tea.KeyPressMsg) Model {
	switch k.String() {
	case "esc":
		m.filter, m.filterInput, m.filtering = "", input{}, false
		m.cursor, m.top = 0, 0
		m.openGroup(m.searchFrom.group)
		m.focusServer(m.searchFrom.server)
		m.clampCursor()
		return m
	case "enter":
		m.filtering = false // keep the query, leave text entry
		return m
	case "up", "down", "pgup", "pgdown":
		return m.navigateServers(k)
	}
	next, changed := m.filterInput.key(k)
	m.filterInput = next
	if changed {
		m.search()
	}
	return m
}

// search applies the query as it now reads. It narrowed or widened, so the cursor
// has no row to hold on to: it goes to the first match, in the group the search
// began in when that has one.
func (m *Model) search() {
	m.filter, m.cursor, m.top = m.filterInput.value, 0, 0
	m.openGroup(m.searchFrom.group)
	if len(m.subServers()) == 0 {
		for _, e := range m.subscriptions() {
			if e.found > 0 {
				m.openGroup(e.key)
				break
			}
		}
	}
	m.clampCursor()
}

// openGroup points the left cursor at a group, when it is there.
func (m *Model) openGroup(key string) {
	for i, e := range m.subscriptions() {
		if e.key == key {
			m.subCursor = i
		}
	}
}

// query is the words being looked for, none when nothing is.
func (m Model) query() []string { return strings.Fields(strings.ToLower(m.filter)) }

// searchMemo is the last search worked out. A frame asks which servers match a
// dozen times over, and a library can have thousands of them. It is a cache and no
// more: it answers for the query and the list it was made from, and the list is
// replaced when it changes, never written into.
type searchMemo struct {
	filter  string
	servers []app.ServerSummary
	hits    []bool
}

// hits is which of m.servers match, by their places in it; nil when nothing is
// being looked for and all of them do.
func (m Model) hits() []bool {
	words := m.query()
	if len(words) == 0 || len(m.servers) == 0 {
		return nil
	}
	if c := m.searched; c != nil && c.filter == m.filter && len(c.servers) == len(m.servers) && &c.servers[0] == &m.servers[0] {
		return c.hits
	}
	hits := make([]bool, len(m.servers))
	for i := range m.servers {
		hits[i] = matches(m.servers[i], words)
	}
	if m.searched != nil {
		*m.searched = searchMemo{m.filter, m.servers, hits}
	}
	return hits
}

// matches reports whether a server has every word of a query. A word may stand
// anywhere in the name; of the rest it has to be the beginning, or two letters
// typed for a country would find half the list.
func matches(s app.ServerSummary, words []string) bool {
	name := strings.ToLower(s.Name)
	var about []string
	for _, w := range words {
		if strings.Contains(name, w) {
			continue
		}
		if about == nil {
			about = aboutServer(s)
		}
		if !anyPrefix(about, w) {
			return false
		}
	}
	return true
}

// aboutServer is the words a server is found by beside its name.
func aboutServer(s app.ServerSummary) []string {
	transport, _, _ := strings.Cut(s.Transport, " ") // the path and the host follow it
	text := []string{s.Protocol, shortProto(s.Protocol), transport, s.Security}
	for _, code := range present.NamedCountries(s.Name) {
		text = append(text, present.CountryWords(code)...)
	}
	return strings.Fields(strings.ToLower(strings.Join(text, " ")))
}

func anyPrefix(list []string, w string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, w) {
			return true
		}
	}
	return false
}

// visibleServers is every server the query leaves, in all the groups.
func (m Model) visibleServers() []app.ServerSummary {
	hits := m.hits()
	if hits == nil {
		return m.servers
	}
	out := make([]app.ServerSummary, 0, len(m.servers))
	for i := range m.servers {
		if hits[i] {
			out = append(out, m.servers[i])
		}
	}
	return out
}

// foundElsewhere is how many servers match in the groups that are not open.
func (m Model) foundElsewhere() int {
	n, key := 0, m.selectedSubKey()
	for _, e := range m.subscriptions() {
		if e.key != key {
			n += e.found
		}
	}
	return n
}
