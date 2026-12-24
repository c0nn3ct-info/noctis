package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
)

// The latency column fills itself in: the servers on the screen that have no
// figure yet are measured once, quietly, when the list has stood still for a
// moment. A column of dashes that waited for a key said nothing to a reader who
// did not know the key, and choosing among names alone is choosing blind.

// measureDelay is that moment. Scrolling through a long list does not dial every
// server that passes by. A var, so a test need not wait.
var measureDelay = 300 * time.Millisecond

// measureMsg is its end.
type measureMsg struct{}

// WithAutoLatency makes the interface measure by itself. The launcher asks for
// it; a frame drawn in a test stands still.
func (m Model) WithAutoLatency(on bool) Model {
	m.measures = on
	return m
}

// tunnelled reports whether this machine's traffic goes through the session, a
// check's connects too: the capture answers those itself, at once, whatever
// server they were for.
func (m Model) tunnelled() bool { return m.conn != nil && m.connMeta.Mode == 3 }

// unmeasured is the servers to measure now, none while there is a reason not to.
func (m Model) unmeasured() []string {
	if !m.measures || m.svc == nil || !m.focused || m.screen != ScreenServers || m.connecting || m.stopping ||
		m.tunnelled() || m.held != heldNone || !m.latencyShown() {
		return nil
	}
	rows := m.subServers()
	if !m.sortLatency {
		// Under an order by latency the whole group is measured: a row's place
		// depends on the ones that are not on the screen.
		start, end := m.listWindow(len(rows))
		rows = rows[clamp(start, 0, len(rows)):]
		rows = rows[:clamp(end-start, 0, len(rows))]
	}
	var ids []string
	for i := range rows {
		id := rows[i].ID
		if _, have := m.latency[id]; have || rows[i].UDP || len(rows[i].Unsupported) > 0 || m.pinging[id] || m.measured[id] {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// measureSoon schedules a measurement when there is something to measure. Every
// update passes through here, so nothing that changes the list has to remember it.
func (m Model) measureSoon(cmd tea.Cmd) (Model, tea.Cmd) {
	if m.measuring || len(m.unmeasured()) == 0 {
		return m, cmd
	}
	m.measuring = true
	return m, tea.Batch(cmd, tea.Tick(measureDelay, func(time.Time) tea.Msg { return measureMsg{} }))
}

// measure measures what is on the screen now.
func (m Model) measure() (tea.Model, tea.Cmd) {
	m.measuring = false
	ids := m.unmeasured()
	if len(ids) == 0 {
		return m, nil
	}
	next := make(map[string]bool, len(m.measured)+len(ids))
	for id := range m.measured {
		next[id] = true
	}
	for _, id := range ids {
		next[id] = true
	}
	m.measured = next
	if m.ranked == nil {
		m.ranked = m.latency
	}
	return m, m.pingCmd(newPingRun(ids, false, true))
}

// remeasure lets the servers that gave no figure be measured again, when the
// reader comes back to the window.
func (m *Model) remeasure() { m.measured, m.unheard = nil, nil }

// believable is the answers of a run that say something about the servers. When
// nobody has answered yet, the ones that failed in a run nobody asked for are kept
// back: a laptop with no network would otherwise show every server as down.
func (m *Model) believable(msg pingDoneMsg) []app.PingResult {
	if !msg.auto {
		m.unheard = nil
		return msg.results
	}
	heard := fastestOf(msg.results) >= 0
	for _, r := range m.latency {
		heard = heard || r.OK
	}
	all := append(append([]app.PingResult(nil), m.unheard...), msg.results...)
	if !heard {
		m.unheard = all
		return nil
	}
	m.unheard = nil
	return all
}
