package tun

import (
	"errors"
	"fmt"
	"time"
)

// guardStopWait bounds how long the guard (and Shutdown) wait for the watcher
// to kill nft monitor after stop. A var so tests can shorten it.
var guardStopWait = 2 * time.Second

// filterHeld is whether the journal says the filter must be loaded in this phase:
// every phase from FilterUp up to, not including, FilterDown. A teardown that
// failed keeps the filter at Stopping or CaptureDown, and it stays protected.
func filterHeld(s Step) bool {
	switch s {
	case FilterUp, CaptureUp, Active, Blocked, Stopping, CaptureDown:
		return true
	}
	return false
}

// filterIface is the interface the filter's rules name in this phase. Once the
// capture is blocked or being torn down none runs (and after a reboot its utun
// may not exist), so only loopback, the gateway group and the link protocols
// leave: exactly the blocked state.
func filterIface(rec *Record) string {
	switch rec.Phase {
	case FilterUp, CaptureUp, Active:
		return rec.Interface
	}
	return ""
}

// guardFilter runs until stop is closed: on each FilterChanges report and each
// FilterCheck tick it calls checkFilter. It never holds m.op between checks.
// Before it ends it waits for the watcher to stop, then closes m.guardDone, so
// Shutdown can leave no nft monitor behind.
func (m *Manager) guardFilter(stop <-chan struct{}) {
	var changes <-chan struct{}
	if m.cfg.FilterChanges != nil {
		changes = m.cfg.FilterChanges(stop)
	}
	watched := changes
	defer func() {
		defer close(m.guardDone)
		if watched == nil {
			return
		}
		timer := time.NewTimer(m.stopWait)
		defer timer.Stop()
		for {
			select {
			case _, ok := <-watched:
				if !ok {
					return
				}
			case <-timer.C:
				return
			}
		}
	}()
	var tick <-chan time.Time
	if m.cfg.FilterCheck > 0 {
		t := time.NewTicker(m.cfg.FilterCheck)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-stop:
			return
		case _, ok := <-changes:
			if !ok {
				// The watcher stopped; a closed channel would fire forever.
				changes = nil
				continue
			}
		case <-tick:
		}
		// A report or tick can win the select against a closed stop; no check
		// may start once shutdown began.
		select {
		case <-stop:
			return
		default:
		}
		m.checkFilter()
	}
}

// checkFilter loads the filter again when the journal says it must be up and
// what the system holds is not it. It takes m.op itself, so a caller must not
// hold it. A report is not proof: our own Load also deletes the table before it
// adds it, so the table is always read back first. On macOS it also switches
// pf back on when another program switched it off.
func (m *Manager) checkFilter() {
	m.op.Lock()
	defer m.op.Unlock()
	if m.closed || m.rec == nil || !filterHeld(m.rec.Phase) {
		return
	}
	iface := filterIface(m.rec)
	rendered, err := m.cfg.PF.Render(iface, m.cfg.GatewayGID, m.rec.Spec.LANPolicy)
	if err != nil {
		m.reportOnce(err)
		return
	}
	back, rerr := m.cfg.PF.Rules(Anchor)
	rulesOK := rerr == nil && m.cfg.PF.Verify(rendered, back) == nil
	on, err := m.cfg.PF.Enabled()
	if err != nil {
		// Not knowing is not acting: a misread status must not take enable
		// references on every tick.
		m.reportOnce(fmt.Errorf("could not read whether the packet filter is on: %w", err))
		return
	}
	if rulesOK && on {
		// What is in place is what is wanted: the reference for the next
		// check, also for a filter this process found rather than loaded.
		m.loaded, m.loadedIface = rendered, iface
		m.guardLast = ""
		return
	}
	// The set wanted changed while the engine still holds the one loaded
	// last: nobody removed anything, the machine's interfaces moved (on
	// Windows every internal Hyper-V switch that comes or goes does this).
	changed := !rulesOK && rerr == nil && m.loaded != "" && rendered != m.loaded &&
		m.cfg.PF.Verify(m.loaded, back) == nil
	// The capture interface moved (the capture went down, or came back): the
	// change is the Manager's own, so it is applied without a report.
	ownChange := changed && iface != m.loadedIface
	if !on {
		if err := m.renewToken(); err != nil {
			m.reportOnce(fmt.Errorf("the packet filter was switched off by another program and could not be switched on again: %w", err))
			return
		}
	}
	if !rulesOK {
		// The flush that removed our table removed the keeper too.
		m.keepTracking()
		if lerr := m.loadAnchor(iface, m.rec.Spec.LANPolicy); lerr != nil {
			if changed {
				m.reportOnce(fmt.Errorf("the network interfaces changed and the filter could not be updated: %w", lerr))
			} else {
				m.reportOnce(fmt.Errorf("the firewall table was removed by another program and could not be loaded again: %w", lerr))
			}
			return
		}
	}
	// A repair is a new event, so it is reported every time.
	m.guardLast = ""
	if !on {
		m.cfg.Report(errors.New("the packet filter was switched off by another program and has been switched on again"))
	}
	switch {
	case ownChange:
	case changed:
		m.cfg.Report(errors.New("the network interfaces changed; the filter was updated"))
	case !rulesOK:
		m.cfg.Report(errors.New("the firewall table was removed by another program and has been loaded again"))
	}
}

// reportOnce reports a failure unless it is the one reported last, so a stuck
// reload is not repeated on every tick. Held under m.op.
func (m *Manager) reportOnce(err error) {
	if err.Error() == m.guardLast {
		return
	}
	m.guardLast = err.Error()
	m.cfg.Report(err)
}
