package ui

// The action registry (§5.5): one semantic action, one definition, referenced
// by the keyboard, the palette and the help. The key handler in model.go stays
// the authoritative dispatcher — its per-screen context (d removes on Servers
// but routes direct on Routes, r refreshes here but sets rules there) is too
// contextual for a flat table — but every action the palette and help show is
// defined here once, and a guard test (registry_test.go) checks the surfaces
// cannot drift from the keys.

// action is one semantic action's definition.
type action struct {
	id       string   // stable identity, e.g. "server.connect"
	key      string   // the key.String() that runs it, for palette dispatch
	label    string   // the key label shown in help (e.g. "p / P", "Enter")
	titleKey string   // i18n key for the help description
	cmdKey   string   // i18n key for the palette's command name; "" keeps it out
	screens  []Screen // where it applies; nil is global
}

// actionList is the registry, in a stable order. Entries are grouped by the
// screen they belong to; the palette and help pick and order their own subsets
// by id.
func actionList() []action {
	return []action{
		// Global.
		{id: "ui.palette", key: "ctrl+p", label: "ctrl+p", titleKey: "tui.help.palette"},
		{id: "ui.help", key: "?", label: "?", titleKey: "tui.help.help", cmdKey: "tui.cmd.help"},
		{id: "ui.quit", key: "q", label: "q", titleKey: "tui.help.quit", cmdKey: "tui.cmd.quit"},
		{id: "ui.cancel", key: "ctrl+c", label: "ctrl+c", titleKey: "tui.help.cancel"},

		// Servers.
		{id: "server.connect", key: "enter", label: "↵", titleKey: "tui.help.connect", cmdKey: "tui.cmd.connect", screens: []Screen{ScreenServers}},
		{id: "servers.pane", key: "tab", label: "tab / ←→", titleKey: "tui.help.pane", screens: []Screen{ScreenServers}},
		{id: "session.setMode", key: "m", label: "m", titleKey: "tui.help.mode", cmdKey: "tui.cmd.mode", screens: []Screen{ScreenServers}},
		{id: "session.disconnect", key: "x", label: "x", titleKey: "tui.help.disconnect", cmdKey: "tui.cmd.disconnect", screens: []Screen{ScreenServers}},
		{id: "server.details", key: "o", label: "o", titleKey: "tui.help.details", cmdKey: "tui.cmd.details", screens: []Screen{ScreenServers, ScreenRoutes, ScreenTunnels}},
		{id: "server.add", key: "a", label: "a", titleKey: "tui.help.add", cmdKey: "tui.cmd.add", screens: []Screen{ScreenServers}},
		{id: "server.edit", key: "e", label: "e", titleKey: "tui.help.edit", cmdKey: "tui.cmd.rename", screens: []Screen{ScreenServers}},
		{id: "server.ping", key: "p", label: "p / P", titleKey: "tui.help.ping", cmdKey: "tui.cmd.ping", screens: []Screen{ScreenServers}},
		{id: "subscription.refresh", key: "r", label: "r / R", titleKey: "tui.help.refresh", cmdKey: "tui.cmd.refresh", screens: []Screen{ScreenServers}},
		{id: "server.copyUri", key: "y", label: "y", titleKey: "tui.help.copy", cmdKey: "tui.cmd.copy", screens: []Screen{ScreenServers}},
		{id: "server.remove", key: "d", label: "d", titleKey: "tui.help.remove", cmdKey: "tui.cmd.remove", screens: []Screen{ScreenServers}},
		{id: "ui.undo", key: "u", label: "u", titleKey: "tui.help.undo", cmdKey: "tui.cmd.undo", screens: []Screen{ScreenServers}},
		{id: "ui.filter", key: "/", label: "/", titleKey: "tui.help.filter", cmdKey: "tui.cmd.filter", screens: []Screen{ScreenServers}},

		// Routes. Lowercase acts on the profile under the cursor, uppercase on
		// the screen's own subject — the routing mode (§5.4).
		{id: "profile.select", key: "enter", label: "↵", titleKey: "tui.help.profile.use", cmdKey: "tui.cmd.profile.use", screens: []Screen{ScreenRoutes}},
		{id: "profile.create", key: "a", label: "a", titleKey: "tui.help.profile.new", cmdKey: "tui.cmd.profile.new", screens: []Screen{ScreenRoutes}},
		{id: "profile.edit", key: "e", label: "e", titleKey: "tui.help.profile.rename", screens: []Screen{ScreenRoutes}},
		{id: "profile.fork", key: "f", label: "f", titleKey: "tui.help.profile.fork", cmdKey: "tui.cmd.profile.fork", screens: []Screen{ScreenRoutes}},
		{id: "profile.remove", key: "d", label: "d", titleKey: "tui.help.profile.remove", screens: []Screen{ScreenRoutes}},
		{id: "profile.export", key: "s", label: "s", titleKey: "tui.help.profile.export", screens: []Screen{ScreenRoutes}},
		{id: "profile.import", key: "i", label: "i", titleKey: "tui.help.profile.import", screens: []Screen{ScreenRoutes}},
		{id: "routing.global", key: "G", label: "G", titleKey: "tui.help.routing.global", screens: []Screen{ScreenRoutes}},
		{id: "routing.rules", key: "R", label: "R", titleKey: "tui.help.routing.rules", screens: []Screen{ScreenRoutes}},
		{id: "routing.direct", key: "D", label: "D", titleKey: "tui.help.routing.direct", screens: []Screen{ScreenRoutes}},

		// Log.
		{id: "log.toggleFollow", key: "f", label: "f", titleKey: "tui.help.follow", screens: []Screen{ScreenLog}},
		{id: "log.filterLevel", key: "l", label: "l", titleKey: "tui.help.logLevel", screens: []Screen{ScreenLog}},
		{id: "log.export", key: "s", label: "s", titleKey: "tui.help.export", cmdKey: "tui.cmd.export", screens: []Screen{ScreenLog}},

		// Tunnels.
		{id: "session.stop", key: "x", label: "x", titleKey: "tui.help.stop", screens: []Screen{ScreenTunnels}},

		// Settings.
		{id: "setting.edit", key: "enter", label: "↵", titleKey: "tui.help.settings.edit", screens: []Screen{ScreenSettings}},
		{id: "setting.toggle", key: " ", label: "space", titleKey: "tui.help.settings.toggle", screens: []Screen{ScreenSettings}},
		{id: "setting.field", key: "tab", label: "tab", titleKey: "tui.help.settings.move", screens: []Screen{ScreenSettings}},
		{id: "setting.save", key: "ctrl+s", label: "^s", titleKey: "tui.help.settings.save", screens: []Screen{ScreenSettings}},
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
