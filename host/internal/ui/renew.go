package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// Subscriptions are fetched again when their time comes. Each has an interval, the
// provider's or the reader's own, and nothing kept it: a list that says it is
// renewed once a day was as old as the last press of `r`, and its servers stopped
// working one after another.
//
// It happens while the interface is open and looked at, one subscription at a
// time, and says nothing unless something changed. A fetch that failed is written
// in the line over the subscription's servers, like any other.

// renewAgain is the pause after a fetch that failed, or that left no trace in the
// store: the interval would leave a list broken for a day, and the next tick would
// ask a server that is down twenty times a minute.
const renewAgain = 30 * time.Minute

// dueSubscription is the subscription whose time has come, ok false when none.
func (m Model) dueSubscription() (app.SubscriptionSummary, bool) {
	if m.svc == nil || m.renewing != "" || m.refreshing != "" || m.addBusy || m.connecting || m.stopping ||
		m.held != heldNone || m.tunModal() || m.tunRecovering() {
		return app.SubscriptionSummary{}, false
	}
	for _, s := range m.subs {
		if s.IntervalMs <= 0 || m.now.Sub(m.renewed[s.ID]) < renewAgain {
			continue
		}
		wait := time.Duration(s.IntervalMs) * time.Millisecond
		if s.LastError != nil && s.LastAttemptAt >= s.LastSucceededAt {
			wait = min(wait, renewAgain)
		}
		if m.now.Sub(unixTime(max(s.LastAttemptAt, s.LastSucceededAt))) >= wait {
			return s, true
		}
	}
	return app.SubscriptionSummary{}, false
}

// renew fetches the subscription whose time has come, if there is one.
func (m Model) renew() (Model, tea.Cmd) {
	s, ok := m.dueSubscription()
	if !ok {
		return m, nil
	}
	next := make(map[string]time.Time, len(m.renewed)+1)
	for id, at := range m.renewed {
		next[id] = at
	}
	next[s.ID] = m.now
	m.renewed, m.renewing = next, s.ID
	fetch := m.refreshCmd(s.ID, present.Line(s.Name))
	return m, func() tea.Msg {
		msg := fetch().(refreshedMsg)
		msg.auto = true
		return msg
	}
}

// renewAsk is what the reader pressed while a fetch of the interface's own was out.
// It says nothing of itself, so the key looked as if there was nothing to wait
// for; and a second fetch of the same subscription would be refused.
type renewAsk int

const (
	askedNone renewAsk = iota
	askedOne           // r on the subscription being fetched: its result is the answer
	askedAll           // R: every subscription, once this one is in
)

// renewDone takes the result in. Only a change is worth interrupting for, and not
// a message that is still being read; a fetch the reader is waiting for is
// answered like any they asked for.
func (m Model) renewDone(msg refreshedMsg) (tea.Model, tea.Cmd) {
	asked := m.renewAsked
	m.renewing, m.renewAsked = "", askedNone
	switch {
	case asked == askedAll:
		return m, tea.Batch(m.reloadCmd(), m.refreshAllCmd())
	case asked == askedOne:
		m.refreshing = ""
		m.sayRefreshed(msg)
	case msg.err == nil && msg.res != nil && msg.res.Added+msg.res.Removed+msg.res.Updated > 0 && m.flash == "":
		m.sayRefreshed(msg)
	}
	return m, m.reloadCmd()
}
