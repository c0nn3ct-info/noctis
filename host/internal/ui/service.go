package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/observe"
	"noctis/internal/privileged"
)

// Service is the slice of internal/app the interface calls. The launcher passes
// the real *app.App; a test passes a fake, so the model's action loop is driven
// without a store or a network. Every method is one the CLI also calls, so the
// two surfaces cannot drift.
type Service interface {
	Ping(ctx context.Context, refs []string, timeout time.Duration) ([]app.PingResult, error)
	SelectServer(ref string) (*domain.Server, error)
	RemoveServers(refs []string) (app.RemoveResult, error)
	AddServers(uris []string) (app.AddResult, error)
	// ImportText reads a pasted subscription body (base64, a URI list) into
	// manual servers, the same reader `noctis add -` uses.
	ImportText(text string) (app.AddResult, error)
	// AddSubscription stores a subscription and fetches it once; a fetch that
	// fails stores nothing. RemoveSubscriptions deletes subscriptions with the
	// servers and profiles they own.
	AddSubscription(ctx context.Context, in app.AddSubscriptionInput) (*app.RefreshResult, error)
	RemoveSubscriptions(refs []string) (app.RemoveSubscriptionResult, error)
	ListServers() ([]app.ServerSummary, error)
	ListProfiles() ([]app.ProfileSummary, error)
	EffectiveConfig() ([]app.ConfigEntry, error)
	Status() (*observe.Listing, error)
	StopSession(ctx context.Context, ref string, deadline time.Duration) (*app.StopOutcome, error)
	SetRoutingMode(mode string) error
	// TUNSupported reports whether mode 3 (TUN) can run here, so the mode cycle
	// offers it only when it can (§4.4).
	TUNSupported() (bool, string)
	// The mode-3 controls (§5). TUNState reads the capture's phase and WatchTUN
	// waits for it to change, on a connection of its own; neither hands back
	// the gateway's credentials. RetryTUN raises a blocked capture again for
	// this process's session; RestoreTUN takes it down and ends the session. A
	// teardown the broker could not finish is privileged.ErrRestoreFailed.
	TUNState() (privileged.TUNInfo, error)
	WatchTUN(sinceGen uint64, wait time.Duration) (privileged.TUNInfo, error)
	RetryTUN() error
	RestoreTUN() error
	// TUNWatched is what the session's own watcher last heard, the reason its
	// last attempt to take the session back to a restarted broker failed
	// among it; false with no mode-3 session in this process.
	TUNWatched() (app.TUNWatch, bool)
	// RefreshSubscription re-fetches one subscription by id; RefreshAll does the
	// lot. The interface reloads the library afterwards to show the result.
	RefreshSubscription(ctx context.Context, ref string) error
	RefreshAll(ctx context.Context) error
	// SetConfig sets one preference by name; a bad name or value is rejected.
	SetConfig(name, value string) error
	// ServerURI returns a server's original share link, credentials included, for
	// the copy action.
	ServerURI(ref string) (string, error)
	// The routing-profile lifecycle (§5.5). Every one is the call the CLI makes;
	// the interface reloads the list afterwards to show the outcome.
	ShowProfile(ref string) (app.ProfileDetail, error)
	SelectProfile(ref string) error
	ClearProfile() error
	CreateProfile(name string) error
	ForkProfile(ref, name string) error
	RenameProfile(ref, name string) error
	RemoveProfiles(refs []string) error
	// ExportProfile writes one profile as a single-profile file and returns the
	// path; ImportProfile reads one back and reports what it changed. Both are
	// the CLI's own calls (§5.5: profile.export, profile.import).
	ExportProfile(ref, path string) (string, error)
	ImportProfile(path string) (string, error)
	// ServerDetail is one server in full, credentials included — what the editor
	// needs and the summary deliberately does not carry.
	ServerDetail(ref string) (*domain.Server, error)
	// EditServer changes a stored server's endpoint, credential or name (§5.7).
	EditServer(ref string, in app.EditServerInput) (app.EditResult, error)
	// SubscriptionDetail is one subscription's current name, URL and interval —
	// what the subscription editor opens on, which the library snapshot does not
	// carry. EditSubscription writes them back without fetching.
	SubscriptionDetail(ref string) (app.SubscriptionSummary, error)
	EditSubscription(ref string, in app.EditSubscriptionInput) (app.SubscriptionSummary, error)
	// UndoRemove puts back what the last removal took and reports how many went
	// back (§5.8). It is one step: the mistake you just made, not a history.
	UndoRemove() (int, error)
	// ExportLog writes the session log to a file and returns the path it wrote.
	// The lines are the sanitised ones the screen holds (§5.12): the export is a
	// file a reader opens in another program, so it carries no control sequences
	// of its own. An empty path is the caller's problem to reject.
	ExportLog(path string, lines []string) (string, error)
	// Connect starts a session for the server and returns a handle the
	// interface streams and stops. mode is the system integration (0 a
	// listener, 2 the system proxy); routing is global|rules|direct.
	Connect(ctx context.Context, ref string, mode int, routing string) (Conn, error)
}

// profileDoneMsg reports that a profile changed. err keeps a rejected name in
// front of the reader; otherwise the list is re-read.
type profileDoneMsg struct{ err error }

// profileCmd runs one profile call off the update loop.
func profileCmd(fn func() error) tea.Cmd {
	if fn == nil {
		return nil
	}
	return func() tea.Msg { return profileDoneMsg{err: fn()} }
}

// profileDetailMsg carries the focused profile's rules, fetched on demand: the
// list has room for a count, the panel for the rules themselves.
type profileDetailMsg struct {
	id     string
	detail app.ProfileDetail
	err    error
}

// profileDetailCmd reads one profile in full off the update loop.
func (m Model) profileDetailCmd(id string) tea.Cmd {
	svc := m.svc
	if svc == nil || id == "" {
		return nil
	}
	return func() tea.Msg {
		d, err := svc.ShowProfile(id)
		return profileDetailMsg{id: id, detail: d, err: err}
	}
}

// profileFileMsg carries the outcome of a profile export or import: what the
// call did, in a sentence, or why it could not.
type profileFileMsg struct {
	summary string
	err     error
}

// exportProfileCmd writes the focused profile off the update loop.
func (m Model) exportProfileCmd(ref, path string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" || path == "" {
		return nil
	}
	return func() tea.Msg {
		written, err := svc.ExportProfile(ref, path)
		return profileFileMsg{summary: written, err: err}
	}
}

// importProfileCmd reads a profile file off the update loop.
func (m Model) importProfileCmd(path string) tea.Cmd {
	svc := m.svc
	if svc == nil || path == "" {
		return nil
	}
	return func() tea.Msg {
		summary, err := svc.ImportProfile(path)
		return profileFileMsg{summary: summary, err: err}
	}
}

// serverDetailMsg carries the full record the editor opens on.
type serverDetailMsg struct {
	server *domain.Server
	err    error
}

// serverDetailCmd reads one server in full off the update loop.
func (m Model) serverDetailCmd(ref string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		s, err := svc.ServerDetail(ref)
		return serverDetailMsg{server: s, err: err}
	}
}

// editAppliedMsg carries the outcome of an apply: what the store did beyond
// taking the fields, or why it refused.
type editAppliedMsg struct {
	res app.EditResult
	err error
}

// applyEditCmd commits the editor's form off the update loop.
func (m Model) applyEditCmd() tea.Cmd {
	svc := m.svc
	ref := m.editID
	in := m.editInput()
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		res, err := svc.EditServer(ref, in)
		return editAppliedMsg{res: res, err: err}
	}
}

// subDetailMsg carries the subscription the editor opens on.
type subDetailMsg struct {
	sub app.SubscriptionSummary
	err error
}

// subDetailCmd reads one subscription in full off the update loop.
func (m Model) subDetailCmd(ref string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		s, err := svc.SubscriptionDetail(ref)
		return subDetailMsg{sub: s, err: err}
	}
}

// subEditAppliedMsg carries the outcome of a subscription edit.
type subEditAppliedMsg struct {
	sub app.SubscriptionSummary
	err error
}

// applySubEditCmd commits the subscription editor's form off the update loop.
func (m Model) applySubEditCmd() tea.Cmd {
	svc := m.svc
	ref := m.editID
	in := m.subEditInput()
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		sub, err := svc.EditSubscription(ref, in)
		return subEditAppliedMsg{sub: sub, err: err}
	}
}

// undoneMsg carries the outcome of an undo: how many servers went back, or why
// none did.
type undoneMsg struct {
	restored int
	err      error
}

// undoCmd puts back the last removal off the update loop.
func (m Model) undoCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		n, err := svc.UndoRemove()
		return undoneMsg{restored: n, err: err}
	}
}

// exportedMsg carries the outcome of a log export: the path written, or the
// error to flash.
type exportedMsg struct {
	path string
	err  error
}

// exportLogCmd writes the log off the update loop. The lines travel with the
// command, so a log that grows while the write runs cannot change what was
// written.
func (m Model) exportLogCmd(path string) tea.Cmd {
	svc := m.svc
	if svc == nil || path == "" {
		return nil
	}
	lines := append([]string(nil), m.logLines()...)
	return func() tea.Msg {
		written, err := svc.ExportLog(path, lines)
		return exportedMsg{path: written, err: err}
	}
}

// copiedMsg carries the outcome of a copy: the share link to put on the
// clipboard, or an error to flash.
type copiedMsg struct {
	uri string
	err error
}

// copyCmd fetches a server's share link off the update loop.
func (m Model) copyCmd(ref string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		uri, err := svc.ServerURI(ref)
		return copiedMsg{uri: uri, err: err}
	}
}

// settingsSavedMsg carries the outcome of committing the settings form: the
// setting that was refused and why, or nothing at all when every one took.
type settingsSavedMsg struct {
	name string
	err  error
}

// saveSettingsCmd commits the form's drafts off the update loop, in order. It
// stops at the first refusal so the reader is told about one problem rather than
// a list, and the settings after it stay in the draft to be tried again.
func (m Model) saveSettingsCmd(edits [][2]string) tea.Cmd {
	svc := m.svc
	if svc == nil || len(edits) == 0 {
		return nil
	}
	return func() tea.Msg {
		for _, e := range edits {
			if err := svc.SetConfig(e[0], e[1]); err != nil {
				return settingsSavedMsg{name: e[0], err: err}
			}
		}
		return settingsSavedMsg{}
	}
}

// refreshedMsg reports that a subscription refresh finished; Update reloads the
// library to show whatever it changed.
type refreshedMsg struct{}

// refreshCmd re-fetches one subscription off the update loop.
func (m Model) refreshCmd(ref string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		_ = svc.RefreshSubscription(context.Background(), ref)
		return refreshedMsg{}
	}
}

// refreshAllCmd re-fetches every subscription off the update loop.
func (m Model) refreshAllCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		_ = svc.RefreshAll(context.Background())
		return refreshedMsg{}
	}
}

// setRoutingCmd persists the routing mode off the update loop.
func (m Model) setRoutingCmd(mode string) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		_ = svc.SetRoutingMode(mode)
		return nil
	}
}

// Conn is a live session the interface owns: its description, a stream of the
// core's output and exit, the running traffic totals, and a stop. The launcher
// wraps app.Running; a test gives a fake, so the connect loop runs without a
// core.
type Conn interface {
	Meta() ConnMeta
	// Next blocks for the next event and returns false once the stream ends.
	Next() (ConnEvent, bool)
	// Stats returns the session's cumulative bytes; ok is false when the core
	// has no stats controller (xray) or it could not be read.
	Stats() (up, down int64, ok bool)
	Stop()
}

// statsMsg carries a traffic sample back into Update.
type statsMsg struct {
	up, down int64
	ok       bool
}

// statsCmd reads the current traffic totals off the update loop.
func (m Model) statsCmd() tea.Cmd {
	c := m.conn
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		up, down, ok := c.Stats()
		return statsMsg{up: up, down: down, ok: ok}
	}
}

// ConnMeta describes a live session for the status line and the list.
type ConnMeta struct {
	ServerID  string
	Server    string
	Core      string
	Version   string
	ID        string
	Endpoints []string
	Mode      int
}

// ConnEvent is one thing the core reported: a log line, or its exit.
type ConnEvent struct {
	Log  string
	Exit bool
	Err  string
}

type connectedMsg struct{ conn Conn }
type connectFailedMsg struct{ err error }
type eventMsg struct{ ev ConnEvent }
type streamClosedMsg struct{}

// connectCmd starts a session off the update loop. mode 0 is a plain listener;
// modes 2 and 3 wait on the guardian, an open gate.
func (m Model) connectCmd(ref string) tea.Cmd {
	svc := m.svc
	mode := m.mode
	routing := m.routing
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		c, err := svc.Connect(context.Background(), ref, mode, routing)
		if err != nil {
			return connectFailedMsg{err}
		}
		return connectedMsg{c}
	}
}

// waitEvent reads the next event from a connection. Each event re-issues this,
// so the core's output streams into Update one line at a time until the stream
// closes.
func waitEvent(c Conn) tea.Cmd {
	return func() tea.Msg {
		ev, ok := c.Next()
		if !ok {
			return streamClosedMsg{}
		}
		return eventMsg{ev}
	}
}

// stopDoneMsg carries the outcome of a stop request.
type stopDoneMsg struct{}

// stopCmd asks a session's owner to stop, off the update loop, then the model
// reloads to reflect whether it went. The owner does the stopping; this only
// asks (§3.4).
func (m Model) stopCmd(id string) tea.Cmd {
	svc := m.svc
	if svc == nil || id == "" {
		return nil
	}
	return func() tea.Msg {
		_, _ = svc.StopSession(context.Background(), id, 0)
		return stopDoneMsg{}
	}
}

// reloadInterval is how often the interface re-reads the store and the session
// registry, so it stays a live view of what other processes do (§6: a snapshot
// at most ~1 Hz, and at least one every ten seconds for freshness).
const reloadInterval = 3 * time.Second

// reloadedMsg carries a fresh snapshot of everything the screens render.
type reloadedMsg struct {
	servers  []app.ServerSummary
	profiles []app.ProfileSummary
	config   []app.ConfigEntry
	sessions []Session
}

// tickMsg fires the periodic reload.
type tickMsg struct{}

// reloadCmd re-reads the store and the registry off the update loop. A read that
// fails leaves that slice empty rather than tearing down the view.
func (m Model) reloadCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		msg := reloadedMsg{}
		msg.servers, _ = svc.ListServers()
		msg.profiles, _ = svc.ListProfiles()
		msg.config, _ = svc.EffectiveConfig()
		if listing, err := svc.Status(); err == nil && listing != nil {
			for _, e := range listing.Entries {
				msg.sessions = append(msg.sessions, Session{
					ID: e.Record.SessionID, Surface: e.Record.Surface,
					Core: string(e.Record.Core.ID), Mode: e.Record.Mode,
					Lifecycle: e.Record.Lifecycle, Alive: e.Alive,
				})
			}
		}
		return msg
	}
}

// tickCmd schedules the next reload.
func tickCmd() tea.Cmd {
	return tea.Tick(reloadInterval, func(time.Time) tea.Msg { return tickMsg{} })
}

// themeProbeBudget is how long the `auto` theme waits for the terminal to say
// what its background is. A terminal that does not answer is common — a
// multiplexer, an old emulator, a pipe-like pty — and the interface must not
// wait on it, so the budget closes the question and the frame stays in
// terminal-default colours (§5.10).
const themeProbeBudget = 250 * time.Millisecond

// themeProbeTimeoutMsg ends the background probe, answered or not.
type themeProbeTimeoutMsg struct{}

// themeProbeCmd closes the probe once the budget is spent.
func themeProbeCmd() tea.Cmd {
	return tea.Tick(themeProbeBudget, func(time.Time) tea.Msg { return themeProbeTimeoutMsg{} })
}

// addDoneMsg carries the outcome of an add and the refreshed list. refused is
// the first entry that was turned away, so the field that stays open can say
// what to fix. sub names the subscription
// when one was added.
type addDoneMsg struct {
	servers []app.ServerSummary
	added   int
	sub     string
	refused *app.AddEntry
	err     error
}

// addCmd stores what the add field holds, then re-reads the library so the list
// reflects it. The field is one line, so a paste of several links arrives
// space-separated and each is its own link. A single value that is no link at
// all is read as a subscription body instead — a base64 blob copied out of a
// panel is the common case.
func (m Model) addCmd(value string) tea.Cmd {
	svc := m.svc
	tokens := strings.Fields(value)
	if svc == nil || len(tokens) == 0 {
		return nil
	}
	return func() tea.Msg {
		var res app.AddResult
		var err error
		if len(tokens) == 1 && !strings.Contains(tokens[0], "://") {
			res, err = svc.ImportText(tokens[0])
		} else {
			res, err = svc.AddServers(tokens)
		}
		if err != nil {
			return addDoneMsg{err: err}
		}
		servers, _ := svc.ListServers()
		return addDoneMsg{servers: servers, added: res.Added(), refused: firstRefused(res)}
	}
}

// firstRefused is the first entry that did not become a new server, or nil.
func firstRefused(res app.AddResult) *app.AddEntry {
	for i := range res.Entries {
		if res.Entries[i].Outcome != app.AddedNew {
			return &res.Entries[i]
		}
	}
	return nil
}

// addSubCmd stores a subscription and fetches it once. A fetch that fails
// stores nothing and comes back as the reason.
func (m Model) addSubCmd(rawURL string) tea.Cmd {
	svc := m.svc
	rawURL = strings.TrimSpace(rawURL)
	if svc == nil || rawURL == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), subscriptionTimeout)
		defer cancel()
		res, err := svc.AddSubscription(ctx, app.AddSubscriptionInput{URL: rawURL})
		if err != nil {
			return addDoneMsg{err: err}
		}
		servers, _ := svc.ListServers()
		return addDoneMsg{servers: servers, added: res.Added, sub: res.Subscription}
	}
}

// subscriptionTimeout bounds one subscription fetch started from the
// interface, so a panel that never answers does not hold the overlay forever.
const subscriptionTimeout = 30 * time.Second

// removeSubDoneMsg carries the outcome of removing a subscription.
type removeSubDoneMsg struct {
	res     app.RemoveSubscriptionResult
	servers []app.ServerSummary
	err     error
}

// removeSubCmd removes a subscription with what it owns, then re-reads the
// library.
func (m Model) removeSubCmd(id string) tea.Cmd {
	svc := m.svc
	if svc == nil || id == "" {
		return nil
	}
	return func() tea.Msg {
		res, err := svc.RemoveSubscriptions([]string{id})
		if err != nil {
			return removeSubDoneMsg{err: err}
		}
		servers, _ := svc.ListServers()
		return removeSubDoneMsg{res: res, servers: servers}
	}
}

// removeDoneMsg carries the outcome of a removal.
type removeDoneMsg struct {
	ids []string
	err error
}

// removeCmd removes servers off the update loop.
func (m Model) removeCmd(ids []string) tea.Cmd {
	svc := m.svc
	if svc == nil || len(ids) == 0 {
		return nil
	}
	return func() tea.Msg {
		_, err := svc.RemoveServers(ids)
		return removeDoneMsg{ids: ids, err: err}
	}
}

// pingDoneMsg carries a ping run's results back into Update.
type pingDoneMsg struct {
	results []app.PingResult
}

// pingCmd runs a ping off the update loop and returns its results as a message.
// A cancelled program abandons it; the results simply never arrive.
func (m Model) pingCmd(refs []string) tea.Cmd {
	svc := m.svc
	if svc == nil || len(refs) == 0 {
		return nil
	}
	return func() tea.Msg {
		res, _ := svc.Ping(context.Background(), refs, 0)
		return pingDoneMsg{results: res}
	}
}
