package ui

import (
	"strings"

	"noctis/internal/present"
)

// The action registry (§5.5): one semantic action, one definition, referenced
// by the keyboard, the keybar, the palette and the help. The key handler in
// model.go stays the authoritative dispatcher — its per-screen context (d removes
// on Servers but routes direct on Routes, r refreshes here but sets rules there)
// is too contextual for a flat table — but every action the other three show is
// defined here once, and a guard test (registry_test.go) checks the surfaces
// cannot drift from the keys.
//
// An action also knows when it can run. The keybar offers only what would do
// something now, the palette shows the rest with the reason, and a key pressed
// anyway says the same reason rather than nothing: three surfaces, one answer.

// action is one semantic action's definition.
type action struct {
	id       string   // stable identity, e.g. "server.connect"
	key      string   // the key.String() that runs it, for palette dispatch
	label    string   // the key label shown in help (e.g. "p / P", "Enter")
	titleKey string   // i18n key for the help description
	cmdKey   string   // i18n key for the palette's command name; "" keeps it out
	hintKey  string   // i18n key for the keybar's word or two; "" keeps it off
	wordsKey string   // i18n key for other words the palette finds it by
	screens  []Screen // where it applies; nil is global
	// off is why the action cannot run in this state, in a sentence, or "" when
	// it can. nil is an action that always can.
	off func(Model) string
}

// blocked is why the action cannot run now, or "".
func (a action) blocked(m Model) string {
	if a.off == nil {
		return ""
	}
	return a.off(m)
}

// The reasons an action is unavailable, shared by the actions that need the same
// thing.

func offNoServer(m Model) string {
	if _, ok := m.focusedServer(); ok {
		return ""
	}
	return m.cat.T("tui.off.server")
}

// offConnecting is for what a connection takes from the model as it starts: a
// change made while one is on its way would not reach it.
func offConnecting(m Model) string {
	if m.connecting {
		return m.cat.T("tui.off.connecting")
	}
	return ""
}

func offConnect(m Model) string {
	if why := offConnecting(m); why != "" {
		return why
	}
	if why := offNoServer(m); why != "" {
		return why
	}
	if s, _ := m.focusedServer(); len(s.Unsupported) > 0 {
		return m.unsupportedText(s)
	}
	return ""
}

func offNoSession(m Model) string {
	if m.conn != nil || m.connecting {
		return ""
	}
	return m.cat.T("tui.off.session")
}

func offNoAddress(m Model) string {
	switch {
	case m.conn == nil:
		return m.cat.T("tui.off.session")
	case m.connMeta.Mode == 3 || len(m.connMeta.Endpoints) == 0:
		return m.cat.T("tui.off.address")
	}
	return ""
}

func offNoSubscription(m Model) string {
	if strings.HasPrefix(m.selectedSubKey(), "sub:") {
		return ""
	}
	return m.cat.T("tui.off.subscription")
}

// offNoSubject is for the keys that act on whichever pane has the cursor: a
// server on the right, a subscription on the left.
func offNoSubject(m Model) string {
	if m.onServersPane() {
		return offNoServer(m)
	}
	return offNoSubscription(m)
}

func offNoServers(m Model) string {
	if len(m.servers) > 0 {
		return ""
	}
	return m.cat.T("tui.off.servers")
}

// offMeasure is for the keys that time connects to the servers.
func offMeasure(m Model) string {
	if why := offNoServers(m); why != "" {
		return why
	}
	if m.tunnelled() {
		return m.cat.T("tui.off.measure.machine")
	}
	return ""
}

func offPing(m Model) string {
	if why := offNoLatency(m); why != "" {
		return why
	}
	return offMeasure(m)
}

// offNoLatency is for the keys whose whole result is the latency column.
func offNoLatency(m Model) string {
	if why := offNoServers(m); why != "" {
		return why
	}
	if !m.latencyShown() {
		return m.cat.T("tui.off.latency")
	}
	return ""
}

func offCopyLink(m Model) string {
	if why := offNoServer(m); why != "" {
		return why
	}
	if !m.clipboard {
		return m.cat.T("tui.off.clipboard")
	}
	return ""
}

func offNoProfile(m Model) string {
	if _, ok := m.focusedProfile(); ok {
		return ""
	}
	return m.cat.T("tui.off.profile")
}

func offUseProfile(m Model) string {
	if why := offNoProfile(m); why != "" {
		return why
	}
	return offConnecting(m)
}

func offNoActiveProfile(m Model) string {
	if _, ok := m.activeProfile(); !ok {
		return m.cat.T("tui.off.rules")
	}
	return offConnecting(m)
}

func offNoLog(m Model) string {
	if len(m.connLog) > 0 {
		return ""
	}
	return m.cat.T("tui.flash.exportEmpty")
}

func offNoRow(m Model) string {
	if m.hasDetailRow() {
		return ""
	}
	return m.cat.T("tui.detail.none")
}

func offNoStop(m Model) string {
	s, ok := m.focusedSession()
	switch {
	case !ok:
		return m.cat.T("tui.off.session")
	case s.Surface == surfaceBrowser:
		// The browser helper has no stop mailbox: its core is the extension's.
		return m.cat.T("tui.flash.browserStop")
	}
	return ""
}

// actionList is the registry, in a stable order. Entries are grouped by the
// screen they belong to; the palette and help pick and order their own subsets
// by id.
func actionList() []action {
	servers, routes, logs := []Screen{ScreenServers}, []Screen{ScreenRoutes}, []Screen{ScreenLog}
	settings, rules := []Screen{ScreenSettings}, []Screen{screenRules}
	return []action{
		// Global.
		{id: "ui.palette", key: "ctrl+p", label: "ctrl+p", titleKey: "tui.help.palette"},
		{id: "ui.help", key: "?", label: "?", titleKey: "tui.help.help", cmdKey: "tui.cmd.help", hintKey: "tui.hint.help"},
		{id: "ui.quit", key: "q", label: "q", titleKey: "tui.help.quit", cmdKey: "tui.cmd.quit", hintKey: "tui.hint.quit", wordsKey: "tui.words.quit"},
		{id: "ui.cancel", key: "ctrl+c", label: "ctrl+c", titleKey: "tui.help.cancel"},
		{id: "ui.back", key: "esc", label: "esc", titleKey: "tui.help.back", hintKey: "tui.hint.back"},
		// The session is the interface's, not a screen's: these act wherever the
		// reader is.
		{id: "session.disconnect", key: "x", label: "x", titleKey: "tui.help.disconnect", cmdKey: "tui.cmd.disconnect", hintKey: "tui.hint.disconnect", wordsKey: "tui.words.disconnect", off: offNoSession},
		{id: "session.setMode", key: "m", label: "m", titleKey: "tui.help.mode", cmdKey: "tui.cmd.mode", hintKey: "tui.hint.mode", wordsKey: "tui.words.mode", off: offConnecting},
		{id: "session.copyAddress", key: "c", label: "c", titleKey: "tui.help.copyAddress", cmdKey: "tui.cmd.copyAddress", hintKey: "tui.hint.copyAddress", wordsKey: "tui.words.copyAddress", off: offNoAddress},
		{id: "session.check", key: "t", label: "t", titleKey: "tui.help.check", cmdKey: "tui.cmd.check", hintKey: "tui.hint.check", wordsKey: "tui.words.check", off: offNoCheck},

		// Servers.
		{id: "server.connect", key: "enter", label: "↵", titleKey: "tui.help.connect", cmdKey: "tui.cmd.connect", hintKey: "tui.hint.connect", wordsKey: "tui.words.connect", screens: servers, off: offConnect},
		{id: "server.fastest", key: "f", label: "f", titleKey: "tui.help.fastest", cmdKey: "tui.cmd.fastest", hintKey: "tui.hint.fastest", wordsKey: "tui.words.fastest", screens: servers, off: offMeasure},
		{id: "servers.pane", key: "tab", label: "tab / ←→", titleKey: "tui.help.pane", hintKey: "tui.hint.pane", screens: servers},
		{id: "server.details", key: "o", label: "o", titleKey: "tui.help.details", cmdKey: "tui.cmd.details", hintKey: "tui.hint.details", screens: []Screen{ScreenServers, ScreenRoutes, ScreenTunnels}, off: offNoRow},
		{id: "server.add", key: "a", label: "a", titleKey: "tui.help.add", cmdKey: "tui.cmd.add", hintKey: "tui.hint.add", wordsKey: "tui.words.add", screens: servers},
		{id: "server.edit", key: "e", label: "e", titleKey: "tui.help.edit", cmdKey: "tui.cmd.rename", hintKey: "tui.hint.edit", wordsKey: "tui.words.edit", screens: servers, off: offNoSubject},
		{id: "server.ping", key: "p", label: "p / P", titleKey: "tui.help.ping", cmdKey: "tui.cmd.ping", hintKey: "tui.hint.ping", wordsKey: "tui.words.ping", screens: servers, off: offPing},
		{id: "servers.sort", key: "s", label: "s", titleKey: "tui.help.sort", cmdKey: "tui.cmd.sort", hintKey: "tui.hint.sort", wordsKey: "tui.words.sort", screens: servers, off: offNoLatency},
		{id: "subscription.refresh", key: "r", label: "r / R", titleKey: "tui.help.refresh", cmdKey: "tui.cmd.refresh", hintKey: "tui.hint.refresh", wordsKey: "tui.words.refresh", screens: servers, off: offNoSubscription},
		{id: "server.copyUri", key: "y", label: "y", titleKey: "tui.help.copy", cmdKey: "tui.cmd.copy", screens: servers, off: offCopyLink},
		{id: "server.remove", key: "d", label: "d", titleKey: "tui.help.remove", cmdKey: "tui.cmd.remove", hintKey: "tui.hint.remove", wordsKey: "tui.words.remove", screens: servers, off: offNoSubject},
		{id: "ui.undo", key: "u", label: "u", titleKey: "tui.help.undo", cmdKey: "tui.cmd.undo", screens: servers},
		{id: "ui.filter", key: "/", label: "/", titleKey: "tui.help.filter", cmdKey: "tui.cmd.filter", hintKey: "tui.hint.filter", wordsKey: "tui.words.filter", screens: servers, off: offNoServers},

		// Routes. Lowercase acts on the profile under the cursor, uppercase on
		// the screen's own subject — the routing mode (§5.4).
		{id: "profile.select", key: "enter", label: "↵", titleKey: "tui.help.profile.use", cmdKey: "tui.cmd.profile.use", hintKey: "tui.hint.profile.use", screens: routes, off: offUseProfile},
		{id: "profile.rules", key: "right", label: "→ / tab", titleKey: "tui.help.profile.rules", cmdKey: "tui.cmd.profile.rules", hintKey: "tui.hint.profile.rules", wordsKey: "tui.words.profile.rules", screens: routes, off: offNoProfile},
		{id: "profile.create", key: "a", label: "a", titleKey: "tui.help.profile.new", cmdKey: "tui.cmd.profile.new", hintKey: "tui.hint.profile.new", screens: routes},
		{id: "profile.edit", key: "e", label: "e", titleKey: "tui.help.profile.rename", hintKey: "tui.hint.profile.rename", screens: routes, off: offNoProfile},
		{id: "profile.fork", key: "f", label: "f", titleKey: "tui.help.profile.fork", cmdKey: "tui.cmd.profile.fork", hintKey: "tui.hint.profile.fork", screens: routes, off: offNoProfile},
		{id: "profile.remove", key: "d", label: "d", titleKey: "tui.help.profile.remove", hintKey: "tui.hint.remove", screens: routes, off: offNoProfile},
		{id: "profile.export", key: "s", label: "s", titleKey: "tui.help.profile.export", hintKey: "tui.hint.export", screens: routes, off: offNoProfile},
		{id: "profile.import", key: "i", label: "i", titleKey: "tui.help.profile.import", hintKey: "tui.hint.profile.import", screens: routes},
		{id: "routing.global", key: "G", label: "G", titleKey: "tui.help.routing.global", cmdKey: "tui.cmd.routing.global", screens: routes, off: offConnecting},
		{id: "routing.rules", key: "R", label: "R", titleKey: "tui.help.routing.rules", cmdKey: "tui.cmd.routing.rules", screens: routes, off: offNoActiveProfile},
		{id: "routing.direct", key: "D", label: "D", titleKey: "tui.help.routing.direct", cmdKey: "tui.cmd.routing.direct", screens: routes, off: offConnecting},

		// The rules of one profile, a page of the Routes screen.
		{id: "rule.add", key: "a", label: "a", titleKey: "tui.help.rule.add", cmdKey: "tui.cmd.rule.add", hintKey: "tui.hint.rule.add", wordsKey: "tui.words.rule.add", screens: rules, off: offRules},
		{id: "rule.move", key: " ", label: "space", titleKey: "tui.help.rule.move", hintKey: "tui.hint.rule.move", screens: rules, off: offRules},
		{id: "rule.edit", key: "enter", label: "↵ / e", titleKey: "tui.help.rule.edit", hintKey: "tui.hint.edit", screens: rules, off: offRules},
		{id: "rule.remove", key: "d", label: "d", titleKey: "tui.help.rule.remove", hintKey: "tui.hint.remove", screens: rules, off: offNoRule},
		{id: "rule.undo", key: "u", label: "u", titleKey: "tui.help.rule.undo", hintKey: "tui.hint.rule.undo", screens: rules, off: offNoRuleUndo},
		{id: "rule.use", key: "R", label: "R", titleKey: "tui.help.rule.use", cmdKey: "tui.cmd.rule.use", hintKey: "tui.hint.rule.use", screens: rules, off: offUseProfile},
		{id: "rule.copy", key: "f", label: "f", titleKey: "tui.help.profile.fork", hintKey: "tui.hint.profile.fork", screens: rules, off: offNoProfile},
		{id: "rule.back", key: "esc", label: "esc / ←", titleKey: "tui.help.rule.back", screens: rules},

		// Log.
		{id: "log.toggleFollow", key: "f", label: "f", titleKey: "tui.help.follow", hintKey: "tui.hint.follow", screens: logs},
		{id: "log.filterLevel", key: "l", label: "l", titleKey: "tui.help.logLevel", hintKey: "tui.hint.logLevel", screens: logs},
		{id: "log.export", key: "s", label: "s", titleKey: "tui.help.export", cmdKey: "tui.cmd.export", hintKey: "tui.hint.export", screens: logs, off: offNoLog},

		// Tunnels.
		{id: "session.stop", key: "x", label: "x", titleKey: "tui.help.stop", hintKey: "tui.hint.stop", screens: []Screen{ScreenTunnels}, off: offNoStop},

		// Settings.
		{id: "setting.edit", key: "enter", label: "↵", titleKey: "tui.help.settings.edit", hintKey: "tui.hint.settings.edit", screens: settings},
		{id: "setting.toggle", key: " ", label: "space", titleKey: "tui.help.settings.toggle", hintKey: "tui.hint.settings.toggle", screens: settings},
		{id: "setting.field", key: "tab", label: "tab", titleKey: "tui.help.settings.move", hintKey: "tui.hint.settings.move", screens: settings},
		{id: "setting.save", key: "ctrl+s", label: "^s", titleKey: "tui.help.settings.save", hintKey: "tui.hint.settings.save", screens: settings, off: func(m Model) string {
			if m.settingsDirty() {
				return ""
			}
			return m.cat.T("tui.settings.clean")
		}},
	}
}

// actionsByID indexes the registry for lookups.
var actionsByID = func() map[string]action {
	m := make(map[string]action)
	for _, a := range actionList() {
		m[a.id] = a
	}
	return m
}()

// act looks an action up by id; it panics on an unknown id, which a test would
// catch — every id used by the palette and help is a literal in this file.
func act(id string) action {
	a, ok := actionsByID[id]
	if !ok {
		panic("ui: unknown action id " + id)
	}
	return a
}

// refuse says why an action cannot run, and reports whether it was refused. A key
// that does nothing and says nothing is indistinguishable from a broken one.
func (m *Model) refuse(id string) bool {
	why := act(id).blocked(*m)
	if why == "" {
		return false
	}
	m.warn(present.Line(why))
	return true
}

// say puts a one-shot message on the rule above the keybar, where it stays until
// the next key; warn is the same for something that did not work.
func (m *Model) say(text string)  { m.flash, m.flashErr = text, false }
func (m *Model) warn(text string) { m.flash, m.flashErr = text, true }
