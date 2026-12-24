package ui

import (
	"noctis/internal/present"
)

// The keybar. It offers what would do something now, in the order a reader is
// likely to want it, and no more than a handful: a line of fourteen keys, cut at
// the frame's edge, taught none of them and offered to stop a connection that was
// not there. The rest are one key away, under `?`, and `? help` and `q quit` are
// kept at the end whatever else has to go.

// maxHints is the most screen hints the keybar draws, on however wide a frame.
const maxHints = 6

// hint is one key on the keybar and what it does here.
type hint struct{ key, label string }

func (h hint) text() string { return h.key + " " + h.label }

// hintIDs is the registry actions worth a place on the keybar in the current
// state, most wanted first.
func (m Model) hintIDs() []string {
	switch m.place() {
	case ScreenServers:
		return m.serverHintIDs()
	case ScreenRoutes:
		return []string{"profile.select", "profile.rules", "profile.create", "profile.import", "profile.edit", "profile.remove", "ui.back"}
	case screenRules:
		if p, _ := m.rulesProfile(); p.Subscription != "" {
			return []string{"rule.copy", "ui.back"}
		}
		if _, ok := m.focusedRule(); !ok {
			return []string{"rule.add", "rule.move", "rule.use", "rule.undo", "ui.back"} // Enter is space there
		}
		return []string{"rule.add", "rule.move", "rule.edit", "rule.remove", "rule.use", "rule.undo", "ui.back"}
	case ScreenTraffic:
		return []string{"session.disconnect", "session.copyAddress", "session.check", "session.setMode", "ui.back"}
	case ScreenLog:
		return []string{"log.toggleFollow", "log.filterLevel", "log.export", "ui.back"}
	case ScreenTunnels:
		return []string{"session.stop", "server.details", "ui.back"}
	case ScreenSettings:
		ids := []string{"setting.edit", "setting.toggle"}
		if m.setPane == paneSections {
			ids = []string{"setting.field"}
		}
		return append([]string{"setting.save"}, append(ids, "ui.back")...)
	}
	return nil
}

// serverHintIDs is hintIDs for the servers screen, whose keys change most with
// what is going on.
func (m Model) serverHintIDs() []string {
	switch {
	case m.connecting:
		return nil // the card's own button is the only thing to do
	case len(m.subscriptions()) == 0:
		return []string{"server.add", "session.setMode"}
	case !m.onServersPane():
		return []string{"servers.pane", "subscription.refresh", "server.fastest", "server.add", "server.edit", "server.remove"}
	case m.deaf():
		return []string{"session.check", "server.connect", "server.fastest", "session.disconnect", "ui.filter", "subscription.refresh"}
	case m.conn != nil:
		return []string{"server.connect", "session.disconnect", "session.copyAddress", "session.setMode", "server.fastest", "ui.filter", "server.add"}
	}
	return []string{"server.connect", "server.fastest", "server.add", "session.setMode", "ui.filter", "subscription.refresh", "server.ping"}
}

// hints is the keybar's screen hints: the actions above that can run, worded for
// the state.
func (m Model) hints() []hint {
	out := make([]hint, 0, maxHints)
	if m.screen == ScreenServers && m.connecting && !m.cancelling {
		out = append(out, hint{"esc", m.cat.T("tui.hint.cancel")})
	}
	if m.screen == ScreenSettings && m.setEditing {
		return []hint{{m.keyName("↵"), m.cat.T("tui.hint.settings.keep")}, {"esc", m.cat.T("tui.hint.cancel")}}
	}
	for _, id := range m.hintIDs() {
		a := act(id)
		if a.blocked(m) != "" {
			continue
		}
		h := hint{m.keyName(keyGlyph(a.key)), m.cat.T(a.hintKey)}
		switch id {
		case "server.connect":
			switch s, _ := m.focusedServer(); {
			case m.conn != nil && m.connMeta.ServerID == s.ID:
				continue // `x disconnect` says it, and Enter is the same key twice
			case m.conn != nil:
				h.label = m.cat.T("tui.hint.switch")
			}
		case "servers.pane":
			h = hint{m.keyName(keyGlyph("enter")), m.cat.T("tui.hint.openGroup")}
		case "profile.select":
			if p, _ := m.focusedProfile(); p.Active {
				h.label = m.cat.T("tui.hint.profile.unuse")
			}
		case "rule.use":
			if p, _ := m.rulesProfile(); p.Active && m.effectiveRouting() == "rules" {
				continue
			}
		case "log.toggleFollow":
			if m.logFollow {
				h.label = m.cat.T("tui.hint.hold")
			}
		case "ui.back":
			if m.screen == ScreenSettings && m.settingsDirty() {
				h.label = m.cat.T("tui.hint.settings.undo")
			}
		}
		out = append(out, h)
		if len(out) == maxHints {
			break
		}
	}
	return out
}

// pinnedHints are the two that are always there: the way to every other key, and
// the way out.
func (m Model) pinnedHints() []hint {
	out := make([]hint, 0, 2)
	for _, id := range []string{"ui.help", "ui.quit"} {
		a := act(id)
		out = append(out, hint{m.keyName(keyGlyph(a.key)), m.cat.T(a.hintKey)})
	}
	return out
}

// hintsWidth is the columns a run of hints takes, two spaces between.
func hintsWidth(hs []hint) int {
	w := 0
	for i, h := range hs {
		if i > 0 {
			w += 2
		}
		w += present.Width(h.text())
	}
	return w
}

// fitHints is the screen hints that fit in avail columns beside the pinned ones,
// then the pinned ones. Hints go whole, from the end: half a word is worse than a
// missing hint. The first is kept however narrow the line — a bar without the
// screen's own action says less than one that runs a little long.
func fitHints(own, pinned []hint, avail int) []hint {
	avail -= hintsWidth(pinned)
	n := 0
	for i := range own {
		if i > 0 && hintsWidth(own[:i+1])+2 > avail {
			break
		}
		n = i + 1
	}
	return append(append(make([]hint, 0, n+len(pinned)), own[:n]...), pinned...)
}
