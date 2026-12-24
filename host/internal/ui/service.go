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
	// PingEach measures the connect latency of the servers refs name and reports
	// each as it answers, from several goroutines; sent is called once, when the
	// last connect has gone out.
	PingEach(ctx context.Context, refs []string, result func(app.PingResult), sent func()) error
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
	// RoutingMode is the stored mode, which another process may have changed, and
	// which choosing a profile changes too.
	RoutingMode() (string, error)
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
	// ListSubscriptions is the subscriptions themselves, with what the panel last
	// said about them: one that brought no server yet is in no server's row, and
	// the traffic, the expiry and the last error have nowhere else to come from.
	ListSubscriptions() ([]app.SubscriptionSummary, error)
	// RefreshSubscription re-fetches one subscription by id; RefreshAll does the
	// lot. Both say what changed, and why nothing did when a fetch failed.
	RefreshSubscription(ctx context.Context, ref string) (*app.RefreshResult, error)
	RefreshAll(ctx context.Context) ([]app.RefreshOutcome, error)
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
	CreateProfile(name string) (app.ProfileSummary, error)
	ForkProfile(ref, name string) (app.ProfileSummary, error)
	// EditProfile changes a profile's rules, all of the changes or none, and
	// returns it as stored.
	EditProfile(ref string, in app.EditProfileInput) (app.ProfileDetail, error)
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
// front of the reader; otherwise the list is re-read. made is a profile that did
// not exist before.
type profileDoneMsg struct {
	err  error
	made app.ProfileSummary
}

// profileCmd runs one profile call off the update loop.
func profileCmd(fn func() error) tea.Cmd {
	if fn == nil {
		return nil
	}
	return func() tea.Msg { return profileDoneMsg{err: fn()} }
}

// newProfileCmd is profileCmd for a call that makes a profile, whose rules are
// opened next.
func newProfileCmd(fn func() (app.ProfileSummary, error)) tea.Cmd {
	return func() tea.Msg {
		p, err := fn()
		return profileDoneMsg{err: err, made: p}
	}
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

// subEditAppliedMsg carries the outcome of a subscription edit. moved is that its
// address changed, so the servers in the list are the old address's.
type subEditAppliedMsg struct {
	moved bool
	sub   app.SubscriptionSummary
	err   error
}

// applySubEditCmd commits the subscription editor's form off the update loop.
func (m Model) applySubEditCmd(in app.EditSubscriptionInput) tea.Cmd {
	svc := m.svc
	ref := m.editID
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		sub, err := svc.EditSubscription(ref, in)
		return subEditAppliedMsg{sub: sub, err: err, moved: in.URL != nil}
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
// settings that took, and the one that was refused and why.
type settingsSavedMsg struct {
	saved [][2]string
	name  string
	err   error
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
		for i, e := range edits {
			if err := svc.SetConfig(e[0], e[1]); err != nil {
				return settingsSavedMsg{saved: edits[:i], name: e[0], err: err}
			}
		}
		return settingsSavedMsg{saved: edits}
	}
}

// refreshedMsg reports that a subscription refresh finished: what it changed, or
// why it could not. all marks a refresh of every subscription, whose outcomes
// come back one apiece.
//
// auto is a fetch whose time had come rather than one that was asked for.
type refreshedMsg struct {
	auto     bool
	name     string
	res      *app.RefreshResult
	all      bool
	outcomes []app.RefreshOutcome
	err      error
}

// refreshCmd re-fetches one subscription off the update loop. name is what the
// result is reported under.
func (m Model) refreshCmd(ref, name string) tea.Cmd {
	svc := m.svc
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), subscriptionTimeout)
		defer cancel()
		res, err := svc.RefreshSubscription(ctx, ref)
		return refreshedMsg{name: name, res: res, err: err}
	}
}

// refreshAllCmd re-fetches every subscription off the update loop. It has no
// deadline of its own: how long it takes depends on how many there are, and each
// fetch carries the app's.
func (m Model) refreshAllCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		outcomes, err := svc.RefreshAll(context.Background())
		return refreshedMsg{all: true, outcomes: outcomes, err: err}
	}
}

// routingSetMsg carries the outcome of storing the routing mode.
type routingSetMsg struct{ err error }

// setRoutingCmd persists the routing mode off the update loop.
func (m Model) setRoutingCmd(mode string) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg { return routingSetMsg{err: svc.SetRoutingMode(mode)} }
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
	// Check asks for one page through the session's server (app.Running.Check).
	// It takes as long as the server does, up to its own limit.
	Check(ctx context.Context) app.CheckResult
	Stop()
}

// statsMsg carries a traffic sample back into Update.
type statsMsg struct {
	id       string // the session it is about
	up, down int64
	ok       bool
}

// statsCmd reads the current traffic totals off the update loop.
func (m Model) statsCmd() tea.Cmd {
	c := m.conn
	if c == nil {
		return nil
	}
	id := m.connMeta.ID
	return func() tea.Msg {
		up, down, ok := c.Stats()
		return statsMsg{id: id, up: up, down: down, ok: ok}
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
	// Shell is the commands that point a terminal's shell at the session, in the
	// language of the reader's own shell; "" when there is no address to point at.
	Shell string
	// BusyPort is the port the proxy usually listens on when another program held
	// it this time; 0 otherwise.
	BusyPort int
}

// ConnEvent is one thing the session reported: a log line, the core's exit, or
// another process asking for the session to end.
type ConnEvent struct {
	Log  string
	Exit bool
	Err  string
	// Wanted marks an exit that followed a stop, which is not a failure.
	Wanted bool
	// StopAsked is a request through the session's mailbox: `noctis stop`, or
	// another interface's Tunnels screen. The owner does the stopping (§3.4),
	// and here the owner is the model.
	StopAsked bool
}

type connectedMsg struct{ conn Conn }
type connectFailedMsg struct{ err error }

// cancelledMsg says a session that came up after its start was cancelled has
// been stopped again.
type cancelledMsg struct{}
type eventMsg struct{ ev ConnEvent }
type streamClosedMsg struct{}

// connectCmd starts a session off the update loop. ctx covers the start alone —
// the version probes and the wait for the listeners — so cancelling it abandons a
// connection that has not come up and touches nothing once it has.
//
// A server that connected becomes the stored pick, so the next start opens on it
// and `noctis up` with no name means the same server.
func (m Model) connectCmd(ctx context.Context, ref string) tea.Cmd {
	svc := m.svc
	mode := m.mode
	routing := m.effectiveRouting()
	if svc == nil || ref == "" {
		return nil
	}
	return func() tea.Msg {
		c, err := svc.Connect(ctx, ref, mode, routing)
		if err != nil {
			return connectFailedMsg{err}
		}
		_, _ = svc.SelectServer(ref)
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

// stopDoneMsg carries the outcome of a stop request: err when it could not be
// made, pending when the owner agreed and has not finished, or did not answer.
type stopDoneMsg struct {
	name    string
	pending bool
	err     error
}

// stopCmd asks a session's owner to stop, off the update loop, then the model
// reloads to reflect whether it went. The owner does the stopping; this only
// asks (§3.4).
func (m Model) stopCmd(id, name string) tea.Cmd {
	svc := m.svc
	if svc == nil || id == "" {
		return nil
	}
	return func() tea.Msg {
		out, err := svc.StopSession(context.Background(), id, 0)
		return stopDoneMsg{name: name, err: err, pending: out != nil && out.Outcome != "stopped"}
	}
}

// reloadInterval is how often the interface re-reads the store and the session
// registry, so it stays a live view of what other processes do (§6: a snapshot
// at most ~1 Hz, and at least one every ten seconds for freshness).
const reloadInterval = 3 * time.Second

// reloadedMsg carries a fresh snapshot of everything the screens render.
type reloadedMsg struct {
	at       time.Time
	servers  []app.ServerSummary
	subs     []app.SubscriptionSummary
	profiles []app.ProfileSummary
	config   []app.ConfigEntry
	sessions []Session
	// routing is the stored routing mode, as of the model's routingGen-th write.
	routing    string
	routingGen int
}

// tickMsg fires the periodic reload. It carries the time it fired, which is what
// every "12 min" on the screen is counted to: the model reads no clock while it
// draws, so a frame stays a function of what it was given.
type tickMsg struct{ at time.Time }

// reloadCmd re-reads the store and the registry off the update loop. A read that
// fails leaves that slice empty rather than tearing down the view.
func (m Model) reloadCmd() tea.Cmd {
	svc, gen := m.svc, m.routingGen
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		msg := reloadedMsg{at: clock(), routingGen: gen}
		msg.routing, _ = svc.RoutingMode()
		msg.servers, _ = svc.ListServers()
		msg.subs, _ = svc.ListSubscriptions()
		msg.profiles, _ = svc.ListProfiles()
		msg.config, _ = svc.EffectiveConfig()
		if listing, err := svc.Status(); err == nil && listing != nil {
			for _, e := range listing.Entries {
				msg.sessions = append(msg.sessions, Session{
					ID: e.Record.SessionID, Server: e.Record.Server, Surface: e.Record.Surface,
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
	return tea.Tick(reloadInterval, func(at time.Time) tea.Msg { return tickMsg{at: at} })
}

// clock is the time the interface stamps its own events with; a seam for tests.
var clock = time.Now

// themeProbeBudget is how long the `auto` theme waits for the terminal to say
// what its background is. A terminal that does not answer is common — a
// multiplexer, an old emulator, a pipe-like pty — and the interface must not
// wait on it, so the budget closes the question and the fallback theme takes
// over (§5.10).
const themeProbeBudget = 250 * time.Millisecond

// themeProbeTimeoutMsg ends the background probe, answered or not.
type themeProbeTimeoutMsg struct{}

// themeProbeCmd closes the probe once the budget is spent.
func themeProbeCmd() tea.Cmd {
	return tea.Tick(themeProbeBudget, func(time.Time) tea.Msg { return themeProbeTimeoutMsg{} })
}

// addDoneMsg carries the outcome of an add and the refreshed list. refused is
// the first entry that was turned away and skipped how many were, so the field
// that stays open can say what to fix and a partial add can say what it left out.
// sub and subID name the subscription when one was added; first is the id of the
// first new server, which is where the cursor goes.
type addDoneMsg struct {
	servers []app.ServerSummary
	subs    []app.SubscriptionSummary
	added   int
	skipped int
	first   string
	sub     string
	subID   string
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
	tokens := splitLinks(value)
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
		subs, _ := svc.ListSubscriptions()
		msg := addDoneMsg{servers: servers, subs: subs, added: res.Added(), refused: firstRefused(res)}
		msg.skipped = len(res.Entries) - msg.added
		for _, e := range res.Entries {
			if e.Outcome == app.AddedNew {
				msg.first = e.ID
				break
			}
		}
		return msg
	}
}

// splitLinks takes the field apart into links. A link ends in the server's name,
// and plenty of panels write the name as it is, spaces and all: a word that does
// not start a link of its own belongs to the name before it.
func splitLinks(value string) []string {
	var out []string
	for _, word := range strings.Fields(value) {
		if last := len(out) - 1; last >= 0 && !strings.Contains(word, "://") && strings.Contains(out[last], "#") {
			out[last] += " " + word
			continue
		}
		out = append(out, word)
	}
	return out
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
		subs, _ := svc.ListSubscriptions()
		return addDoneMsg{servers: servers, subs: subs, added: res.Added, sub: res.Subscription, subID: res.ID}
	}
}

// subscriptionTimeout bounds one subscription fetch started from the
// interface, so a panel that never answers does not hold the overlay forever.
const subscriptionTimeout = 30 * time.Second

// removeSubDoneMsg carries the outcome of removing a subscription.
type removeSubDoneMsg struct {
	res     app.RemoveSubscriptionResult
	servers []app.ServerSummary
	subs    []app.SubscriptionSummary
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
		subs, _ := svc.ListSubscriptions()
		return removeSubDoneMsg{res: res, servers: servers, subs: subs}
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

// pingDoneMsg carries a ping run's results back into Update. refs is what was
// asked for, so a run that failed as a whole still ends the progress it started.
// race marks a run that looks for the fastest server.
//
// A long run says what it has as it goes: part marks a message that is not the
// last, run is what the next one comes from, and sent says that the last connect
// has gone out. auto is a run nobody asked for.
type pingDoneMsg struct {
	refs    []string
	results []app.PingResult
	race    bool
	auto    bool
	part    bool
	sent    bool
	run     *pingRun
	err     error
}

// pingRun is a run under way. Its answers are gathered for a moment before they
// are shown: three hundred of them are not three hundred frames.
type pingRun struct {
	msg    pingDoneMsg // what every message of the run carries
	events chan pingEvent
	err    error // set before events closes
}

func newPingRun(refs []string, race, auto bool) *pingRun {
	return &pingRun{msg: pingDoneMsg{refs: refs, race: race, auto: auto}, events: make(chan pingEvent, len(refs)+1)}
}

type pingEvent struct {
	res  app.PingResult
	sent bool
}

const pingGather = 50 * time.Millisecond

// next waits for something to show and takes what comes with it.
func (r *pingRun) next() tea.Msg {
	out := r.msg
	out.run, out.part = r, true
	take := func(e pingEvent, ok bool) bool {
		switch {
		case !ok:
			out.part, out.err = false, r.err
		case e.sent:
			out.sent = true
		default:
			out.results = append(out.results, e.res)
		}
		return ok
	}
	e, ok := <-r.events
	if !take(e, ok) {
		return out
	}
	enough := time.NewTimer(pingGather)
	defer enough.Stop()
	for {
		select {
		case e, ok := <-r.events:
			if !take(e, ok) {
				return out
			}
		case <-enough.C:
			return out
		}
	}
}

// pingCmd runs a ping off the update loop and returns its results as messages.
// A cancelled program abandons it; the results simply never arrive.
func (m Model) pingCmd(run *pingRun) tea.Cmd {
	svc := m.svc
	refs := run.msg.refs
	if svc == nil || len(refs) == 0 {
		return nil
	}
	return func() tea.Msg {
		go func() {
			run.err = svc.PingEach(context.Background(), refs,
				func(r app.PingResult) { run.events <- pingEvent{res: r} }, func() { run.events <- pingEvent{sent: true} })
			close(run.events)
		}()
		return run.next()
	}
}

// tunSupportMsg says whether the whole-machine reach can run now, and why not.
type tunSupportMsg struct {
	ok     bool
	reason string
}

// tunSupportCmd asks again whether the whole-machine reach can run. The picker
// asks each time it opens: the component it needs is installed from another
// terminal, and a reader who has just done so should not have to restart.
func (m Model) tunSupportCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ok, reason := svc.TUNSupported()
		return tunSupportMsg{ok: ok, reason: reason}
	}
}
