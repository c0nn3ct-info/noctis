package ui

import (
	"sort"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// Choosing a server by how quickly it answers. `f` checks every server on the
// screen and moves the cursor to the quickest; connecting stays the reader's own
// Enter, since a server can answer first and still be the wrong country. `s`
// orders the list by the same figures.

// The latency a reader should notice, in milliseconds, the extension's own
// thresholds: below the first a figure is simply fine and takes no colour.
const (
	latencyWarn = 300
	latencyBad  = 1000
)

// checkable is the servers of a list a TCP check says something about.
func checkable(list []app.ServerSummary) []string {
	ids := make([]string, 0, len(list))
	for _, s := range list {
		if !s.UDP {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// check starts a latency check of ids. The map is replaced rather than written
// into: the model is a value, and a map is shared by every copy of it.
func (m Model) check(ids []string, race bool) (tea.Model, tea.Cmd) {
	next := make(map[string]bool, len(m.pinging)+len(ids))
	for id := range m.pinging {
		next[id] = true
	}
	for _, id := range ids {
		next[id] = true
	}
	if len(m.pinging) == 0 {
		m.ranked = m.latency // the order the list keeps until the answers are in
	}
	m.pinging = next
	run := newPingRun(ids, race, false)
	if race {
		m.race = pingRace{run: run, gen: m.race.gen + 1}
	}
	return m, m.pingCmd(run)
}

// pingRace is a search for the fastest under way.
type pingRace struct {
	run     *pingRun // nil when there is none
	results []app.PingResult
	// sentAt is when the last connect went out, zero until it has.
	sentAt time.Time
	// gen numbers the timers that end a race early.
	gen int
}

// raceMsg is the time by which a server that has not answered is slower than the
// one that leads.
type raceMsg struct{ gen int }

// raceSlack covers the answers that have come and are still being gathered.
const raceSlack = 2 * pingGather

// findFastest checks the servers on the screen and leaves the cursor on the
// quickest once they have answered.
func (m Model) findFastest() (tea.Model, tea.Cmd) {
	runnable := make([]app.ServerSummary, 0, len(m.servers))
	for _, s := range m.subServers() {
		if len(s.Unsupported) == 0 {
			runnable = append(runnable, s)
		}
	}
	ids := checkable(runnable)
	if len(ids) == 0 {
		m.warn(m.cat.T("tui.flash.fastest.nothing"))
		return m, nil
	}
	return m.check(ids, true)
}

// pinged folds a check's answers in, and says what a search for the fastest came
// to: as soon as it is decided, while the servers that lost it are still being
// waited for.
func (m Model) pinged(msg pingDoneMsg) (tea.Model, tea.Cmd) {
	pinging := make(map[string]bool, len(m.pinging))
	for id := range m.pinging {
		pinging[id] = true
	}
	if !msg.part && !msg.auto {
		for _, id := range msg.refs {
			delete(pinging, id)
		}
	}
	latency := make(map[string]app.PingResult, len(m.latency)+len(msg.results))
	for id, r := range m.latency {
		latency[id] = r
	}
	for _, r := range m.believable(msg) {
		latency[r.ID] = r
		delete(pinging, r.ID)
	}
	m.keepFocus(func(m *Model) {
		m.pinging, m.latency = pinging, latency
		if !msg.part && len(pinging) == 0 {
			m.ranked = nil
		}
	})
	var next tea.Cmd
	if msg.part {
		next = msg.run.next
	}
	if msg.auto {
		return m, next
	}
	if msg.err != nil {
		if msg.run == m.race.run {
			m.race = pingRace{gen: m.race.gen}
		}
		m.warn(m.cat.T("tui.flash.checkErr", "error", present.Line(msg.err.Error())))
		return m, next
	}
	if !msg.race || msg.run != m.race.run { // decided already, or another was started
		return m, next
	}
	m.race.results = append(m.race.results[:len(m.race.results):len(m.race.results)], msg.results...)
	if msg.sent {
		m.race.sentAt = clock()
	}
	if !msg.part {
		m.endRace()
		return m, nil
	}
	if best := fastestOf(m.race.results); best >= 0 && !m.race.sentAt.IsZero() {
		m.race.gen++
		gen := m.race.gen
		left := time.Duration(m.race.results[best].LatencyMs)*time.Millisecond + raceSlack - clock().Sub(m.race.sentAt)
		next = tea.Batch(next, tea.Tick(left, func(time.Time) tea.Msg { return raceMsg{gen: gen} }))
	}
	return m, next
}

// endRace names the winner and forgets the race.
func (m *Model) endRace() {
	results := m.race.results
	m.race = pingRace{gen: m.race.gen}
	m.announceFastest(results)
}

// fastestOf is the index of the quickest answer, or -1.
func fastestOf(results []app.PingResult) int {
	best := -1
	for i, r := range results {
		if r.OK && (best < 0 || r.LatencyMs < results[best].LatencyMs) {
			best = i
		}
	}
	return best
}

// announceFastest moves the cursor to the quickest server and names it. The
// cursor moves only while its group is still the one on the screen: a reader who
// went elsewhere while the check ran is told, not carried back.
func (m *Model) announceFastest(results []app.PingResult) {
	best := fastestOf(results)
	if best < 0 {
		m.warn(m.cat.N("tui.flash.fastest.none", len(results)))
		return
	}
	id := results[best].ID
	args := []any{"name", present.Line(results[best].Name), "latency", fmtLatency(results[best].LatencyMs)}
	if m.conn != nil && m.connMeta.ServerID == id {
		m.say(m.cat.T("tui.flash.fastest.current", args...))
		return
	}
	if m.screen == ScreenServers {
		for i, s := range m.subServers() {
			if s.ID == id {
				m.cursor, m.pane = i, paneServers
				m.clampCursor()
				m.say(m.cat.T("tui.flash.fastest", args...))
				return
			}
		}
	}
	m.say(m.cat.T("tui.flash.fastest.elsewhere", args...))
}

// toggleSort switches the server list between the order it came in and the order
// of latency. The cursor stays on the server, not on the row.
func (m Model) toggleSort() (tea.Model, tea.Cmd) {
	m.keepFocus(func(m *Model) { m.sortLatency = !m.sortLatency })
	switch {
	case !m.sortLatency:
		m.say(m.cat.T("tui.flash.sort.off"))
	case len(m.latency) == 0:
		m.say(m.cat.T("tui.flash.sort.unmeasured"))
	default:
		m.say(m.cat.T("tui.flash.sort.on"))
	}
	return m, nil
}

// sortByLatency orders a list in place: the servers that answered, quickest
// first, then the ones not checked, then the ones that did not answer. Within
// each the original order stands.
//
// While a check is under way the order is the one it found: rows that changed
// places with every answer could be neither read nor pressed.
func (m Model) sortByLatency(list []app.ServerSummary) {
	readings := m.latency
	if m.ranked != nil {
		readings = m.ranked
	}
	rank := func(s app.ServerSummary) (int, int64) {
		r, ok := readings[s.ID]
		switch {
		case !ok || s.UDP:
			return 1, 0
		case r.OK:
			return 0, r.LatencyMs
		}
		return 2, 0
	}
	sort.SliceStable(list, func(i, j int) bool {
		ri, mi := rank(list[i])
		rj, mj := rank(list[j])
		if ri != rj {
			return ri < rj
		}
		return mi < mj
	})
}

// keepFocus runs a change to the list and puts the cursor back on the server it
// was on. Without it a refresh or a new order leaves the cursor on the same row
// number, which is now somebody else, and Enter connects to them. The servers
// cursor is kept while another screen is shown, so it is followed there too.
func (m *Model) keepFocus(change func(*Model)) {
	here := m.screen == ScreenServers
	cursor := m.cursor
	if !here {
		cursor = m.screenCursor[ScreenServers]
	}
	key, id := m.selectedSubKey(), ""
	if ss := m.subServers(); cursor >= 0 && cursor < len(ss) {
		id = ss[cursor].ID
	}
	change(m)
	for i, e := range m.subscriptions() {
		if e.key == key {
			m.subCursor = i
		}
	}
	m.clampSubCursor()
	for i, s := range m.subServers() {
		if id == "" || s.ID != id {
			continue
		}
		if here {
			m.cursor = i
		} else {
			m.saveCursorFor(ScreenServers, i)
		}
	}
	if here {
		m.clampCursor()
	}
}

// focusServer puts the servers screen's cursor on one server, opening its group;
// it reports whether the server is there to be focused.
func (m *Model) focusServer(id string) bool {
	for _, s := range m.servers {
		if s.ID != id {
			continue
		}
		key := groupKeyOf(s)
		for i, e := range m.subscriptions() {
			if e.key == key {
				m.subCursor = i
			}
		}
		for i, row := range m.subServers() {
			if row.ID == id {
				m.pane, m.cursor = paneServers, i
				m.clampCursor()
				return true
			}
		}
	}
	return false
}
