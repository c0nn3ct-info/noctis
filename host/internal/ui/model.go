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
	"context"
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
	case screenRules:
		return "tui.screen.rules"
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
	subs     []app.SubscriptionSummary
	profiles []app.ProfileSummary
	sessions []Session
	config   []app.ConfigEntry

	// now is the model's clock: the time the last tick carried. What the screens
	// count from it — how long a session has run, how long ago a subscription was
	// fetched — is therefore a function of the messages, like everything else.
	now time.Time

	// cursor is the focused row on the current screen, an index into its visible
	// list; top is the first row drawn, so a long list scrolls. Focus is
	// separate from the stored selection (§5.6): moving the cursor connects
	// nothing. screenCursor and screenTop hold each other screen's position while
	// it is not shown, so switching screens returns to where you were.
	cursor       int
	top          int
	screenCursor map[Screen]int
	screenTop    map[Screen]int

	// filter is what the servers are searched for (search.go); filtering is true
	// while it is being typed, when single-key commands yield to text entry (§5.4).
	// filterInput is the field behind it, so the query can be edited rather than
	// only appended to; filter is its value, which everything else matches on.
	filter      string
	filterInput input
	filtering   bool
	searchFrom  searchHome
	searched    *searchMemo

	// latency holds the last ping result per server id; pinging marks the ones
	// a result is awaited for, so the list shows progress without a fake zero.
	latency map[string]app.PingResult
	pinging map[string]bool
	// race is a search for the fastest under way, and ranked the figures the list
	// is ordered by while a check is (fastest.go).
	race   pingRace
	ranked map[string]app.PingResult
	// measures is whether the servers on the screen are measured without asking;
	// measuring is that being about to happen, measured the servers it was done
	// for, and unheard the failures it does not believe yet (measure.go).
	measures  bool
	measuring bool
	measured  map[string]bool
	unheard   []app.PingResult
	// sortLatency lists the servers by those results rather than in the order the
	// subscription gave them.
	sortLatency bool
	// renewing is the subscription being fetched because its time has come, and
	// renewed when that was last done for each (renew.go).
	// renewAsked is what the reader asked for while it was out.
	renewing   string
	renewed    map[string]time.Time
	renewAsked renewAsk
	// refreshing names the subscription being fetched, "" when none is.
	refreshing string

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
	// addPinned is the reader having said with Tab which kind it is, after which
	// the field stops guessing.
	adding    bool
	addSub    bool
	addPinned bool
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

	// picking is the choice of how far a connection reaches (reach.go), and
	// pickCursor the row its cursor is on. pickKeep is the box that makes it the
	// reach to start with, pickFor the server waiting to be connected to, and
	// firstTime whether no server ever has been.
	picking    bool
	pickCursor int
	pickKeep   bool
	pickFor    string
	firstTime  bool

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
	editErr    string

	// showDetail is the full server-detail overlay (§5.4: o), the same on a wide
	// and a narrow terminal.
	showDetail bool

	// conn is the session the interface owns, nil when none. connecting marks a
	// start in flight, since connectAt, which connCancel abandons; cancelling is
	// that having been asked and not answered yet. stopping marks a session on its
	// way down at this interface's request. connLog is the core's output,
	// sanitised, for the Log screen.
	conn        Conn
	connMeta    ConnMeta
	connecting  bool
	connectID   string
	connectAt   time.Time
	connectedAt time.Time
	connCancel  context.CancelFunc
	cancelling  bool
	stopping    bool
	connLog     []string
	// live is whether the server behind conn answers (check.go).
	live liveCheck
	// rules is the open rules page of the Routes screen, ruleForm the field a rule
	// is typed into, and ruleStore the changes on their way to the store (rules.go).
	rules     rulesPage
	ruleForm  ruleForm
	ruleStore ruleStore
	// copyStep is which form of the session's address the next c copies.
	copyStep int
	// connErr is why the last connection is not there: it did not come up, or its
	// core stopped (crashed). failID and failName are the server it was for, and
	// failStep the catalog key of what to try next.
	connErr  string
	crashed  bool
	failID   string
	failName string
	failStep string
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

	// mode is how far the next connection reaches: 0 a listener only, 2 the
	// machine's proxy settings pointed at it, 3 TUN (§4). m selects it.
	mode int
	// tunSupported is whether mode 3 (TUN) can run: the privileged component is
	// installed and the platform is qualified. While it is false the choice shows
	// mode 3 with tunReason, and does not take it (§4.4).
	tunSupported bool
	tunReason    string
	// routing is how the core routes traffic: global (all through the tunnel),
	// rules (by the active profile), or direct. The Routes screen selects it.
	// routingGen counts the writes of it, so a snapshot read before one and
	// delivered after cannot put the old value back.
	routing    string
	routingGen int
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
	// held is a network kept closed for a session that is not this interface's.
	held heldKind
	// heldUnanswered counts the questions about it in a row that no service answered.
	heldUnanswered int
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
	// flash is a one-shot message on the rule over the keybar, there until the
	// next key: what the last action came to. flashErr tints it as a failure.
	flash    string
	flashErr bool

	// spin is the spinner's step and spinning whether its next one is scheduled
	// (motion.go).
	spin     int
	spinning bool

	// focused is whether the terminal window has focus, and statsInFlight
	// whether a traffic sample is still on its way back. Together they are the
	// idle-quiet rules of §5.14: a blurred window asks for nothing, and only one
	// sample is ever outstanding. Neither pauses the session — its stream, its
	// supervision and its rollback are commands of their own and keep running.
	focused       bool
	statsInFlight bool

	// themeProbing is the `auto` theme's background probe still in flight
	// (§5.10), and themeFallback the theme taken when the terminal does not say:
	// what its environment suggests, or dark.
	themeProbing  bool
	themeFallback string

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
	Server    string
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
		searched:     &searchMemo{},
		// The log starts pinned to its tail; scrolling releases it (§5.14).
		logFollow: true,
		// A terminal that never reports focus never blurs, so starting focused
		// is both the truth and the safe default.
		focused:  true,
		downHist: newRing(trafficSamples),
		upHist:   newRing(trafficSamples),
		// `auto` has no theme yet: the probe Init sends decides (§5.10).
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

// saveCursorFor sets the position a screen that is not shown will come back to.
// The map is replaced, not written into: every copy of the model shares it.
func (m *Model) saveCursorFor(s Screen, cursor int) {
	next := map[Screen]int{}
	for k, v := range m.screenCursor {
		next[k] = v
	}
	next[s] = cursor
	m.screenCursor = next
}

// openScreen switches to a screen. Each keeps its own cursor and scroll, so
// tabbing away and back returns to where you were (§5.6: focus is preserved).
func (m Model) openScreen(target Screen) (tea.Model, tea.Cmd) {
	var left tea.Cmd
	if m.rulesOn() {
		m, left = m.closeRules()
	}
	if target != m.screen {
		m.saveCursor()
		m.screen = target
		if _, seen := m.screenCursor[target]; !seen && target == ScreenRoutes {
			// The first look at the profiles starts on the one in use.
			for i, p := range m.profiles {
				if p.Active {
					m.saveCursorFor(target, i)
				}
			}
		}
		m.restoreCursor()
		m.clampCursor()
	}
	return m, tea.Batch(left, m.ensureProfileDetail())
}

// WithService sets the app service the action loop calls (the launcher passes
// the real app; tests pass a fake).
func (m Model) WithService(s Service) Model {
	m.svc = s
	return m
}

// WithServers seeds the server snapshot (used by the loader and by tests). Focus
// starts on the servers pane, on the server that was connected to last or the
// first of the first group, so the usual start is one Enter; Tab or ← moves to
// the subscriptions pane to pick another group (§5.3).
func (m Model) WithServers(s []app.ServerSummary) Model {
	m.servers = s
	m.pane, m.subCursor, m.cursor, m.top = paneServers, 0, 0, 0
	for i := range s {
		if s[i].Selected {
			m.focusServer(s[i].ID)
			break
		}
	}
	return m
}

// WithSubscriptions seeds the subscription snapshot. It goes before WithServers,
// which looks for the selected server among the groups.
func (m Model) WithSubscriptions(s []app.SubscriptionSummary) Model {
	m.subs = s
	return m
}

// WithClock sets the time the first frame counts from.
func (m Model) WithClock(at time.Time) Model {
	m.now = at
	return m
}

// WithThemeFallback sets the theme `auto` falls back to when the terminal does
// not say what its background is.
func (m Model) WithThemeFallback(name string) Model {
	m.themeFallback = name
	return m
}

// WithSize sets the frame size (used by tests; the program sends a size msg).
func (m Model) WithSize(w, h int) Model {
	m.width, m.height = w, h
	m.clampCursor()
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
// probe, and why not. It is called before WithMode so a TUN default can be
// honoured or fall back.
func (m Model) WithTUN(supported bool, reason string) Model {
	m.tunSupported, m.tunReason = supported, reason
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
// The probe cannot block: the request goes out as a command, the frame stays
// empty meanwhile, and a budget message closes the question whether or not the
// terminal answered (§5.10).
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.svc != nil {
		cmds = append(cmds, m.reloadCmd(), tickCmd(), m.heldCmd())
	}
	if m.themeProbing {
		cmds = append(cmds, tea.RequestBackgroundColor, themeProbeCmd())
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// Update turns a message into the next model, and starts the spinner when that
// left something under way.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	was := m.trouble()
	next, cmd := m.update(msg)
	m, cmd = next.(Model).measureSoon(cmd)
	cmd = m.ring(was, cmd)
	return m.kickSpinner(cmd)
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, ok := m.tunUpdate(msg); ok {
		return next, cmd
	}
	if next, cmd, ok := m.checkUpdate(msg); ok {
		return next, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampCursor()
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
		// The budget ran out with no answer, which is common: a multiplexer, an
		// old emulator. The environment's hint is taken, or dark, which is what
		// most terminals are.
		if !m.themeProbing {
			return m, nil
		}
		m.themeProbing = false
		if m.themeFallback != "" {
			return m.withTheme(m.themeFallback), nil
		}
		return m.withTheme("dark"), nil
	case spinMsg:
		return m.stepSpinner(msg.at)
	case tickMsg:
		m.tick(msg.at)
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
		if m.asksHeld() {
			cmds = append(cmds, m.heldCmd())
		}
		m, renew := m.renew()
		return m, tea.Batch(append(cmds, renew)...)
	case tea.FocusMsg:
		if m.focused {
			return m, nil
		}
		// Coming back resumes exactly one poll cycle, not a burst catching up on
		// what was missed while away.
		m.focused = true
		m.remeasure()
		m, check := m.recheck()
		return m, tea.Batch(m.reloadCmd(), tickCmd(), check)
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case LeaveMsg:
		return m.doQuit()
	case statsMsg:
		m.statsInFlight = false
		if msg.id == m.connMeta.ID { // not a session that has ended since
			m.applyStats(msg)
		}
		return m, nil
	case reloadedMsg:
		m.tick(msg.at)
		tested := m.checksOn()
		m.profiles, m.config, m.sessions = msg.profiles, msg.config, msg.sessions
		if msg.routing != "" && msg.routingGen == m.routingGen {
			m.routing = msg.routing
		}
		// The library may have gained, lost or reordered servers under the
		// cursor; it stays on the server it was on.
		m.keepFocus(func(m *Model) { m.servers, m.subs = msg.servers, msg.subs })
		m.clampCursor()
		var check tea.Cmd
		if !tested && m.checksOn() && m.effectiveRouting() != "direct" {
			m, check = m.startCheck(false) // the test was switched on with a session up
		}
		if m.rulesOn() {
			next, cmd := m.rulesReloaded()
			return next, tea.Batch(check, cmd)
		}
		return m, tea.Batch(check, m.ensureProfileDetail())
	case tunSupportMsg:
		m.tunSupported, m.tunReason = msg.ok, msg.reason
		return m, nil
	case stopDoneMsg:
		switch {
		case msg.err != nil:
			m.warn(m.cat.T("tui.flash.stopErr", "server", msg.name, "error", present.Line(msg.err.Error())))
		case msg.pending:
			m.warn(m.cat.T("tui.flash.stopPending", "server", msg.name))
		default:
			m.say(m.cat.T("tui.flash.stopped", "server", msg.name))
		}
		// The session may be gone now; re-read so the tunnels list catches up.
		return m, m.reloadCmd()
	case refreshedMsg:
		if msg.auto {
			return m.renewDone(msg)
		}
		m.refreshing = ""
		m.sayRefreshed(msg)
		// A subscription refresh may have added, dropped or renamed servers;
		// re-read so the list reflects it.
		return m, m.reloadCmd()
	case routingSetMsg:
		m.routingGen++
		if msg.err != nil {
			m.warn(m.cat.T("tui.flash.routingErr", "error", present.Line(msg.err.Error())))
			return m, m.reloadCmd()
		}
		return m, nil
	case profileUsedMsg:
		return m.profileUsed(msg)
	case reachKeptMsg:
		return m.reachKept(msg)
	case settingsSavedMsg:
		m = m.saved(msg.saved)
		if msg.err != nil {
			m.setErr, m.setErrName = present.Line(msg.err.Error()), msg.name
			m.warn(m.cat.T("tui.settings.failed", "name", m.settingTitle(msg.name)))
			return m, m.reloadCmd()
		}
		m.setErr, m.setErrName = "", ""
		return m, m.reloadCmd()
	case profileDoneMsg:
		if msg.err != nil {
			m.renameErr = true // a rejected name keeps the field open to fix
			return m, nil
		}
		m.renaming, m.renameKind, m.renameInput, m.renameID, m.renameErr = false, renameLogPath, input{}, "", false
		m.profileDetailID = "" // whatever changed, re-read it
		if msg.made.ID != "" {
			// A profile is made to be filled, and an empty row in the list does
			// not say how: its rules are the next thing.
			m.profiles = append(append([]app.ProfileSummary(nil), m.profiles...), msg.made)
			next, read := m.openRules(msg.made.ID)
			next.say(m.cat.T("tui.flash.rules.made", "name", present.Line(msg.made.Name)))
			return next, tea.Batch(read, m.reloadCmd())
		}
		return m, m.reloadCmd()
	case profileDetailMsg:
		if msg.err != nil {
			if m.rulesOn() && msg.id == m.rules.id {
				next, cmd := m.closeRules()
				next.warn(m.cat.T("tui.flash.rules.err", "error", present.Line(msg.err.Error())))
				return next, cmd
			}
			return m, nil
		}
		m.profileDetail, m.profileDetailID = msg.detail, msg.id
		m.rulesRead(msg.detail)
		return m, nil
	case rulesStoredMsg:
		return m.rulesStored(msg)
	case exportedMsg:
		if msg.err != nil {
			m.warn(m.cat.T("tui.flash.exportErr", "error", present.Line(msg.err.Error())))
			return m, nil
		}
		m.say(m.cat.T("tui.flash.exported", "path", present.Line(msg.path)))
		return m, nil
	case copiedMsg:
		if msg.err != nil || msg.uri == "" {
			m.warn(m.cat.T("tui.flash.copyErr"))
			return m, nil
		}
		m.say(m.cat.T("tui.flash.copied"))
		return m, tea.SetClipboard(msg.uri)
	case connectedMsg:
		if m.cancelling || m.quitting {
			// The start was abandoned and came up all the same, a moment before
			// the word reached it. Nobody is waiting for it: take it down again.
			return m, abandonCmd(msg.conn)
		}
		m.conn = msg.conn
		m.connMeta = msg.conn.Meta()
		// The handle knows the session id, not the store server id we asked
		// for; carry it so the list can mark the active row.
		if m.connMeta.ServerID == "" {
			m.connMeta.ServerID = m.connectID
		}
		// The start's context covers the start alone; it is dropped here, not
		// cancelled, since nothing is left for it to stop.
		m.connecting, m.connectID, m.connCancel, m.connLog = false, "", nil, nil
		m.logDropped, m.logBytes = 0, 0
		m.connectedAt = clock()
		m.tick(m.connectedAt)
		m.clearFailure()
		m.resetTraffic()
		m.tunWatchID, m.tunPhase, m.tunGen, m.tunBusy, m.tunRestoreFailed, m.tunDetail = "", "", 0, false, false, ""
		m.tunRestored, m.tunRestoring, m.tunNote, m.tunWarn = false, false, "", ""
		m.live, m.copyStep = liveCheck{gen: m.live.gen}, 0
		if m.connMeta.BusyPort != 0 && m.connMeta.Mode == 0 {
			m.warn(m.cat.T("tui.flash.portBusy", "port", m.connMeta.BusyPort))
		}
		cmds := []tea.Cmd{waitEvent(msg.conn)}
		if m.connMeta.Mode == 3 && m.svc != nil {
			// A mode-3 session's capture can fault under it; the watch is how
			// the interface hears of it. Its first answer is the current state.
			m.tunWatchID = m.connMeta.ID
			cmds = append(cmds, m.tunWatchCmd(m.tunWatchID, 0))
		}
		if m.ruleStore.dirty && !m.rulesOn() {
			// Its rules were changed while it was coming up.
			next, stop := m.settleRules()
			return next, tea.Batch(append(cmds, stop)...)
		}
		if m.checksOn() && m.effectiveRouting() != "direct" {
			next, check := m.startCheck(false)
			m, cmds = next, append(cmds, check)
		}
		return m, tea.Batch(cmds...)
	case connectFailedMsg:
		id, cancelled := m.connectID, m.cancelling
		m.connecting, m.connectID, m.cancelling, m.connCancel = false, "", false, nil
		switch {
		case m.quitting:
			return m, tea.Quit
		case cancelled:
			m.say(m.cat.T("tui.flash.cancelled"))
			return m, nil
		}
		m.fail(id, m.serverName(id), failReason(msg.err), msg.err)
		return m, nil
	case cancelledMsg:
		m.connecting, m.connectID, m.cancelling, m.connCancel = false, "", false, nil
		if m.quitting {
			return m, tea.Quit
		}
		m.say(m.cat.T("tui.flash.cancelled"))
		return m, nil
	case eventMsg:
		if msg.ev.Log != "" {
			line := present.Line(msg.ev.Log)
			m.appendLog(line)
			m.noteCheckLine(line)
		}
		if m.conn == nil {
			return m, nil
		}
		wait := waitEvent(m.conn)
		switch {
		case msg.ev.StopAsked && !m.stopping:
			// Another process asked through the session's mailbox: `noctis stop`,
			// or another interface. The owner is this one, so it does the stopping.
			next, cmd := m.disconnect()
			m = next.(Model)
			m.say(m.cat.T("tui.flash.stopAsked"))
			return m, tea.Batch(cmd, wait)
		case msg.ev.Exit && !msg.ev.Wanted && !m.stopping:
			why := m.cat.T("tui.conn.exited.quietly")
			if msg.ev.Err != "" {
				why = m.cat.T("tui.conn.exited", "error", present.Line(msg.ev.Err))
			}
			m.fail(m.connMeta.ServerID, present.Line(m.connMeta.Server), why, nil)
			// The core is gone and what was set up around it is not: the system
			// proxy still points at its port and the session is still on record as
			// running. Stopping is what puts both right.
			next, cmd := m.disconnect()
			return next, tea.Batch(cmd, wait)
		}
		return m, wait
	case streamClosedMsg:
		m.conn, m.connMeta, m.stopping, m.connectedAt = nil, ConnMeta{}, false, time.Time{}
		m.live = liveCheck{gen: m.live.gen + 1}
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
		return m, m.reloadCmd()
	case pingDoneMsg:
		return m.pinged(msg)
	case raceMsg:
		if m.race.run != nil && msg.gen == m.race.gen {
			m.endRace()
		}
		return m, nil
	case measureMsg:
		return m.measure()
	case removeDoneMsg:
		if msg.err != nil {
			m.warn(m.cat.T("tui.flash.removeErr", "error", present.Line(msg.err.Error())))
			return m, nil
		}
		m.dropServers(msg.ids)
		// Say what went and that it can come back: an undo nobody knows about
		// is not an undo (§5.8).
		m.say(m.cat.N("tui.flash.removed", len(msg.ids)))
		return m, nil
	case serverDetailMsg:
		if msg.err != nil || msg.server == nil {
			m.warn(m.cat.T("tui.flash.editOpenErr"))
			return m, nil
		}
		return m.buildEditor(msg.server), nil
	case editAppliedMsg:
		if msg.err != nil {
			m.editErr = present.Line(msg.err.Error())
			return m, nil
		}
		next := m.closeEditor()
		next.say(next.editFlash(msg.res))
		return next, next.reloadCmd()
	case subDetailMsg:
		if msg.err != nil {
			m.warn(m.cat.T("tui.flash.editOpenErr"))
			return m, nil
		}
		return m.buildSubEditor(msg.sub), nil
	case subEditAppliedMsg:
		if msg.err != nil {
			m.editErr = present.Line(msg.err.Error())
			return m, nil
		}
		next, name := m.closeEditor(), present.Line(subName(msg.sub))
		switch {
		case !msg.moved:
			next.say(next.cat.T("tui.flash.subEdited", "name", name))
		case next.refreshing != "" || next.renewing != "":
			next.say(next.cat.T("tui.flash.subMoved.later", "name", name))
		default:
			// A new address is given to have what is there.
			next.say(next.cat.T("tui.flash.subMoved", "name", name))
			next.refreshing = name
			return next, tea.Batch(next.reloadCmd(), next.refreshCmd(msg.sub.ID, name))
		}
		return next, next.reloadCmd()
	case profileFileMsg:
		if msg.err != nil {
			m.warn(m.cat.T("tui.flash.profileFileErr", "error", present.Line(msg.err.Error())))
			return m, nil
		}
		m.say(m.cat.T("tui.flash.profileFile", "what", present.Line(msg.summary)))
		return m, m.reloadCmd()
	case undoneMsg:
		if msg.err != nil || msg.restored == 0 {
			m.warn(m.cat.T("tui.flash.undoNone"))
			return m, nil
		}
		m.say(m.cat.N("tui.flash.undone", msg.restored))
		return m, m.reloadCmd()
	case addDoneMsg:
		m.addBusy = false
		// A subscription is stored once its first fetch answers, even when the
		// panel had no server for this client yet; a link is stored only when a
		// server came of it.
		if msg.err == nil && (msg.sub != "" || msg.added > 0) {
			m.servers, m.subs = msg.servers, msg.subs
			m.closeAdd()
			m.showAdded(msg)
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
			m.warn(m.cat.T("tui.flash.removeErr", "error", present.Line(msg.err.Error())))
			return m, nil
		}
		m.servers, m.subs = msg.servers, msg.subs
		m.clampSubCursor()
		m.clampCursor()
		name := ""
		if len(msg.res.Removed) > 0 {
			name = present.Line(msg.res.Removed[0])
		}
		m.say(m.cat.N("tui.flash.subRemoved", msg.res.Servers, "name", name))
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
		switch k = asCommand(k); k.String() {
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
	// Any key clears the message the last one left.
	m.flash, m.flashErr = "", false
	if asCommand(k).String() != "c" {
		m.copyStep = 0
	}
	// A pending confirmation is modal, and its safe answer is the default: only
	// y goes ahead, while n, Esc, q and Enter all back out (§5.8 — Cancel is the
	// safe default; aria2t answers its confirmations the same way). Enter is the
	// key a reader presses on reflex, so it must not be the destructive one.
	if m.confirm != confirmNone {
		switch asCommand(k).String() {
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
		return m.tunKey(asCommand(k))
	}
	// The layers that hold a text field: keys are characters, not commands.
	switch {
	case m.editing:
		return m.editorKey(k)
	case m.adding:
		return m.addKey(k)
	case m.renaming:
		return m.renameKey(k)
	case m.ruleForm.open:
		return m.ruleKey(k)
	case m.palette:
		return m.paletteKey(k)
	case m.filtering:
		return m.filterKey(k), nil
	case m.screen == ScreenSettings && m.setEditing:
		next, cmd, _ := m.settingsEditKey(k)
		return next, cmd
	}
	// From here on a key is a command, and is read by its place on the keyboard.
	k = asCommand(k)
	switch {
	case m.picking:
		return m.reachKey(k)
	case m.showDetail:
		// The detail overlay is modal: Esc or o closes it.
		if s := k.String(); s == "esc" || s == "o" || s == "q" {
			m.showDetail = false
		}
		return m, nil
	case m.showHelp:
		// The help overlay is modal: ↑↓ scroll it and any other key closes it,
		// which is what its footer promises.
		return m.helpKey(k)
	}
	// The Settings form owns its keys: two panes and a value being cycled. It
	// reports whether it handled the press, so what it does not want falls
	// through to the screen switches and the global keys below.
	if next, cmd, handled := m.settingsKey(k); handled {
		return next, cmd
	}
	return m.command(k)
}

// command runs the single-key commands. A key that applies on this screen and
// cannot act now says why: silence reads as a broken key.
func (m Model) command(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "q":
		return m.quit()
	case "esc":
		return m.back()
	case "?":
		m.showHelp = true
		return m, nil
	case "ctrl+p", "f2":
		m.palette, m.paletteInput, m.paletteCursor = true, newInput("", false), 0
		return m, nil
	case "1", "2", "3", "4", "5", "6":
		return m.openScreen(Screen(int(k.String()[0] - '0')))
	case "x":
		if m.screen == ScreenTunnels {
			return m.stopFocusedSession()
		}
		return m.disconnectOwn()
	case "m":
		return m.openReach()
	case "c":
		return m.copyAddress()
	case "t":
		return m.checkConnection()
	case "u":
		if m.rulesOn() {
			return m.rulesCommand(k)
		}
		// One step of undo, for the removal just made (§5.8).
		return m, m.undoCmd()
	case "o":
		if m.hasDetailRow() {
			m.showDetail = true
		}
		return m, nil
	}
	switch m.screen {
	case ScreenServers:
		return m.serversCommand(k)
	case ScreenRoutes:
		return m.routesCommand(k)
	case ScreenLog:
		switch k.String() {
		case "f":
			m.logFollow = !m.logFollow
			m.clampLogTop()
			return m, nil
		case "l":
			m.logLevel = (m.logLevel + 1) % logLevelCount
			m.clampLogTop()
			return m, nil
		case "s":
			return m.askExportLog()
		}
	case ScreenTunnels:
		if k.String() == "enter" {
			m.showDetail = m.hasDetailRow()
			return m, nil
		}
	}
	return m.navigate(k), nil
}

// serversCommand is the keys of the servers screen.
func (m Model) serversCommand(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "enter":
		return m.connectFocused()
	case "f":
		if m.refuse("server.fastest") {
			return m, nil
		}
		return m.findFastest()
	case "s":
		if m.refuse("servers.sort") {
			return m, nil
		}
		return m.toggleSort()
	case "/":
		if m.refuse("ui.filter") {
			return m, nil
		}
		m.openSearch()
		return m, nil
	case "p", "P":
		if m.refuse("server.ping") {
			return m, nil
		}
		if k.String() == "P" {
			return m.pingAll()
		}
		return m.pingFocused()
	case "a":
		m.openAdd(newInput("", false))
		return m, nil
	case "d":
		return m.askRemoveFocused()
	case "e":
		if m.refuse("server.edit") {
			return m, nil
		}
		// The servers pane edits the focused server; the subscriptions pane
		// edits the subscription its servers group under.
		if m.onServersPane() {
			return m.openEditor()
		}
		return m.openSubEditor()
	case "r":
		return m.refreshFocusedSubscription()
	case "R":
		return m.refreshAll()
	case "tab", "shift+tab":
		return m.togglePane(), nil
	case "y":
		return m.copyFocused()
	}
	return m.navigateServers(k), nil
}

// routesCommand is the keys of the routing screen.
func (m Model) routesCommand(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.rulesOn() {
		return m.rulesCommand(k)
	}
	// Every key but these acts on the profile under the cursor.
	onProfile := map[string]string{"enter": "profile.select", "e": "profile.edit", "f": "profile.fork",
		"d": "profile.remove", "s": "profile.export"}
	if id, ok := onProfile[k.String()]; ok && m.refuse(id) {
		return m, nil
	}
	switch k.String() {
	case "enter":
		return m.selectFocusedProfile()
	case "right", "l", "tab":
		return m.openFocusedRules()
	case "a":
		return m.askNewProfile()
	case "e":
		return m.askRenameProfile()
	case "f":
		return m.askForkProfile()
	case "d":
		return m.askRemoveProfile()
	case "s":
		return m.askExportProfile()
	case "i":
		return m.askImportProfile()
	case "G":
		return m.setRouting("global")
	case "R":
		return m.setRouting("rules")
	case "D":
		return m.setRouting("direct")
	}
	next := m.navigate(k)
	return next, next.ensureProfileDetail()
}

// back is Escape with no layer open: it undoes the nearest thing there is to undo
// — a connection on its way, a filter, a failure still on the card — and on any
// other screen it goes home, so one key always leads back to where the interface
// starts.
func (m Model) back() (tea.Model, tea.Cmd) {
	switch {
	case m.rulesOn():
		return m.closeRules()
	case m.screen != ScreenServers:
		return m.openScreen(ScreenServers)
	case m.connecting:
		return m.cancelConnect()
	case m.filter != "":
		m.keepFocus(func(m *Model) { m.filter, m.filterInput = "", input{} })
	case m.connErr != "" && !m.stopping:
		m.clearFailure()
	}
	return m, nil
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
		if m.addSwitchable() {
			m.addSub, m.addPinned, m.addErr, m.addReason = !m.addSub, true, false, ""
		}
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
		m.readAdd()
	}
	return m, nil
}

// readAdd takes the add field's new content: whatever the last attempt said no
// longer applies, and the kind is read again unless the reader has said it.
func (m *Model) readAdd() {
	m.addErr, m.addReason = false, ""
	if !m.addPinned {
		m.addSub = looksLikeSubscription(m.addInput.value)
	}
}

// openAdd opens the add overlay on value. A value that reads as a subscription
// URL opens it on that kind, so a pasted panel link is not tried as a proxy.
func (m *Model) openAdd(value input) {
	m.closeAdd()
	m.adding, m.addInput, m.addSub = true, value, looksLikeSubscription(value.value)
}

// closeAdd puts the overlay away with everything it held.
func (m *Model) closeAdd() {
	m.adding, m.addSub, m.addPinned, m.addBusy, m.addInput, m.addErr, m.addReason = false, false, false, false, input{}, false, ""
}

// showAdded leaves the reader on what they just added, with what to do next: a
// list that grew somewhere out of sight is an add that looks like it failed.
func (m *Model) showAdded(msg addDoneMsg) {
	m.filter, m.filterInput = "", input{}
	m.pane, m.cursor, m.top = paneServers, 0, 0
	if msg.sub == "" {
		m.focusServer(msg.first)
		text := m.cat.N("tui.flash.added", msg.added)
		if msg.skipped > 0 && msg.refused != nil {
			text += " " + m.cat.N("tui.flash.added.skipped", msg.skipped, "reason", m.refusalText(*msg.refused))
		}
		m.say(text)
		return
	}
	name := msg.sub
	for i, e := range m.subscriptions() {
		if msg.subID != "" && e.id == msg.subID {
			m.subCursor, name = i, e.name
		}
	}
	m.clampCursor()
	if msg.added == 0 {
		m.warn(m.cat.T("tui.flash.subAdded.empty", "name", present.Line(name)))
		return
	}
	m.say(m.cat.N("tui.flash.subAdded", msg.added, "name", present.Line(name)) + " " + m.cat.T("tui.flash.subAdded.next"))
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
		if f, ok := m.editRow(); ok {
			value, _ := f.value.paste(text)
			m.setEditRow(value)
		}
	case m.adding:
		if m.addBusy {
			break
		}
		m.addInput, _ = m.addInput.paste(text)
		m.readAdd()
	case m.renaming:
		m.renameInput, _ = m.renameInput.paste(text)
	case m.ruleForm.open:
		m.ruleForm.input, _ = m.ruleForm.input.paste(text)
	case m.palette:
		var changed bool
		if m.paletteInput, changed = m.paletteInput.paste(text); changed {
			m.paletteCursor = 0
		}
	case m.confirm != confirmNone, m.showDetail, m.showHelp, m.picking, m.tunModal():
		// A read-only layer has nowhere to put text.
	case m.filtering:
		var changed bool
		if m.filterInput, changed = m.filterInput.paste(text); changed {
			m.search()
		}
	case m.screen == ScreenSettings:
		if m.setEditing {
			m.setInput, _ = m.setInput.paste(text)
		}
	case m.rulesOn():
		if in, ok := newInput("", false).paste(text); ok && offRules(m) == "" {
			m.ruleForm = ruleForm{open: true, to: m.newRuleTo(), input: in}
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

// pingFocused checks the server under the cursor, or in the subscriptions pane the
// whole selected subscription (§5.4). The row shows progress until the result
// arrives (§5.3: no fake zero).
func (m Model) pingFocused() (tea.Model, tea.Cmd) {
	if !m.onServersPane() {
		return m.checkAll(m.groupServers(m.selectedSubKey()))
	}
	s, ok := m.focusedServer()
	if !ok {
		m.warn(offNoServer(m))
		return m, nil
	}
	return m.checkAll([]app.ServerSummary{s})
}

// pingAll checks every server the filter shows, taking a snapshot of the ids so
// the result lands on the right rows even if the list later changes (§5.5).
func (m Model) pingAll() (tea.Model, tea.Cmd) { return m.checkAll(m.visibleServers()) }

// checkAll checks the servers of a list that a TCP check says anything about, and
// says so when there are none.
func (m Model) checkAll(list []app.ServerSummary) (tea.Model, tea.Cmd) {
	ids := checkable(list)
	switch {
	case len(list) == 0:
		m.warn(m.cat.T("tui.off.servers"))
		return m, nil
	case len(ids) == 0:
		m.warn(m.cat.N("tui.flash.checkUDP", len(list)))
		return m, nil
	}
	return m.check(ids, false)
}

// copyFocused copies the focused server's share link to the clipboard, when the
// preference allows it (§5.4: copying credentials is an explicit opt-in). Off,
// it says why nothing was copied.
func (m Model) copyFocused() (tea.Model, tea.Cmd) {
	if m.refuse("server.copyUri") {
		return m, nil
	}
	s, _ := m.focusedServer()
	return m, m.copyCmd(s.ID)
}

// copyAddress copies the address the live session listens on: the one thing a
// reader needs outside this window. Which form of it a program takes differs, so
// pressing the key again gives the next one: the SOCKS address, the HTTP one, the
// commands that set both for a shell. The message carries what was copied, since a
// terminal may refuse the clipboard without saying so, and what comes next.
func (m Model) copyAddress() (tea.Model, tea.Cmd) {
	if m.refuse("session.copyAddress") {
		return m, nil
	}
	forms := m.addressForms()
	at := m.copyStep % len(forms)
	next := forms[(at+1)%len(forms)]
	m.copyStep = at + 1
	if len(forms) == 1 {
		m.say(m.cat.T("tui.flash.address", "address", forms[at].shown))
	} else {
		m.say(m.cat.T("tui.flash.address.next", "address", forms[at].shown, "next", next.name))
	}
	return m, tea.SetClipboard(forms[at].text)
}

// addressForm is one way of giving a program the session's address: the text, how
// the message shows it, and what it is called before it is copied.
type addressForm struct{ text, shown, name string }

// addressForms is the forms the session has, in the order c steps through them.
func (m Model) addressForms() []addressForm {
	out := make([]addressForm, 0, len(m.connMeta.Endpoints)+1)
	for _, e := range m.connMeta.Endpoints {
		addr := present.Line(e)
		name := m.cat.T("tui.copy.socks")
		if strings.HasPrefix(addr, "http://") {
			name = m.cat.T("tui.copy.http")
		}
		out = append(out, addressForm{addr, addr, name})
	}
	if m.connMeta.Shell != "" {
		out = append(out, addressForm{m.connMeta.Shell, m.cat.T("tui.copy.shell.done"), m.cat.T("tui.copy.shell")})
	}
	return out
}

// quit is the `q` key. A live session is worth one question first: leaving ends
// it, programs that were going through it stop working or go around it, and the
// question says which (§5.4, §5.8). With nothing running it leaves straight away.
func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.conn != nil && !m.stopping {
		m.confirm, m.confirmID, m.confirmName = confirmQuit, "", present.Line(m.connMeta.Server)
		return m, nil
	}
	return m.doQuit()
}

// doQuit ends the program, stopping a session the interface owns first so the
// core does not outlive the interface and the system proxy is put back. A
// connection still on its way is abandoned and waited for: it may have a core
// running already. Asked twice, it leaves without waiting.
func (m Model) doQuit() (tea.Model, tea.Cmd) {
	again := m.quitting
	m.quitting, m.pendingConnect = true, "" // nothing follows a session ended by leaving
	switch {
	case m.conn != nil:
		c := m.conn
		return m, tea.Sequence(func() tea.Msg { c.Stop(); return nil }, tea.Quit)
	case m.connecting && !again && m.connCancel != nil:
		m.cancelling = true
		m.connCancel()
		return m, nil
	}
	return m, tea.Quit
}

// LeaveMsg asks the interface to leave as `q` does, without the question: its
// window is gone and there is nobody to answer it.
type LeaveMsg struct{}

// StopSession ends whatever the interface still has running after its loop has
// ended. Stopping twice is stopping once (Conn.Stop).
func (m Model) StopSession() {
	if m.connCancel != nil {
		m.connCancel()
	}
	if m.conn != nil {
		m.conn.Stop()
	}
}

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
	if m.refuse("log.export") {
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
// at. The manual bucket has no subscription (§5.4).
func (m Model) refreshFocusedSubscription() (tea.Model, tea.Cmd) {
	if m.refuse("subscription.refresh") || m.refreshing != "" {
		return m, nil // one at a time: the rule already says which is out
	}
	subs := m.subscriptions()
	e := subs[clamp(m.subCursor, 0, len(subs)-1)]
	m.refreshing = present.Line(e.name)
	if m.renewing == e.id {
		m.renewAsked = askedOne // it is being fetched already: that is the answer
		return m, nil
	}
	return m, m.refreshCmd(e.id, m.refreshing)
}

// refreshAll re-fetches every subscription.
func (m Model) refreshAll() (tea.Model, tea.Cmd) {
	n := 0
	for _, e := range m.subscriptions() {
		if e.id != "" {
			n++
		}
	}
	switch {
	case n == 0:
		m.warn(m.cat.T("tui.off.subscriptions"))
		return m, nil
	case m.refreshing != "":
		return m, nil
	}
	m.refreshing = m.cat.N("tui.note.subs", n)
	if m.renewing != "" {
		m.renewAsked = askedAll // after the one that is out: two of the same are refused
		return m, nil
	}
	return m, m.refreshAllCmd()
}

// sayRefreshed says what a refresh came to: what changed, or why nothing did.
func (m *Model) sayRefreshed(msg refreshedMsg) {
	switch {
	case msg.err != nil && msg.all:
		m.warn(m.cat.T("tui.flash.refreshAllErr", "error", present.Line(msg.err.Error())))
	case msg.err != nil:
		m.warn(m.cat.T("tui.flash.refreshErr", "name", msg.name, "error", present.Line(msg.err.Error())))
	case msg.all:
		var added, removed int
		var failed []app.RefreshOutcome
		for _, o := range msg.outcomes {
			if o.Result == nil {
				failed = append(failed, o)
				continue
			}
			added += o.Result.Added
			removed += o.Result.Removed
		}
		if len(failed) > 0 {
			m.warn(m.cat.N("tui.flash.refreshSome", len(failed), "total", len(msg.outcomes),
				"name", m.subTitle(failed[0].ID, failed[0].Subscription), "error", present.Line(failed[0].Error)))
			return
		}
		m.say(m.cat.N("tui.flash.refreshedAll", len(msg.outcomes), "added", added, "removed", removed))
	case msg.res != nil && msg.res.Added+msg.res.Removed+msg.res.Updated == 0:
		m.say(m.cat.N("tui.flash.refreshedSame", msg.res.Kept, "name", msg.name))
	case msg.res != nil:
		m.say(m.cat.T("tui.flash.refreshed", "name", msg.name, "added", msg.res.Added, "removed", msg.res.Removed,
			"updated", msg.res.Updated, "kept", msg.res.Kept))
	}
}

// connectFocused acts on Enter: on a subscription it opens its servers, on a
// server it connects, and on the connected one it disconnects.
func (m Model) connectFocused() (tea.Model, tea.Cmd) {
	if !m.onServersPane() {
		if len(m.subServers()) > 0 {
			m.pane, m.cursor, m.top = paneServers, 0, 0
		}
		return m, nil
	}
	if m.refuse("server.connect") {
		return m, nil
	}
	s, _ := m.focusedServer()
	return m.connectTo(s.ID)
}

// connectTo makes one server the live session. A session that is up, or on its
// way down, is waited out first: the new one starts once the old stream, and any
// proxy restore, has finished.
func (m Model) connectTo(id string) (tea.Model, tea.Cmd) {
	switch {
	case m.connecting || id == "":
		return m, nil // a start is already in flight
	case m.stopping:
		m.pendingConnect = id
		return m, nil
	case m.conn != nil && m.connMeta.ServerID == id:
		// Enter on the active server toggles it off; details are on `o`.
		return m.disconnect()
	case m.conn != nil:
		m.pendingConnect = id
		return m.disconnect()
	case m.firstTime:
		return m.pickReach(id)
	}
	return m.startConnect(id)
}

// togglePane moves focus between the subscriptions pane and the servers pane.
// There is nothing to focus if the subscription has no servers, so it stays on
// the left; and below the split there is one pane.
func (m Model) togglePane() Model {
	switch {
	case !m.serversSplit():
	case m.pane == paneServers:
		m.pane = paneSubs
	case len(m.subServers()) > 0:
		m.pane = paneServers
	}
	return m
}

// startConnect begins a session for a server. The context covers the start alone,
// and is what Escape cancels.
func (m Model) startConnect(id string) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	m.connecting, m.cancelling, m.connectID, m.connCancel, m.connectAt = true, false, id, cancel, clock()
	m.ruleStore.dirty = false // it reads the rules as they are stored
	m.tick(m.connectAt)
	m.clearFailure()
	return m, m.connectCmd(ctx, id)
}

// cancelConnect abandons a start that has not come up.
func (m Model) cancelConnect() (tea.Model, tea.Cmd) {
	if !m.cancelling && m.connCancel != nil {
		m.cancelling = true
		m.connCancel()
	}
	return m, nil
}

// abandonCmd stops a session that came up after its start was cancelled.
func abandonCmd(c Conn) tea.Cmd {
	return func() tea.Msg { c.Stop(); return cancelledMsg{} }
}

// disconnectOwn ends whatever this interface has going: a start, a switch to
// another server, or the live session.
func (m Model) disconnectOwn() (tea.Model, tea.Cmd) {
	switch {
	case m.connecting:
		return m.cancelConnect()
	case m.stopping:
		m.pendingConnect = "" // it is ending already; it will not be followed
		return m, nil
	case m.refuse("session.disconnect"):
		return m, nil
	}
	return m.disconnect()
}

// disconnect stops the owned session; the stream then closes and clears it.
func (m Model) disconnect() (tea.Model, tea.Cmd) {
	c := m.conn
	if c == nil || m.stopping {
		return m, nil
	}
	m.stopping = true
	return m, func() tea.Msg {
		c.Stop()
		return nil
	}
}

// setRouting selects the routing mode and persists it. On a live session it
// switches the session to the new routing the same way a new reach does: stop,
// then connect the same server again once it has fully stopped.
func (m Model) setRouting(mode string) (tea.Model, tea.Cmd) {
	if m.refuse("routing." + mode) {
		return m, nil
	}
	was := m.effectiveRouting()
	m.routing = mode
	m.routingGen++
	m.say(m.cat.T("tui.flash.routing." + mode))
	save := m.setRoutingCmd(mode)
	if m.effectiveRouting() == was {
		return m, save
	}
	next, stop := m.reroute()
	return next, tea.Batch(save, stop)
}

// reroute restarts a live session so that a change to the routing reaches it.
func (m Model) reroute() (tea.Model, tea.Cmd) {
	if m.conn == nil || m.stopping {
		return m, nil
	}
	m.pendingConnect = m.connMeta.ServerID
	return m.disconnect()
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
	now := clock()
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

// focusedSession is the session under the cursor on the tunnels screen.
func (m Model) focusedSession() (Session, bool) {
	if m.screen != ScreenTunnels || m.cursor < 0 || m.cursor >= len(m.sessions) {
		return Session{}, false
	}
	return m.sessions[m.cursor], true
}

// stopFocusedSession stops the session under the cursor. This interface's own it
// stops itself; any other's owner is asked, and does the stopping, so the reload
// afterwards shows whether it went.
func (m Model) stopFocusedSession() (tea.Model, tea.Cmd) {
	s, _ := m.focusedSession()
	switch {
	case m.connecting, m.ownSession(s):
		return m.disconnectOwn()
	case m.refuse("session.stop"):
		return m, nil
	}
	name := sessionName(s)
	m.say(m.cat.T("tui.flash.stopping", "server", name))
	return m, m.stopCmd(s.ID, name)
}

// surfaceBrowser is the browser helper's surface (observe.SurfaceBrowser).
const surfaceBrowser = "browser"

// sessionState is a tunnels row's state and what it means: stale for a gone
// owner, "helper" for the browser helper's core, else the lifecycle the owner
// wrote.
func (m Model) sessionState(s Session) (string, tone) {
	switch {
	case !s.Alive:
		return m.cat.T("tui.state.stale"), toneBad
	case s.Surface == surfaceBrowser:
		return m.cat.T("tui.state.browser"), toneDim
	}
	return present.Line(s.Lifecycle), toneGood
}

// askRemoveFocused opens the confirmation for removing the focused server, or in
// the other pane the focused subscription. The removal itself waits for a yes
// (§5.8).
func (m Model) askRemoveFocused() (tea.Model, tea.Cmd) {
	if m.refuse("server.remove") {
		return m, nil
	}
	if !m.onServersPane() {
		return m.askRemoveSubscription()
	}
	s, _ := m.focusedServer()
	m.confirm, m.confirmID, m.confirmName = confirmRemove, s.ID, present.Line(s.Name)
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
		if m.rulesOn() {
			if !m.rules.read {
				return 0
			}
			return len(m.rules.rows) + 1 // every other site
		}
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

// visibleRows is how many list rows fit in the work area, below whatever the
// screen has over its list. The chrome around it is not a constant: a short
// terminal drops the status line and gives the row back to the list (§5.9).
func (m Model) visibleRows() int {
	return maxInt(m.height-m.chromeRows()-m.aboveList(), 0)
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
	if m.height == 0 {
		// The lists are filled before the terminal has said its size. A scroll
		// worked out for a window of no height would stay with the real one and
		// open the list with its first rows hidden.
		m.top = 0
		return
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
	// No row is left hidden above while there is room for it below: the scroll
	// can have been set for a list that was longer or a window that was shorter.
	m.top = clamp(m.top, 0, maxInt(0, n-page))
}

// typing reports whether a text field has the keyboard.
func (m Model) typing() bool {
	return m.editing || m.ruleForm.open || (m.adding && !m.addBusy) || m.renaming || m.palette || m.filtering || m.setEditing
}

// View renders the current frame on the alternate screen, so the interface
// leaves the user's scrollback untouched when it exits.
func (m Model) View() tea.View {
	frame, x, y, ok := takeCursor(m.draw())
	v := tea.NewView(frame)
	v.AltScreen = true
	if ok && m.typing() {
		// The terminal's own cursor stands where the next character goes (§5.6).
		v.Cursor = tea.NewCursor(x, y)
		v.Cursor.Shape = tea.CursorBar
		v.Cursor.Blink = m.profile.Motion
	}
	// Ask the terminal to say when the window gains and loses focus. Without
	// it the interface polls a window nobody is looking at (§5.14); a terminal
	// that does not answer simply never blurs, which is the old behaviour.
	v.ReportFocus = true
	v.WindowTitle = m.windowTitle()
	// The mouse is an accelerator, never the only way to do anything (§5.4);
	// cell-motion tracking is enough for clicks and the wheel.
	if m.profile.Mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}
