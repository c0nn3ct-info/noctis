// Package ui is the terminal interface: a thin renderer over internal/app, so
// every action it takes is the same call the CLI makes, with the same errors
// and the same exit meaning (§3.2). It owns no domain logic; it turns app data
// into frames and key presses into app calls.
//
// The model is deterministic given its inputs — size, the resolved presentation
// profile, and a data snapshot — so a frame can be checked against a golden
// string without a terminal.
package ui

import (
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

// Screen is one of the six top-level views (§5.2).
type Screen int

const (
	ScreenServers Screen = iota + 1
	ScreenRoutes
	ScreenTraffic
	ScreenLog
	ScreenTunnels
	ScreenSettings
	screenCount = ScreenSettings
)

// screenKey is the i18n key for a screen's tab label.
func screenKey(s Screen) string {
	switch s {
	case ScreenServers:
		return "tui.screen.servers"
	case ScreenRoutes:
		return "tui.screen.routes"
	case ScreenTraffic:
		return "tui.screen.traffic"
	case ScreenLog:
		return "tui.screen.log"
	case ScreenTunnels:
		return "tui.screen.tunnels"
	case ScreenSettings:
		return "tui.screen.settings"
	}
	return ""
}

// minWidth and minHeight are the smallest frame the interface draws — the
// reference frame of §0 and §5.9; below it a single line asks for more room
// rather than a broken layout (§5.2).
const (
	minWidth  = 60
	minHeight = 14
)

// Model is the whole interface state.
type Model struct {
	cat     *i18n.Catalog
	profile present.Profile
	glyphs  present.Glyphs
	th      theme
	rs      richStyles
	rich    bool // draw the full Tokyo Night chrome (borders, badges, colour)
	svc     Service

	screen Screen
	width  int
	height int

	// The data snapshots each screen renders. They are seeded before the
	// program runs and refreshed by messages; the model computes nothing from
	// the store itself.
	servers  []app.ServerSummary
	profiles []app.ProfileSummary
	sessions []Session
	config   []app.ConfigEntry

	// cursor is the focused row on the current screen, an index into its visible
	// list; top is the first row drawn, so a long list scrolls. Focus is
	// separate from the stored selection (§5.6): moving the cursor connects
	// nothing. screenCursor and screenTop hold each other screen's position while
	// it is not shown, so switching screens returns to where you were.
	cursor       int
	top          int
	screenCursor map[Screen]int
	screenTop    map[Screen]int

	// filter narrows the servers list by name; filtering is true while the
	// query is being typed, when single-key commands yield to text entry (§5.4).
	// filterInput is the field behind it, so the query can be edited rather than
	// only appended to; filter is its value, which everything else matches on.
	filter      string
	filterInput input
	filtering   bool

	// latency holds the last ping result per server id; pinging marks the ones
	// a result is awaited for, so the list shows progress without a fake zero.
	latency map[string]app.PingResult
	pinging map[string]bool

	// The servers screen is master-detail: a left pane of subscriptions (and the
	// manual bucket) and a right pane of the selected subscription's servers.
	// pane is which side has focus; subCursor is the row in the left pane, cursor
	// the row in the right.
	pane      paneFocus
	subCursor int

	// The Settings form (§5.7). setSection and setField are the cursor in its two
	// panes; setPane is which has focus. setEdits are the values changed but not
	// yet saved — the form is a draft until ^s, so a half-typed port never
	// reaches the store — and setErr names the one the store refused.
	setPane    settingsPane
	setSection int
	setField   int
	setEditing bool
	setInput   input
	setEdits   map[string]string
	setErr     string
	setErrName string

	// profileDetail is the focused routing profile in full — its rules by
	// bucket — fetched on demand rather than on every tick, since only one
	// profile is ever on screen. profileDetailID is whose it is.
	profileDetail   app.ProfileDetail
	profileDetailID string

	// showHelp is the context-help overlay, one temporary layer over the screen
	// (§5.2); any key closes it. helpTop scrolls it when the reference is taller
	// than the frame, so no binding is clipped off a short window.
	showHelp bool
	helpTop  int

	// confirm is the pending destructive action awaiting a yes/no (§5.8); its
	// target and shown name travel with it.
	confirm      confirmKind
	confirmID    string
	confirmName  string
	confirmCount int // how many servers a subscription removal takes with it

	// adding is the add overlay: a text field for share links, or, with addSub,
	// for a subscription URL. addErr marks an attempt that stored nothing, so the
	// field stays open to fix it, and addReason says why when the answer did.
	// addBusy holds the overlay while a subscription's first fetch is out.
	adding    bool
	addSub    bool
	addBusy   bool
	addInput  input
	addErr    bool
	addReason string

	// renaming is the single-field text overlay: it renames the focused server,
	// or edits a free-form setting, chosen by renameKind. renameID is the target
	// (a server id, or a setting name); renameErr marks a value the store
	// rejected, so the field stays open to fix it.
	renaming    bool
	renameKind  renameKind
	renameInput input
	renameID    string
	renameErr   bool

	// palette is the command palette (§5.5): a searchable list of actions, each
	// one the same key it lists, so the palette and the keyboard cannot drift.
	palette       bool
	paletteInput  input
	paletteCursor int

	// The server editor (§5.7): the form's rows, which one has focus, whether it
	// is open for typing, and the store's reason for refusing an apply. It holds
	// the full record while it is open, credentials included — the store keeps
	// them in the clear and an editor that could not correct one would not be an
	// editor — and never draws them unmasked.
	editing    bool
	editTarget editTarget
	editID     string
	editFields []editField
	editCursor int
	editActive bool
	editErr    string

	// showDetail is the full server-detail overlay (§5.4: o), the same on a wide
	// and a narrow terminal.
	showDetail bool

	// conn is the session the interface owns, nil when none. connecting marks a
	// start in flight; connLog is the core's output, sanitised, for the Log
	// screen; connErr is the last connect failure or the core's exit.
	conn       Conn
	connMeta   ConnMeta
	connecting bool
	connectID  string
	connLog    []string
	connErr    string
	// The Log screen's own view of that ring (§5.4: log.toggleFollow). logFollow
	// pins the view to the tail; scrolling releases it and logTop becomes the
	// first visible line. logLevel is the minimum level a line must carry to
	// show. logDropped counts the lines the ring evicted and logBytes is what it
	// currently holds, so the screen can say what it is not showing (§5.12: the
	// dropped counter is visible).
	logFollow  bool
	logTop     int
	logLevel   int
	logDropped int
	logBytes   int
	// traffic is the live stats of the session: cumulative bytes, the speed
	// since the last sample, and whether the core reports any (xray does not).
	trafUp, trafDown           int64
	trafUpSpeed, trafDownSpeed int64
	trafAt                     time.Time
	trafOK                     bool
	// downHist and upHist keep the last minutes of speed samples so the Traffic
	// screen can draw the shape of the session, not only its instant. They are
	// rings: the oldest sample falls off rather than the history growing.
	downHist, upHist *ring

	// mode is the system integration the next connect uses: 0 a listener only,
	// 2 the machine's proxy settings pointed at it, 3 TUN (§4). m selects it.
	mode int
	// tunSupported is whether mode 3 (TUN) can run: the privileged component is
	// installed and the platform is qualified. It is false until that component
	// exists, and while false m never offers mode 3 (§4.4). pendingSystemMode is
	// the mode a system-mode confirmation will apply once agreed.
	tunSupported      bool
	pendingSystemMode int
	// routing is how the core routes traffic: global (all through the tunnel),
	// rules (by the active profile), or direct. The Routes screen selects it.
	routing string
	// pendingConnect is a server to connect once the current session has fully
	// stopped, so switching a live session's mode is stop-then-start with no
	// overlap (§5.8).
	pendingConnect string

	// The owned mode-3 session's capture, as the watch last reported it
	// (tun.go). tunWatchID is the session the watch was armed for, so an answer
	// that lands after it ended is dropped; tunGen is what the next watch waits
	// past. tunBusy marks a Retry or Restore in flight; tunRestoreFailed a
	// restore that kept the filter; tunDetail the broker's last reason, sanitised.
	tunWatchID       string
	tunPhase         privileged.TUNPhase
	tunGen           uint64
	tunBusy          bool
	tunRestoreFailed bool
	tunDetail        string
	tunWarn          string // the broker's warning for the active capture, sanitised
	// tunRestored marks a restore this interface made, so the capture's going
	// off afterwards is not read as one ending under it; tunRestoredOnQuit a
	// restore made on the way out, which the launcher reports once the
	// terminal is back.
	tunRestored       bool
	tunRestoredOnQuit bool
	// tunRestoring marks a restore of this interface's that has gone out and
	// not answered yet: the watch can say off before the restore does, and that
	// off is the restore's, not an end. tunForcedQuit is a quit forced while
	// blocked — the second ctrl+c — whose restore was the session's end, not
	// one the interface made; the launcher says how it went.
	tunRestoring  bool
	tunForcedQuit bool
	// tunNote is why the session's last reconnect to a restarted broker
	// failed, as the watch last said; tunDetail shows it unless it holds a
	// reason of the interface's own.
	tunNote string

	// clipboard is whether y may copy a server's share link (credentials
	// included) to the system clipboard; off unless the preference enables it.
	clipboard bool
	// flash is a one-shot message shown on the keybar until the next action —
	// the feedback for a copy. flashErr tints it as a failure.
	flash    string
	flashErr bool

	// focused is whether the terminal window has focus, and statsInFlight
	// whether a traffic sample is still on its way back. Together they are the
	// idle-quiet rules of §5.14: a blurred window asks for nothing, and only one
	// sample is ever outstanding. Neither pauses the session — its stream, its
	// supervision and its rollback are commands of their own and keep running.
	focused       bool
	statsInFlight bool

	// themeProbing is the `auto` theme's background probe still in flight
	// (§5.10). Until it answers — or its budget runs out — the interface draws
	// in terminal-default colours rather than guessing dark or light.
	themeProbing bool

	quitting bool
}

// maxLogLines and maxLogBytes bound the log ring the Log screen shows: at most
// two thousand lines and a mebibyte at once (§5.14). What the ring evicts is
// counted, not silently forgotten — the screen shows how many lines were
// dropped (§5.12).
const (
	maxLogLines = 2000
	maxLogBytes = 1 << 20
)

// The Log screen's level filter (§5.4). logLevelAll shows every line; the rest
// are minimums, so logLevelWarn shows warnings and errors. A line whose level
// cannot be read counts as info: the core's own prefix is what is being read,
// and an unlabelled line is ordinary output, not a hidden error.
const (
	logLevelAll = iota
	logLevelInfo
	logLevelWarn
	logLevelError
	logLevelCount
)

// confirmKind names a destructive action held for confirmation.
type confirmKind int

const (
	confirmNone confirmKind = iota
	confirmRemove
	confirmRemoveProfile
	confirmQuit
	confirmSystemMode
	confirmRemoveSub
	confirmRestoreTUN
	confirmQuitRestore
)

// renameKind is what the single-field overlay edits: the path a log export
// writes to, or a profile's name. A server is edited in the server editor and a
// preference in the Settings form; a one-line box was never the right shape for
// either.
type renameKind int

const (
	renameLogPath    renameKind = iota // where a log export writes
	renameProfile                      // rename the focused profile
	renameNewProfile                   // name a profile that does not exist yet
	renameForkedFrom                   // name the copy the focused profile is forked into
	renameProfileOut                   // where a profile export writes
	renameProfileIn                    // which file a profile import reads
)

// Session is a live session as the tunnels screen shows it — the registry
// record stripped to what a reader acts on.
type Session struct {
	ID        string
	Surface   string
	Core      string
	Mode      int
	Lifecycle string
	Alive     bool
}

// New builds a model. The catalog and profile are resolved before the program
// starts (§5.10), so the interface never blocks on capability probing.
func New(cat *i18n.Catalog, profile present.Profile) Model {
	return Model{
		cat:          cat,
		profile:      profile,
		glyphs:       present.NewGlyphs(profile.Glyphs),
		th:           newTheme(profile),
		rs:           newRichStyles(paletteFor(profile.Theme)),
		rich:         richFor(profile),
		screen:       ScreenServers,
		latency:      map[string]app.PingResult{},
		pinging:      map[string]bool{},
		screenCursor: map[Screen]int{},
		screenTop:    map[Screen]int{},
		// The log starts pinned to its tail; scrolling releases it (§5.14).
		logFollow: true,
		// A terminal that never reports focus never blurs, so starting focused
		// is both the truth and the safe default.
		focused:  true,
		downHist: newRing(trafficSamples),
		upHist:   newRing(trafficSamples),
		// `auto` has no theme yet: the probe below decides, and until it answers
		// the flat path draws in the terminal's own colours (§5.10).
		themeProbing: profile.Theme == "auto",
	}
}

// richFor is the rich renderer's gate. It draws the full Tokyo Night chrome, so
// it needs colour and box-drawing, and it is the dark and light themes only:
// mono and high-contrast keep the portable flat path, as do plain, no-colour and
// ASCII, so their output stays clean (§ visual: plain is flat). `auto` is not a
// theme yet — it takes the flat path until the background probe answers.
func richFor(profile present.Profile) bool {
	return !profile.Plain && profile.Color != present.ColorNone &&
		profile.Glyphs == present.GlyphUnicode &&
		(profile.Theme == "dark" || profile.Theme == "light")
}

// withTheme settles the interface on a resolved theme and rebuilds everything
// derived from it: the flat styles, the rich palette and the rich gate. It is
// how the `auto` probe's answer takes effect without a relaunch (§5.10).
func (m Model) withTheme(name string) Model {
	m.profile.Theme = name
	m.th = newTheme(m.profile)
	m.rs = newRichStyles(paletteFor(name))
	m.rich = richFor(m.profile)
	return m
}

// saveCursor stashes the current screen's cursor and scroll; restoreCursor loads
// the target screen's. Together they give each screen its own position across
// switches. Both tolerate a model built without New (nil maps).
func (m *Model) saveCursor() {
	if m.screenCursor == nil {
		m.screenCursor, m.screenTop = map[Screen]int{}, map[Screen]int{}
	}
	m.screenCursor[m.screen], m.screenTop[m.screen] = m.cursor, m.top
}

func (m *Model) restoreCursor() {
	m.cursor, m.top = m.screenCursor[m.screen], m.screenTop[m.screen]
}

// WithService sets the app service the action loop calls (the launcher passes
// the real app; tests pass a fake).
func (m Model) WithService(s Service) Model {
	m.svc = s
	return m
}

// WithServers seeds the server snapshot (used by the loader and by tests). The
// first subscription is selected and focus starts on the servers pane, so its
// servers are shown and ready to act on; Tab or ← moves to the subscriptions
// pane to pick another (§5.3).
func (m Model) WithServers(s []app.ServerSummary) Model {
	m.servers = s
	m.pane, m.subCursor, m.cursor, m.top = paneServers, 0, 0, 0
	return m
}

// WithSize sets the frame size (used by tests; the program sends a size msg).
func (m Model) WithSize(w, h int) Model {
	m.width, m.height = w, h
	return m
}

// WithProfiles seeds the routing-profile snapshot (screen 2).
func (m Model) WithProfiles(p []app.ProfileSummary) Model {
	m.profiles = p
	return m
}

// WithSessions seeds the session snapshot (screen 5).
func (m Model) WithSessions(s []Session) Model {
	m.sessions = s
	return m
}

// WithConfig seeds the settings snapshot (screen 6).
func (m Model) WithConfig(c []app.ConfigEntry) Model {
	m.config = c
	return m
}

// WithMode sets the system mode the next connect uses (the launcher seeds it
// from the preferences' default).
func (m Model) WithMode(mode int) Model {
	switch mode {
	case 2:
		m.mode = 2
	case 3:
		// A default of TUN only takes when the platform can run it; otherwise it
		// falls back to a listener rather than a mode the first connect refuses.
		if m.tunSupported {
			m.mode = 3
		}
	}
	return m
}

// WithTUN seeds whether mode 3 (TUN) is available, from the service's capability
// probe. It is called before WithMode so a TUN default can be honoured or fall
// back.
func (m Model) WithTUN(supported bool) Model {
	m.tunSupported = supported
	return m
}

// WithRouting seeds the routing mode from the store (global|rules|direct);
// anything else falls back to rules, the store's own default.
func (m Model) WithRouting(mode string) Model {
	switch mode {
	case "global", "rules", "direct":
		m.routing = mode
	default:
		m.routing = "rules"
	}
	return m
}

// WithClipboard seeds whether y may copy a share link (from the preferences).
func (m Model) WithClipboard(on bool) Model {
	m.clipboard = on
	return m
}

// routingMode is the current routing, defaulting to rules when unset.
func (m Model) routingMode() string {
	if m.routing == "" {
		return "rules"
	}
	return m.routing
}

// Init starts the periodic reload, so the interface reflects what other
// processes do without a relaunch, and — for the `auto` theme — asks the
// terminal for its background colour. With no service (a test), only the probe
// runs.
//
// The probe cannot block: the request goes out as a command, the first frame is
// drawn in terminal-default colours meanwhile, and a budget message closes the
// question whether or not the terminal answered (§5.10).
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.svc != nil {
		cmds = append(cmds, m.reloadCmd(), tickCmd())
	}
	if m.themeProbing {
		cmds = append(cmds, tea.RequestBackgroundColor, themeProbeCmd())
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// Update turns a message into the next model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, ok := m.tunUpdate(msg); ok {
		return next, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		// The `auto` probe's answer (§5.10). A late one — after the budget, or
		// with a theme already chosen — is ignored, so the interface never
		// repaints itself out from under the reader.
		if !m.themeProbing {
			return m, nil
		}
		m.themeProbing = false
		if msg.IsDark() {
			return m.withTheme("dark"), nil
		}
		return m.withTheme("light"), nil
	case themeProbeTimeoutMsg:
		// The budget ran out with no answer. Terminal-default colours are the
		// honest result: guessing dark or light here would be a coin toss.
		m.themeProbing = false
		return m, nil
	case tickMsg:
		// Re-read on each tick and schedule the next; the reload preserves the
		// cursor, filter and open overlays, all of which live on the model. A
		// live session's traffic is sampled on the same tick.
		if !m.focused {
			// A window nobody is looking at asks for nothing and schedules
			// nothing: no store read, no sample, no next tick (§5.14). Focus
			// starts it again. The session is untouched — its stream is its own
			// command and keeps running, so an exit or a rollback still arrives.
			return m, nil
		}
		cmds := []tea.Cmd{m.reloadCmd(), tickCmd()}
		if m.conn != nil && !m.statsInFlight {
			// One sample in flight at a time: a controller that answers slowly
			// must not have a queue of requests built up behind it.
			m.statsInFlight = true
			cmds = append(cmds, m.statsCmd())
		}
		return m, tea.Batch(cmds...)
	case tea.FocusMsg:
		if m.focused {
			return m, nil
		}
		// Coming back resumes exactly one poll cycle, not a burst catching up on
		// what was missed while away.
		m.focused = true
		return m, tea.Batch(m.reloadCmd(), tickCmd())
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case statsMsg:
		m.statsInFlight = false
		m.applyStats(msg)
		return m, nil
	case reloadedMsg:
		m.servers = msg.servers
		m.profiles = msg.profiles
		m.config = msg.config
		m.sessions = msg.sessions
		m.clampCursor()
		return m, m.ensureProfileDetail()
	case stopDoneMsg:
		// The session may be gone now; re-read so the tunnels list catches up.
		return m, m.reloadCmd()
	case refreshedMsg:
		// A subscription refresh may have added, dropped or renamed servers;
		// re-read so the list reflects it.
		return m, m.reloadCmd()
	case settingsSavedMsg:
		if msg.err != nil {
			m.setErr, m.setErrName = present.Line(msg.err.Error()), msg.name
			m.flash, m.flashErr = m.cat.T("tui.settings.failed", "name", msg.name), true
			return m, nil
		}
		m.setEdits, m.setErr, m.setErrName = nil, "", ""
		m.flash, m.flashErr = m.cat.T("tui.settings.saved"), false
		return m, m.reloadCmd()
	case profileDoneMsg:
		if msg.err != nil {
			m.renameErr = true // a rejected name keeps the field open to fix
			return m, nil
		}
		m.renaming, m.renameKind, m.renameInput, m.renameID, m.renameErr = false, renameLogPath, input{}, "", false
		m.profileDetailID = "" // whatever changed, re-read it
		return m, m.reloadCmd()
	case profileDetailMsg:
		if msg.err == nil {
			m.profileDetail, m.profileDetailID = msg.detail, msg.id
		}
		return m, nil
	case exportedMsg:
		if msg.err != nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.exportErr", "error", present.Line(msg.err.Error())), true
			return m, nil
		}
		m.flash, m.flashErr = m.cat.T("tui.flash.exported", "path", present.Line(msg.path)), false
		return m, nil
	case copiedMsg:
		if msg.err != nil || msg.uri == "" {
			m.flash, m.flashErr = m.cat.T("tui.flash.copyErr"), true
			return m, nil
		}
		m.flash, m.flashErr = m.cat.T("tui.flash.copied"), false
		return m, tea.SetClipboard(msg.uri)
	case connectedMsg:
		m.conn = msg.conn
		m.connMeta = msg.conn.Meta()
		// The handle knows the session id, not the store server id we asked
		// for; carry it so the list can mark the active row.
		if m.connMeta.ServerID == "" {
			m.connMeta.ServerID = m.connectID
		}
		m.connecting, m.connectID, m.connErr, m.connLog = false, "", "", nil
		m.resetTraffic()
		m.tunWatchID, m.tunPhase, m.tunGen, m.tunBusy, m.tunRestoreFailed, m.tunDetail = "", "", 0, false, false, ""
		m.tunRestored, m.tunRestoring, m.tunNote, m.tunWarn = false, false, "", ""
		if m.connMeta.Mode == 3 && m.svc != nil {
			// A mode-3 session's capture can fault under it; the watch is how
			// the interface hears of it. Its first answer is the current state.
			m.tunWatchID = m.connMeta.ID
			return m, tea.Batch(waitEvent(msg.conn), m.tunWatchCmd(m.tunWatchID, 0))
		}
		return m, waitEvent(msg.conn)
	case connectFailedMsg:
		m.connecting, m.connectID = false, ""
		m.connErr = present.Line(msg.err.Error())
		return m, nil
	case eventMsg:
		if msg.ev.Log != "" {
			m.appendLog(present.Line(msg.ev.Log))
		}
		if msg.ev.Exit {
			m.connErr = m.cat.T("tui.conn.exited", "error", present.Line(msg.ev.Err))
		}
		if m.conn == nil {
			return m, nil
		}
		return m, waitEvent(m.conn)
	case streamClosedMsg:
		m.conn, m.connMeta = nil, ConnMeta{}
		m.tunWatchID, m.tunPhase, m.tunGen, m.tunBusy, m.tunRestoreFailed, m.tunDetail = "", "", 0, false, false, ""
		m.tunRestored, m.tunRestoring, m.tunNote, m.tunWarn = false, false, "", ""
		m.resetTraffic()
		// A mode switch or a switch to another server stopped the old session and
		// asked to reconnect; do it now that the stream (and any proxy restore)
		// has finished.
		if id := m.pendingConnect; id != "" {
			m.pendingConnect = ""
			return m.startConnect(id)
		}
		return m, nil
	case pingDoneMsg:
		for _, r := range msg.results {
			m.latency[r.ID] = r
			delete(m.pinging, r.ID)
		}
		return m, nil
	case removeDoneMsg:
		if msg.err != nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.removeErr", "error", present.Line(msg.err.Error())), true
			return m, nil
		}
		m.dropServers(msg.ids)
		// Say what went and that it can come back: an undo nobody knows about
		// is not an undo (§5.8).
		m.flash, m.flashErr = m.cat.N("tui.flash.removed", len(msg.ids)), false
		return m, nil
	case serverDetailMsg:
		if msg.err != nil || msg.server == nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.editOpenErr"), true
			return m, nil
		}
		return m.buildEditor(msg.server), nil
	case editAppliedMsg:
		if msg.err != nil {
			m.editErr = present.Line(msg.err.Error())
			return m, nil
		}
		next := m.closeEditor()
		next.flash, next.flashErr = next.editFlash(msg.res), false
		return next, next.reloadCmd()
	case subDetailMsg:
		if msg.err != nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.editOpenErr"), true
			return m, nil
		}
		return m.buildSubEditor(msg.sub), nil
	case subEditAppliedMsg:
		if msg.err != nil {
			m.editErr = present.Line(msg.err.Error())
			return m, nil
		}
		next := m.closeEditor()
		next.flash, next.flashErr = next.cat.T("tui.flash.subEdited", "name", present.Line(msg.sub.Name)), false
		return next, next.reloadCmd()
	case profileFileMsg:
		if msg.err != nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.profileFileErr", "error", present.Line(msg.err.Error())), true
			return m, nil
		}
		m.flash, m.flashErr = m.cat.T("tui.flash.profileFile", "what", present.Line(msg.summary)), false
		return m, m.reloadCmd()
	case undoneMsg:
		if msg.err != nil || msg.restored == 0 {
			m.flash, m.flashErr = m.cat.T("tui.flash.undoNone"), true
			return m, nil
		}
		m.flash, m.flashErr = m.cat.N("tui.flash.undone", msg.restored), false
		return m, m.reloadCmd()
	case addDoneMsg:
		m.addBusy = false
		// A subscription is stored once its first fetch answers, even when the
		// panel had no server for this client yet; a link is stored only when a
		// server came of it.
		if msg.err == nil && (msg.sub != "" || msg.added > 0) {
			m.servers = msg.servers
			m.closeAdd()
			m.clampCursor()
			if msg.sub != "" {
				m.flash, m.flashErr = m.cat.N("tui.flash.subAdded", msg.added, "name", present.Line(msg.sub)), false
			}
			return m, nil
		}
		// Nothing stored: keep the field open to fix it, and say why.
		m.addErr, m.addReason = true, ""
		switch {
		case msg.err != nil:
			m.addReason = present.Line(msg.err.Error())
		case msg.refused != nil:
			m.addReason = m.refusalText(*msg.refused)
		}
		return m, nil
	case removeSubDoneMsg:
		if msg.err != nil {
			m.flash, m.flashErr = m.cat.T("tui.flash.removeErr", "error", present.Line(msg.err.Error())), true
			return m, nil
		}
		m.servers = msg.servers
		m.clampSubCursor()
		m.clampCursor()
		name := ""
		if len(msg.res.Removed) > 0 {
			name = present.Line(msg.res.Removed[0])
		}
		m.flash, m.flashErr = m.cat.N("tui.flash.subRemoved", msg.res.Servers, "name", name), false
		return m, nil
	case tea.KeyPressMsg:
		return m.key(msg)
	case tea.PasteMsg:
		return m.paste(msg.Content), nil
	case tea.MouseClickMsg:
		return m.mouseClick(msg)
	case tea.MouseWheelMsg:
		return m.mouseWheel(msg)
	}
	return m, nil
}

// key handles a key press. While a filter is being typed the text field has
// priority, so single-key commands become characters (§5.4); ctrl+c still
// quits from anywhere.
func (m Model) key(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Below the minimum frame the interface is a replacement screen: hidden
	// actions are not executed blind, and only leaving, disconnecting and
	// answering a pending confirmation act (§5.9).
	if m.tooSmallFrame() && m.confirm == confirmNone {
		switch k.String() {
		case "q", "x", "ctrl+c":
		case "enter", "r", "R":
			// A mode-3 fault's own keys act on the small screen too: it names
			// them, and the machine waits on them.
			if !m.tunModal() {
				return m, nil
			}
		default:
			return m, nil
		}
	}
	if k.String() == "ctrl+c" {
		// Ctrl+C is the interrupt, not the menu: it tears the session down and
		// leaves without asking, the same as a SIGTERM or a closed terminal
		// (§5.8). The rollback still runs — doQuit stops the session first.
		//
		// The one exception is a blocked capture, where tearing the session down
		// is a restore: traffic leaves outside the tunnel from then on, so the
		// first ctrl+c asks the restore question, and a second, while it is
		// asked, leaves anyway.
		if m.tunBlocked() && m.confirm != confirmQuitRestore {
			m.confirm, m.confirmID, m.confirmName = confirmQuitRestore, "", ""
			return m, nil
		}
		// Leaving a block anyway ends the session, whose release takes the
		// capture down: the launcher says, after, whether that went through.
		m.tunForcedQuit = m.tunBlocked()
		return m.doQuit()
	}
	// Any key clears a one-shot flash (the copy feedback).
	m.flash, m.flashErr = "", false
	// A pending confirmation is modal, and its safe answer is the default: only
	// y goes ahead, while n, Esc, q and Enter all back out (§5.8 — Cancel is the
	// safe default; aria2t answers its confirmations the same way). Enter is the
	// key a reader presses on reflex, so it must not be the destructive one.
	if m.confirm != confirmNone {
		switch k.String() {
		case "y", "Y":
			return m.runConfirmed()
		case "n", "N", "esc", "q", "enter":
			m.confirm = confirmNone
		}
		return m, nil
	}
	// A mode-3 fault is above every other layer: the machine has no network, or
	// no tunnel, until its owner answers (tun.go). A confirmation it raised is
	// answered above, like any other.
	if m.tunModal() {
		return m.tunKey(k)
	}
	// The editor is a form of its own: it owns every key while it is open.
	if m.editing {
		return m.editorKey(k)
	}
	// The add-server field is a text entry: keys are characters, not commands.
	if m.adding {
		return m.addKey(k)
	}
	// The rename field is likewise a text entry.
	if m.renaming {
		return m.renameKey(k)
	}
	// The command palette is a searchable text entry over the actions.
	if m.palette {
		return m.paletteKey(k)
	}
	// The detail overlay is modal: Esc or o closes it.
	if m.showDetail {
		if s := k.String(); s == "esc" || s == "o" {
			m.showDetail = false
		}
		return m, nil
	}
	// The help overlay is modal: ↑↓ scroll it and any other key closes it, which
	// is what its footer promises.
	if m.showHelp {
		return m.helpKey(k)
	}
	if m.filtering {
		return m.filterKey(k), nil
	}
	// The Settings form owns its keys: two panes, a value being cycled, and a
	// text field that takes precedence over every single-key command while it is
	// open (§5.4). It reports whether it handled the press, so what it does not
	// want falls through to the screen switches and the global keys below.
	if next, cmd, handled := m.settingsKey(k); handled {
		return next, cmd
	}
	switch k.String() {
	case "q":
		return m.quit()
	case "enter":
		switch m.screen {
		case ScreenRoutes:
			return m.selectFocusedProfile()
		}
		return m.connectFocused()
	case "ctrl+p", "f2":
		m.palette, m.paletteInput, m.paletteCursor = true, newInput("", false), 0
		return m, nil
	case "1", "2", "3", "4", "5", "6":
		if target := Screen(int(k.String()[0] - '0')); target != m.screen {
			// Each screen keeps its own cursor and scroll, so tabbing away and
			// back returns to where you were (§5.6: focus is preserved).
			m.saveCursor()
			m.screen = target
			m.restoreCursor()
			m.clampCursor()
		}
		return m, m.ensureProfileDetail()
	case "/":
		if m.screen == ScreenServers {
			m.filtering = true
		}
		return m, nil
	case "s":
		switch m.screen {
		case ScreenLog:
			return m.askExportLog()
		case ScreenRoutes:
			return m.askExportProfile()
		}
		return m, nil
	case "i":
		if m.screen == ScreenRoutes {
			return m.askImportProfile()
		}
		return m, nil
	case "l":
		if m.screen == ScreenLog {
			m.logLevel = (m.logLevel + 1) % logLevelCount
			m.clampLogTop()
			return m, nil
		}
		return m.navigate(k), nil
	case "p":
		return m.pingFocused()
	case "P":
		return m.pingAll()
	case "d":
		if m.screen == ScreenRoutes {
			return m.askRemoveProfile()
		}
		return m.askRemoveFocused()
	case "f":
		if m.screen == ScreenRoutes {
			return m.askForkProfile()
		}
		if m.screen == ScreenLog {
			m.logFollow = !m.logFollow
			m.clampLogTop()
		}
		return m, nil
	case "G":
		if m.screen == ScreenRoutes {
			return m.setRouting("global")
		}
		return m.navigate(k), nil
	case "D":
		if m.screen == ScreenRoutes {
			return m.setRouting("direct")
		}
		return m, nil
	case "r":
		return m.refreshFocusedSubscription()
	case "R":
		if m.screen == ScreenRoutes {
			return m.setRouting("rules")
		}
		if m.screen == ScreenServers {
			return m, m.refreshAllCmd()
		}
		return m, nil
	case "a":
		switch m.screen {
		case ScreenServers:
			m.openAdd(newInput("", false))
		case ScreenRoutes:
			return m.askNewProfile()
		}
		return m, nil
	case "e":
		switch m.screen {
		case ScreenServers:
			// The servers pane edits the focused server; the subscriptions pane
			// edits the subscription its servers group under.
			if m.onServersPane() {
				return m.openEditor()
			}
			return m.openSubEditor()
		case ScreenRoutes:
			return m.askRenameProfile()
		}
		return m, nil
	case "tab":
		if m.screen == ScreenServers {
			m = m.togglePane()
		}
		return m, nil
	case "o":
		if m.hasDetailRow() {
			m.showDetail = true
		}
		return m, nil
	case "u":
		// One step of undo, for the removal just made (§5.8).
		return m, m.undoCmd()
	case "y":
		return m.copyFocused()
	case "x":
		if m.conn != nil {
			return m, m.disconnectCmd()
		}
		return m.stopFocusedSession()
	case "m":
		return m.toggleMode()
	case "?":
		m.showHelp = true
		return m, nil
	case "esc":
		// A single Escape clears an active filter (§5.4: one layer at a time).
		if m.filter != "" {
			m.filter = ""
			m.clampCursor()
		}
		return m, nil
	}
	next := m.navigate(k)
	return next, next.ensureProfileDetail()
}

// addKey handles input while the add-server field is open: text entry, Enter to
// store the link, Esc to cancel.
func (m Model) addKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.closeAdd()
		return m, nil
	}
	if m.addBusy {
		// The fetch is out; the field is held until it answers.
		return m, nil
	}
	switch k.String() {
	case "tab", "shift+tab":
		m.addSub, m.addErr, m.addReason = !m.addSub, false, ""
		return m, nil
	case "enter":
		value := strings.TrimSpace(m.addInput.value)
		if value == "" {
			return m, nil
		}
		m.addErr, m.addReason = false, ""
		if m.addSub {
			m.addBusy = true
			return m, m.addSubCmd(value)
		}
		return m, m.addCmd(value)
	}
	var changed bool
	if m.addInput, changed = m.addInput.key(k); changed {
		m.addErr, m.addReason = false, ""
	}
	return m, nil
}

// openAdd opens the add overlay on value. A value that reads as a subscription
// URL opens it on that kind, so a pasted panel link is not tried as a proxy.
func (m *Model) openAdd(value input) {
	m.closeAdd()
	m.adding, m.addInput, m.addSub = true, value, looksLikeSubscription(value.value)
}

// closeAdd puts the overlay away with everything it held.
func (m *Model) closeAdd() {
	m.adding, m.addSub, m.addBusy, m.addInput, m.addErr, m.addReason = false, false, false, input{}, false, ""
}

// looksLikeSubscription reports whether s is one http(s) URL with a path or a
// query. An http share link is a proxy — scheme, credentials, host and port and
// nothing after them — while a panel's subscription URL nearly always names a
// path (/sub/<token>, /api/v1/client/subscribe?token=…). It is a first guess:
// tab switches the kind either way.
func looksLikeSubscription(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, " ") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return strings.Trim(u.Path, "/") != "" || u.RawQuery != ""
}

// refusalText says why an entry was not stored, in the words `noctis add` uses.
func (m Model) refusalText(e app.AddEntry) string {
	switch e.Outcome {
	case app.AddedDuplicate:
		return m.cat.T("add.duplicate") + " " + present.Line(e.Name)
	case app.AddedSentinel:
		return m.cat.T("server.sentinel." + e.Hint)
	}
	return present.Line(e.Error)
}

// paste takes a bracketed paste. It is text for whichever field is open, never
// a run of commands (§5.4): pasted "dq" must not remove a server and quit.
// With no field open, a paste on the Servers screen is what adding by hand
// would have been, so it opens the add overlay holding the text, where Enter
// confirms it; anywhere else it is dropped.
func (m Model) paste(text string) Model {
	if m.tooSmallFrame() {
		return m
	}
	switch {
	case m.editing:
		if m.editActive {
			fields := append([]editField(nil), m.editFields...)
			fields[m.editCursor].value, _ = fields[m.editCursor].value.paste(text)
			m.editFields = fields
		}
	case m.adding:
		if m.addBusy {
			break
		}
		wasEmpty := strings.TrimSpace(m.addInput.value) == ""
		m.addInput, _ = m.addInput.paste(text)
		m.addErr, m.addReason = false, ""
		if wasEmpty && looksLikeSubscription(m.addInput.value) {
			m.addSub = true
		}
	case m.renaming:
		m.renameInput, _ = m.renameInput.paste(text)
	case m.palette:
		var changed bool
		if m.paletteInput, changed = m.paletteInput.paste(text); changed {
			m.paletteCursor = 0
		}
	case m.confirm != confirmNone, m.showDetail, m.showHelp:
		// A read-only layer has nowhere to put text.
	case m.filtering:
		var changed bool
		if m.filterInput, changed = m.filterInput.paste(text); changed {
			m.filter, m.cursor = m.filterInput.value, 0
			m.clampCursor()
		}
	case m.screen == ScreenSettings:
		if m.setEditing {
			m.setInput, _ = m.setInput.paste(text)
		}
	case m.screen == ScreenServers:
		if in, ok := newInput("", false).paste(text); ok {
			m.openAdd(in)
		}
	}
	return m
}

// renameKey handles input while the rename field is open: text entry, Enter to
// submit, Esc to cancel, backspace to erase. An empty name does nothing.
func (m Model) renameKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.renaming, m.renameKind, m.renameInput, m.renameID, m.renameErr = false, renameLogPath, input{}, "", false
		return m, nil
	case "enter":
		value := strings.TrimSpace(m.renameInput.value)
		if value == "" {
			m.renameErr = true
			return m, nil
		}
		switch m.renameKind {
		case renameLogPath:
			m.renaming, m.renameInput, m.renameID = false, input{}, ""
			return m, m.exportLogCmd(value)
		case renameProfileOut:
			ref := m.renameID
			m.renaming, m.renameKind, m.renameInput, m.renameID = false, renameLogPath, input{}, ""
			return m, m.exportProfileCmd(ref, value)
		case renameProfileIn:
			m.renaming, m.renameKind, m.renameInput, m.renameID = false, renameLogPath, input{}, ""
			return m, m.importProfileCmd(value)
		}
		return m.submitProfileName(value)
	}
	m.renameInput, _ = m.renameInput.key(k)
	return m, nil
}

// filterKey handles input while the filter is being typed.
func (m Model) filterKey(k tea.KeyPressMsg) Model {
	switch k.String() {
	case "esc":
		m.filter, m.filterInput, m.filtering = "", input{}, false
		m.clampCursor()
		return m
	case "enter":
		m.filtering = false // keep the filter, leave text entry
		return m
	}
	next, changed := m.filterInput.key(k)
	m.filterInput = next
	if changed {
		// The query narrowed or widened: the cursor has no row to hold on to.
		m.filter, m.cursor = next.value, 0
		m.clampCursor()
	}
	return m
}

// pingFocused pings the server under the cursor. The row shows progress until
// the result arrives (§5.3: no fake zero).
func (m Model) pingFocused() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	// In the subscriptions pane, p pings the whole selected subscription; in the
	// servers pane, just the focused server (§5.4).
	if !m.onServersPane() {
		ids := m.groupServerIDs(m.selectedSubKey())
		if len(ids) == 0 {
			return m, nil
		}
		for _, id := range ids {
			m.pinging[id] = true
		}
		return m, m.pingCmd(ids)
	}
	s, ok := m.focusedServer()
	if !ok {
		return m, nil
	}
	m.pinging[s.ID] = true
	return m, m.pingCmd([]string{s.ID})
}

// pingAll pings every server the filter shows, taking a snapshot of the ids so
// the result lands on the right rows even if the list later changes (§5.5).
func (m Model) pingAll() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	shown := m.visibleServers()
	refs := make([]string, 0, len(shown))
	for _, s := range shown {
		refs = append(refs, s.ID)
		m.pinging[s.ID] = true
	}
	return m, m.pingCmd(refs)
}

// copyFocused copies the focused server's share link to the clipboard, when the
// preference allows it (§5.4: copying credentials is an explicit opt-in). Off,
// it flashes why nothing was copied.
func (m Model) copyFocused() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	s, ok := m.focusedServer()
	if !ok {
		return m, nil
	}
	if !m.clipboard {
		m.flash, m.flashErr = m.cat.T("tui.flash.copyOff"), true
		return m, nil
	}
	return m, m.copyCmd(s.ID)
}

// quit is the `q` key. A session that changed the machine — mode 2 points the
// system proxy at this process, and only leaving puts it back — is worth one
// question first, and the question names the rollback (§5.4, §5.8). Everything
// else leaves straight away.
func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.conn != nil && m.connMeta.Mode >= 2 {
		m.confirm, m.confirmID, m.confirmName = confirmQuit, "", present.Line(m.connMeta.Server)
		return m, nil
	}
	return m.doQuit()
}

// doQuit ends the program, stopping a session the interface owns first so the
// core does not outlive the interface and the system proxy is put back.
func (m Model) doQuit() (tea.Model, tea.Cmd) {
	m.quitting = true
	if m.conn != nil {
		c := m.conn
		return m, tea.Sequence(func() tea.Msg { c.Stop(); return nil }, tea.Quit)
	}
	return m, tea.Quit
}

// connectFocused starts a session for the focused server. If one is already
// running, Enter shows the details instead of starting a second (§5.4).

// nextChoice is the value after cur in choices, wrapping; the first when cur is
// not among them.
func nextChoice(choices []string, cur string) string {
	for i, c := range choices {
		if c == cur {
			return choices[(i+1)%len(choices)]
		}
	}
	return choices[0]
}

// askExportLog opens the field for where to write the log, filled with a
// suggested name. The reader edits it or presses Enter (§5.5: log.export).
func (m Model) askExportLog() (tea.Model, tea.Cmd) {
	if len(m.connLog) == 0 {
		m.flash, m.flashErr = m.cat.T("tui.flash.exportEmpty"), true
		return m, nil
	}
	m.renaming, m.renameKind, m.renameErr, m.renameID = true, renameLogPath, false, ""
	m.renameInput = newInput(defaultLogPath(time.Now()), false)
	return m, nil
}

// defaultLogPath is the suggested file name: the product, the date and the
// time, so two exports in a session do not overwrite one another.
func defaultLogPath(now time.Time) string {
	return "noctis-log-" + now.Format("20060102-150405") + ".txt"
}

// refreshFocusedSubscription re-fetches the subscription the left cursor points
// at. The manual bucket has no subscription, so it is a no-op there (§5.4).
func (m Model) refreshFocusedSubscription() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	key := m.selectedSubKey()
	if !strings.HasPrefix(key, "sub:") {
		return m, nil
	}
	return m, m.refreshCmd(strings.TrimPrefix(key, "sub:"))
}
func (m Model) connectFocused() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	// Enter in the subscriptions pane drills into that subscription's servers.
	if !m.onServersPane() {
		if len(m.subServers()) > 0 {
			m.pane, m.cursor, m.top = paneServers, 0, 0
		}
		return m, nil
	}
	s, ok := m.focusedServer()
	if !ok {
		return m, nil
	}
	switch {
	case m.connecting:
		return m, nil // a start is already in flight
	case m.conn != nil && m.connMeta.ServerID == s.ID:
		// Enter on the active server toggles it off; details are on `o`.
		return m, m.disconnectCmd()
	case m.conn != nil:
		// Switch: stop the current session, then connect the focused one once
		// the stream (and any proxy restore) has finished.
		m.pendingConnect = s.ID
		return m, m.disconnectCmd()
	}
	return m.startConnect(s.ID)
}

// togglePane moves focus between the subscriptions pane and the servers pane.
// Moving into the servers pane lands the cursor at its top; there is nothing to
// focus if the subscription has no servers, so it stays on the left.
func (m Model) togglePane() Model {
	if m.pane == paneSubs {
		if len(m.subServers()) > 0 {
			m.pane, m.cursor, m.top = paneServers, 0, 0
		}
		return m
	}
	m.pane = paneSubs
	return m
}

// startConnect begins a session for a server.
func (m Model) startConnect(id string) (tea.Model, tea.Cmd) {
	m.connecting, m.connectID, m.connErr = true, id, ""
	return m, m.connectCmd(id)
}

// setRouting selects the routing mode and persists it. On a live session it
// switches the session to the new routing the same way a mode switch does:
// stop, then reconnect the same server once it has fully stopped.
func (m Model) setRouting(mode string) (tea.Model, tea.Cmd) {
	m.routing = mode
	cmds := []tea.Cmd{m.setRoutingCmd(mode)}
	if m.conn != nil {
		m.pendingConnect = m.connMeta.ServerID
		cmds = append(cmds, m.disconnectCmd())
	}
	return m, tea.Batch(cmds...)
}

// toggleMode selects the next mode (0 a listener, 2 the system proxy). Idle, it
// just changes the selection. On a live session it switches the session's mode:
// stop it, then reconnect the same server in the new mode once it has fully
// stopped, so the two never overlap.
func (m Model) toggleMode() (tea.Model, tea.Cmd) {
	next := m.nextMode()
	if next == m.mode {
		return m, nil
	}
	if next == 0 {
		// Turning system integration off puts the previous settings back and
		// needs no warning.
		m.mode = 0
		if m.conn != nil {
			m.pendingConnect = m.connMeta.ServerID
			return m, m.disconnectCmd()
		}
		return m, nil
	}
	// Turning a system mode (2 or 3) on rewrites machine-wide state, so §5.8 asks
	// for a confirmation that lists what changes before it applies.
	m.pendingSystemMode = next
	m.confirm, m.confirmID, m.confirmName = confirmSystemMode, "", ""
	return m, nil
}

// availableModes is the system modes m offers, in cycle order. Mode 3 (TUN) is
// present only when the platform can run it (§4.4), so on a machine without the
// privileged component the cycle is the familiar 0 ↔ 2.
func (m Model) availableModes() []int {
	if m.tunSupported {
		return []int{0, 2, 3}
	}
	return []int{0, 2}
}

// nextMode is the mode m advances to, wrapping through availableModes.
func (m Model) nextMode() int {
	modes := m.availableModes()
	for i, x := range modes {
		if x == m.mode {
			return modes[(i+1)%len(modes)]
		}
	}
	return 0
}

// applySystemMode turns the system mode on once the reader has agreed to what
// it changes. A live session is stopped and restarted in the new mode, so the
// two never overlap.
func (m Model) applySystemMode() (tea.Model, tea.Cmd) {
	m.mode = m.pendingSystemMode
	if m.mode == 0 {
		m.mode = 2 // a confirmation always turns a system mode on
	}
	if m.conn != nil {
		m.pendingConnect = m.connMeta.ServerID
		return m, m.disconnectCmd()
	}
	return m, nil
}

// disconnectCmd stops the owned session; the stream then closes and clears it.
func (m Model) disconnectCmd() tea.Cmd {
	c := m.conn
	return func() tea.Msg {
		c.Stop()
		return nil
	}
}

// trafficSamples is how many speed samples the Traffic screen keeps. At the
// reload interval that is a few minutes of history, which is the span a reader
// judges a session by — long enough to see a stall, short enough to still be
// about now.
const trafficSamples = 60

// trafficWindow is the span the kept samples cover.
func trafficWindow() time.Duration { return reloadInterval * trafficSamples }

// resetTraffic clears the traffic sample and its history, for a new or ended
// session: the previous session's shape is not this one's.
func (m *Model) resetTraffic() {
	m.trafUp, m.trafDown, m.trafUpSpeed, m.trafDownSpeed = 0, 0, 0, 0
	m.trafAt, m.trafOK = time.Time{}, false
	m.downHist, m.upHist = newRing(trafficSamples), newRing(trafficSamples)
}

// applyStats folds a traffic sample: the speed is the change since the last
// sample over the elapsed time, the totals are cumulative.
func (m *Model) applyStats(s statsMsg) {
	if !s.ok {
		m.trafOK = false
		return
	}
	now := time.Now()
	if !m.trafAt.IsZero() {
		if dt := now.Sub(m.trafAt).Seconds(); dt > 0 {
			m.trafUpSpeed = perSecond(s.up-m.trafUp, dt)
			m.trafDownSpeed = perSecond(s.down-m.trafDown, dt)
		}
	}
	m.trafUp, m.trafDown, m.trafAt, m.trafOK = s.up, s.down, now, true
	m.downHist.push(m.trafDownSpeed)
	m.upHist.push(m.trafUpSpeed)
}

// perSecond is a byte delta over seconds, never negative (a counter reset reads
// as zero rather than a huge negative rate).
func perSecond(delta int64, seconds float64) int64 {
	if delta < 0 || seconds <= 0 {
		return 0
	}
	return int64(float64(delta) / seconds)
}

// appendLog adds a line to the log ring, dropping the oldest past either cap —
// two thousand lines or a mebibyte (§5.14). Every eviction is counted, so the
// Log screen can say how much it is no longer holding rather than quietly
// shortening the history (§5.12).
func (m *Model) appendLog(line string) {
	m.connLog = append(m.connLog, line)
	m.logBytes += len(line)
	for len(m.connLog) > maxLogLines || (m.logBytes > maxLogBytes && len(m.connLog) > 1) {
		m.logBytes -= len(m.connLog[0])
		m.connLog = m.connLog[1:]
		m.logDropped++
	}
	m.clampLogTop()
}

// stopFocusedSession asks the owner of the session under the cursor (on the
// tunnels screen) to stop. The owner does the stopping; the reload afterwards
// shows whether it went.
func (m Model) stopFocusedSession() (tea.Model, tea.Cmd) {
	if m.screen != ScreenTunnels {
		return m, nil
	}
	if m.cursor < 0 || m.cursor >= len(m.sessions) {
		return m, nil
	}
	if m.sessions[m.cursor].Surface == surfaceBrowser {
		// The browser helper has no stop mailbox: its core is the extension's.
		m.flash, m.flashErr = m.cat.T("tui.flash.browserStop"), false
		return m, nil
	}
	return m, m.stopCmd(m.sessions[m.cursor].ID)
}

// surfaceBrowser is the browser helper's surface (observe.SurfaceBrowser).
const surfaceBrowser = "browser"

// sessionState is a tunnels row's state: stale for a gone owner, "helper"
// for the browser helper's core, else the lifecycle the owner wrote.
func (m Model) sessionState(s Session) string {
	switch {
	case !s.Alive:
		return m.cat.T("status.stale")
	case s.Surface == surfaceBrowser:
		return m.cat.T("tui.state.browser")
	}
	return present.Line(s.Lifecycle)
}

// askRemoveFocused opens the confirmation for removing the focused server. The
// removal itself waits for a yes (§5.8).
func (m Model) askRemoveFocused() (tea.Model, tea.Cmd) {
	if m.screen != ScreenServers {
		return m, nil
	}
	if !m.onServersPane() {
		return m.askRemoveSubscription()
	}
	s, ok := m.focusedServer()
	if !ok {
		return m, nil
	}
	m.confirm = confirmRemove
	m.confirmID = s.ID
	m.confirmName = s.Name
	return m, nil
}

// askRemoveSubscription holds the subscription under the left cursor for
// confirmation. It owns its servers, so the question says how many go with it
// (§5.8: removing a subscription previews what it takes). The manual bucket is
// not a subscription and has nothing to remove.
func (m Model) askRemoveSubscription() (tea.Model, tea.Cmd) {
	subs := m.subscriptions()
	if len(subs) == 0 {
		return m, nil
	}
	e := subs[clamp(m.subCursor, 0, len(subs)-1)]
	if e.id == "" {
		return m, nil
	}
	m.confirm, m.confirmID, m.confirmName, m.confirmCount = confirmRemoveSub, e.id, present.Line(e.name), e.count
	return m, nil
}

// runConfirmed carries out the pending confirmed action and clears the prompt.
func (m Model) runConfirmed() (tea.Model, tea.Cmd) {
	kind, id := m.confirm, m.confirmID
	m.confirm = confirmNone
	switch kind {
	case confirmRemove:
		return m, m.removeCmd([]string{id})
	case confirmRemoveProfile:
		return m, m.removeProfileCmd(id)
	case confirmRemoveSub:
		return m, m.removeSubCmd(id)
	case confirmQuit:
		return m.doQuit()
	case confirmSystemMode:
		return m.applySystemMode()
	case confirmRestoreTUN:
		m.tunBusy, m.tunDetail, m.tunRestoring = true, "", true
		return m, m.tunRestoreCmd(false)
	case confirmQuitRestore:
		if m.tunBusy {
			// A retry or restore is already out; the question stays, and a
			// second ctrl+c is still the way out.
			m.confirm = confirmQuitRestore
			return m, nil
		}
		m.tunBusy, m.tunDetail, m.tunRestoring = true, "", true
		return m, m.tunRestoreCmd(true)
	}
	return m, nil
}

// dropServers removes ids from the snapshot after a successful removal and keeps
// the cursor in range.
func (m *Model) dropServers(ids []string) {
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	kept := m.servers[:0:0]
	for _, s := range m.servers {
		if !gone[s.ID] {
			kept = append(kept, s)
		}
	}
	m.servers = kept
	m.clampCursor()
}

// navigate moves the cursor within the current screen's list.
func (m Model) navigate(k tea.KeyPressMsg) Model {
	if m.screen == ScreenServers {
		return m.navigateServers(k)
	}
	if m.screen == ScreenLog {
		return m.navigateLog(k)
	}
	n := m.rowCount()
	if n == 0 {
		return m
	}
	page := m.visibleRows()
	if page < 1 {
		page = 1
	}
	switch k.String() {
	case "up", "k":
		m.cursor--
	case "down", "j":
		m.cursor++
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = n - 1
	case "pgup":
		m.cursor -= page
	case "pgdown":
		m.cursor += page
	default:
		return m
	}
	m.clampCursor()
	return m
}

// navigateServers moves within the master-detail servers screen: the left/right
// arrows (and h/l) cross the panes, and up/down move the focused pane's cursor —
// the subscriptions on the left, the servers on the right. Moving the left
// cursor resets the right pane to its top so the new subscription shows from the
// start.
func (m Model) navigateServers(k tea.KeyPressMsg) Model {
	page := m.visibleRows()
	if page < 1 {
		page = 1
	}
	split := m.serversSplit()
	switch k.String() {
	case "left", "h":
		if split {
			m.pane = paneSubs
			return m
		}
		// Single-pane: the left/right arrows step through the subscriptions.
		m.subCursor--
		m.clampSubCursor()
		m.cursor, m.top = 0, 0
		return m
	case "right", "l":
		if split {
			if len(m.subServers()) > 0 {
				m.pane = paneServers
			}
			return m
		}
		m.subCursor++
		m.clampSubCursor()
		m.cursor, m.top = 0, 0
		return m
	}
	if !m.onServersPane() {
		n := len(m.subscriptions())
		if n == 0 {
			return m
		}
		switch k.String() {
		case "up", "k":
			m.subCursor--
		case "down", "j":
			m.subCursor++
		case "home", "g":
			m.subCursor = 0
		case "end", "G":
			m.subCursor = n - 1
		case "pgup":
			m.subCursor -= page
		case "pgdown":
			m.subCursor += page
		default:
			return m
		}
		m.clampSubCursor()
		m.cursor, m.top = 0, 0
		return m
	}
	n := len(m.subServers())
	if n == 0 {
		return m
	}
	switch k.String() {
	case "up", "k":
		m.cursor--
	case "down", "j":
		m.cursor++
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = n - 1
	case "pgup":
		m.cursor -= page
	case "pgdown":
		m.cursor += page
	default:
		return m
	}
	m.clampCursor()
	return m
}

// navigateLog scrolls the Log screen. The log has no cursor — there is no row to
// act on — so the keys move the view itself: logTop is the first visible line.
// Any move up or back releases the follow, which is what "follow until a manual
// scroll" means (§5.14); End and G take it back to the tail and re-follow.
func (m Model) navigateLog(k tea.KeyPressMsg) Model {
	page := m.visibleRows()
	if page < 1 {
		page = 1
	}
	n := len(m.logLines())
	switch k.String() {
	case "up", "k":
		m.logTop, m.logFollow = m.logStart()-1, false
	case "down", "j":
		m.logTop, m.logFollow = m.logStart()+1, false
	case "pgup":
		m.logTop, m.logFollow = m.logStart()-page, false
	case "pgdown":
		m.logTop, m.logFollow = m.logStart()+page, false
	case "home", "g":
		m.logTop, m.logFollow = 0, false
	case "end", "G":
		m.logTop, m.logFollow = n, true
	default:
		return m
	}
	m.clampLogTop()
	return m
}

// logLines is the log after the level filter, oldest first.
func (m Model) logLines() []string {
	if m.logLevel == logLevelAll {
		return m.connLog
	}
	out := make([]string, 0, len(m.connLog))
	for _, ln := range m.connLog {
		if lineLevel(ln) >= m.logLevel {
			out = append(out, ln)
		}
	}
	return out
}

// logStart is the index of the first line the Log screen shows: the tail while
// it follows, the held scroll position otherwise.
func (m Model) logStart() int {
	n := len(m.logLines())
	rows := m.visibleRows()
	if rows < 1 {
		rows = 1
	}
	if m.logFollow {
		if start := n - rows; start > 0 {
			return start
		}
		return 0
	}
	return clamp(m.logTop, 0, maxInt(0, n-rows))
}

// clampLogTop keeps the held scroll position inside the log, so a level change
// or an eviction cannot leave the view pointing past the end.
func (m *Model) clampLogTop() {
	rows := m.visibleRows()
	if rows < 1 {
		rows = 1
	}
	m.logTop = clamp(m.logTop, 0, maxInt(0, len(m.logLines())-rows))
}

// lineLevel reads a log line's severity from the core's own prefix. The cores
// label their output differently (`INFO[0000]`, `level=warn`, a bare `ERROR`),
// so this looks for the word rather than a format. A line with no such word is
// ordinary output, so it counts as info.
func lineLevel(line string) int {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "error") || strings.Contains(l, "fatal") || strings.Contains(l, "panic"):
		return logLevelError
	case strings.Contains(l, "warn"):
		return logLevelWarn
	case strings.Contains(l, "debug") || strings.Contains(l, "trace"):
		return logLevelAll
	}
	return logLevelInfo
}

// maxInt is the larger of two ints.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// rowCount is the number of rows the current screen's list has. For the servers
// screen it is the right pane — the selected subscription's servers.
func (m Model) rowCount() int {
	switch m.screen {
	case ScreenServers:
		return len(m.subServers())
	case ScreenRoutes:
		return len(m.profiles)
	case ScreenTunnels:
		return len(m.sessions)
	case ScreenSettings:
		// The form's list is the focused section's fields, not every preference:
		// the counter should say where you are on this page.
		return len(m.settingsFields())
	}
	return 0
}

// visibleServers is the server list after the filter, matched on the name,
// case-insensitively. An empty filter shows everything.
func (m Model) visibleServers() []app.ServerSummary {
	if m.filter == "" {
		return m.servers
	}
	q := strings.ToLower(m.filter)
	out := make([]app.ServerSummary, 0, len(m.servers))
	for _, s := range m.servers {
		if strings.Contains(strings.ToLower(s.Name), q) {
			out = append(out, s)
		}
	}
	return out
}

// listWindow is the slice [start,end) of a total-length list currently on
// screen, given the scroll offset. top is kept in range by clampCursor.
func (m Model) listWindow(total int) (start, end int) {
	start = m.top
	end = start + m.visibleRows()
	if end > total {
		end = total
	}
	return start, end
}

// visibleRows is how many list rows fit in the work area, below the column
// header line. The chrome around it is not a constant: a short terminal drops
// the status line and gives the row back to the list (§5.9).
func (m Model) visibleRows() int {
	rows := m.height - m.chromeRows() - 1 // chrome, then the list's own header row
	if rows < 0 {
		return 0
	}
	return rows
}

// clampCursor keeps the cursor in range and scrolls so it stays visible. It
// takes a pointer so the adjustment persists on the caller's model. On the
// servers screen it clamps the left (subscription) cursor first, since the right
// pane's row count depends on which subscription is selected.
func (m *Model) clampCursor() {
	if m.screen == ScreenServers {
		m.clampSubCursor()
	}
	n := m.rowCount()
	if n == 0 {
		m.cursor, m.top = 0, 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= n {
		m.cursor = n - 1
	}
	page := m.visibleRows()
	if page < 1 {
		m.top = m.cursor
		return
	}
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+page {
		m.top = m.cursor - page + 1
	}
	if m.top < 0 {
		m.top = 0
	}
}

// View renders the current frame on the alternate screen, so the interface
// leaves the user's scrollback untouched when it exits.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	// Ask the terminal to say when the window gains and loses focus. Without
	// it the interface polls a window nobody is looking at (§5.14); a terminal
	// that does not answer simply never blurs, which is the old behaviour.
	v.ReportFocus = true
	// The mouse is an accelerator, never the only way to do anything (§5.4);
	// cell-motion tracking is enough for clicks and the wheel.
	if m.profile.Mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}
