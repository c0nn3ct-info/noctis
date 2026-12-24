package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	xterm "github.com/charmbracelet/x/term"

	"noctis/internal/app"
	"noctis/internal/observe"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

// The linear manager (§5.13): `noctis ui --plain` is not the terminal interface
// drawn without colour — it is a different program over the same application
// service. Numbered actions, labels, line input, an explicit confirmation and a
// printed result; no alternate screen, no raw mode, no cursor addressing, and
// nothing written to the terminal that is not text and a newline.
//
// It exists for the places the spatial interface cannot go: a screen reader, a
// dumb terminal, a serial console, a CI shell someone is driving by hand. Those
// are not degraded terminals to be given a thinner version of the same frame;
// they are terminals where a frame is the wrong idea, and a transcript is the
// right one.
//
// Two rules shape it. Nothing is printed while an answer is being waited for —
// a background result appears after the current reply, never in the middle of
// it. And a non-terminal stdin never waits: a script that reaches here is told
// what it needed to pass instead of hanging on a prompt nobody will answer.

// plainUI is one run of the linear manager. done is set when input ends or the
// reader asks to leave: every loop checks it rather than threading a sentinel
// error through twenty call sites, so a closed pipe unwinds the same way a
// typed "q" does.
type plainUI struct {
	e    *env
	a    *app.App
	in   *bufio.Reader
	out  io.Writer
	done bool
	// eof is the input having ended: there is nobody left to ask, so a
	// question that guards a way out cannot be put.
	eof bool
}

// runPlain is the manager's loop. It returns when the reader asks to leave.
func runPlain(e *env, a *app.App) error {
	p := &plainUI{e: e, a: a, in: bufio.NewReader(plainStdin), out: e.out}
	p.line(e.cat.T("plain.welcome", "version", app.Version))
	for !p.done {
		p.blank()
		p.line(e.cat.T("plain.menu.title"))
		choice, ok := p.menu([]string{
			e.cat.T("plain.menu.servers"),
			e.cat.T("plain.menu.routes"),
			e.cat.T("plain.menu.session"),
			e.cat.T("plain.menu.recover"),
			e.cat.T("plain.menu.subs"),
		})
		if !ok {
			return nil
		}
		switch choice {
		case 1:
			p.step(p.servers)
		case 2:
			p.step(p.routes)
		case 3:
			p.step(p.session)
		case 4:
			p.step(p.recover)
		case 5:
			p.step(p.subscriptions)
		}
	}
	return nil
}

// step runs one screen and prints a refusal where the reader is looking. A
// linear manager that exited on every error would be a worse CLI: the store
// said no, and the menu is still there.
func (p *plainUI) step(fn func() error) {
	if err := fn(); err != nil {
		p.line(p.e.cat.T("plain.error", "error", err.Error()))
	}
}

// plainStdin is the manager's input, a seam for tests.
var plainStdin io.Reader = stdin

// stdinIsTTY reports whether input is a terminal. A seam for tests; a
// non-terminal stdin means nothing may wait for an answer (§5.13).
var stdinIsTTY = func() bool { return xterm.IsTerminal(os.Stdin.Fd()) }

// line prints one line of text. Every line carries something from outside — a
// server's name, a panel's error — and line mode promises no control sequence
// whatever the data holds (§5.12, §5.13), so the line goes through the
// sanitiser. Nothing of the manager's own is lost: it draws no styles.
func (p *plainUI) line(s string) { fmt.Fprintln(p.out, present.Line(s)) }

// blank prints a separating empty line.
func (p *plainUI) blank() { fmt.Fprintln(p.out) }

// ask prints a prompt and reads one line. An end of input ends the program: a
// closed pipe is not an empty answer to be retried forever.
func (p *plainUI) ask(prompt string) string {
	if p.done {
		return ""
	}
	fmt.Fprint(p.out, present.Line(prompt)+" ")
	text, err := p.in.ReadString('\n')
	if err != nil && text == "" {
		p.done, p.eof = true, true
		return ""
	}
	return strings.TrimSpace(text)
}

// menu prints numbered items and reads a choice. An empty line goes back, and
// the last level's back is the way out. The returned index is one-based, to
// match what was printed.
func (p *plainUI) menu(items []string) (int, bool) {
	for i, item := range items {
		p.line("  " + strconv.Itoa(i+1) + ") " + item)
	}
	p.line("  " + p.e.cat.T("plain.menu.back"))
	answer := p.ask(p.e.cat.T("plain.prompt.choice"))
	if answer == "" || answer == "q" {
		p.done = p.done || answer == "q"
		return 0, false
	}
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(items) {
		p.line(p.e.cat.T("plain.badChoice"))
		return 0, true // stay in the menu rather than dropping a level
	}
	return n, true
}

// confirm asks a yes/no question. Anything but an explicit yes is a no, which is
// the safe answer for every question this manager asks (§5.8).
func (p *plainUI) confirm(question string) bool {
	answer := strings.ToLower(p.ask(question + " " + p.e.cat.T("plain.prompt.yesNo")))
	return answer == "y" || answer == "yes"
}

// pick lists numbered rows and reads one. It returns the index into rows, or
// false when the reader went back.
func (p *plainUI) pick(title string, rows []string) (int, bool) {
	if len(rows) == 0 {
		p.line(p.e.cat.T("plain.nothingHere"))
		return 0, false
	}
	p.blank()
	p.line(title)
	for i, r := range rows {
		p.line("  " + strconv.Itoa(i+1) + ") " + r)
	}
	p.line("  " + p.e.cat.T("plain.menu.back"))
	answer := p.ask(p.e.cat.T("plain.prompt.choice"))
	if answer == "" || answer == "q" {
		p.done = p.done || answer == "q"
		return 0, false
	}
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(rows) {
		p.line(p.e.cat.T("plain.badChoice"))
		return 0, false
	}
	return n - 1, true
}

// servers is the library: list, connect, add, edit, remove.
func (p *plainUI) servers() error {
	for !p.done {
		list, err := p.a.ListServers()
		if err != nil {
			return err
		}
		p.blank()
		p.line(p.e.cat.T("plain.servers.title", "n", len(list)))
		for i, s := range list {
			p.line("  " + strconv.Itoa(i+1) + ") " + plainServerLine(s))
		}
		p.blank()
		choice, ok := p.menu([]string{
			p.e.cat.T("plain.servers.connect"),
			p.e.cat.T("plain.servers.add"),
			p.e.cat.T("plain.servers.edit"),
			p.e.cat.T("plain.servers.remove"),
		})
		if !ok {
			return nil
		}
		switch choice {
		case 1:
			p.step(func() error { return p.connect(list) })
		case 2:
			p.step(p.addServer)
		case 3:
			p.step(func() error { return p.editServer(list) })
		case 4:
			p.step(func() error { return p.removeServer(list) })
		}
	}
	return nil
}

// plainServerLine is one server as a line of text: what the table's columns say,
// in a sentence, because there are no columns here.
func plainServerLine(s app.ServerSummary) string {
	line := s.Name + " — " + s.Protocol + " " + s.Host + ":" + strconv.Itoa(s.Port)
	if len(s.Unsupported) > 0 {
		line += " (" + strings.Join(s.Unsupported, "; ") + ")"
	}
	return line
}

// connect starts a session in the foreground, the way `up` does: the manager
// owns it, and leaving it puts back whatever it changed.
func (p *plainUI) connect(list []app.ServerSummary) error {
	i, ok := p.pick(p.e.cat.T("plain.servers.pick"), plainServerRows(list))
	if !ok {
		return nil
	}
	mode := 0
	if p.confirm(p.e.cat.T("plain.connect.systemMode")) {
		mode = 2
	}
	p.line(p.e.cat.T("plain.connect.starting", "name", list[i].Name))
	r, err := p.a.Up(context.Background(), app.UpInput{Ref: list[i].ID, SystemMode: mode})
	if err != nil {
		return err
	}
	defer r.Stop(context.Background())
	// Plain mode offers 0 and 2 only today; should it ever reach mode 3, the
	// capture's upstream is still not printed as a proxy.
	if r.System == 3 {
		p.line("  " + p.e.cat.T("tui.status.captured"))
	} else {
		for _, ep := range r.Endpoints {
			for _, u := range endpointURLs(ep) {
				p.line("  " + u)
			}
		}
	}
	p.line(p.e.cat.T("plain.connect.running"))
	// The session runs until the reader ends it. Its output is not printed:
	// nothing may appear while an answer is being waited for (§5.13).
	var tun tunControl
	if r.System == 3 {
		tun = p.a
	}
	if p.waitSession(tun) {
		return nil // restored: the restore ended the session itself
	}
	p.line(p.e.cat.T("plain.connect.stopping"))
	return nil
}

// tunControl is what the manager answers a blocked capture through: the app's
// own mode-3 controls, the ones the TUI calls. TUNWatched is the session's
// watcher, which takes the session back to a restarted broker whatever the
// manager is doing; its state is what the manager reads when there is one.
type tunControl interface {
	TUNState() (privileged.TUNInfo, error)
	TUNWatched() (app.TUNWatch, bool)
	RetryTUN() error
	RestoreTUN() error
}

// tunPhase is the capture as the session's watcher last heard it, with why its
// last reconnect failed, or, without a watcher, as the broker says now.
func tunPhase(tun tunControl) (app.TUNWatch, error) {
	if w, ok := tun.TUNWatched(); ok {
		return w, nil
	}
	info, err := tun.TUNState()
	return app.TUNWatch{Info: info}, err
}

// waitSession holds a running session until the reader ends it, and reports
// whether a restore ended it first. A mode-3 session can be blocked under the
// reader without a word — the manager prints nothing while it waits — so its
// prompt offers a check, and the check is where a block is answered.
func (p *plainUI) waitSession(tun tunControl) bool {
	if tun == nil {
		p.ask(p.e.cat.T("plain.connect.stop"))
		return false
	}
	for !p.done {
		if p.tunCheck(tun) {
			return true
		}
		if p.done || strings.EqualFold(p.ask(p.e.cat.T("plain.tun.check")), "c") {
			continue
		}
		// Enter stops the session, and stopping a blocked one is a restore: it
		// is asked first, like every other way out of a block. With the input
		// gone there is nobody to ask, and the session ends as a closed pipe
		// ends the program.
		if p.eof {
			return false
		}
		if w, err := tunPhase(tun); err != nil || w.Info.Phase != privileged.PhaseBlocked {
			return false
		}
		if p.leaveBlocked(tun) {
			return true
		}
	}
	return false
}

// tunCheck reads the capture and, while it is blocked, offers Retry and Restore
// as numbered choices, the TUI's two buttons in the manager's form. Restore
// asks first, and its safe answer is the default; so does going back or q,
// since leaving a blocked session ends it, which is a restore. It reports
// whether a restore went through, which ends the session.
func (p *plainUI) tunCheck(tun tunControl) bool {
	for !p.done {
		w, err := tunPhase(tun)
		if err != nil {
			p.line(p.e.cat.T("plain.error", "error", err.Error()))
			return false
		}
		info, reconnErr := w.Info, w.Err
		switch info.Phase {
		case privileged.PhaseActive:
			// Up, with something the broker could not do and went on without;
			// line passes it through the sanitiser.
			if info.Warning != "" {
				p.line(p.e.cat.T("plain.tun.warning", "warning", info.Warning))
			}
		case privileged.PhaseRecovering:
			p.line(p.e.cat.T("tui.tun.recovering"))
		case privileged.PhaseOff:
			// Gone under the session, which this manager did not restore.
			p.line(p.e.cat.T("tui.tun.ended"))
		}
		// Why the session could not get back to a restarted broker, if it
		// tried and could not; line passes it through the sanitiser.
		if reconnErr != nil {
			p.line(p.e.cat.T("plain.tun.reconnectFailed", "error", reconnErr.Error()))
		}
		if info.Phase != privileged.PhaseBlocked {
			return false
		}
		p.blank()
		p.line(p.e.cat.T("tui.tun.blocked"))
		choice, ok := p.menu([]string{p.e.cat.T("tui.tun.retry"), p.e.cat.T("tui.tun.restore")})
		switch {
		case !ok && p.eof:
			return false // nobody left to ask
		case !ok:
			if p.leaveBlocked(tun) {
				return true
			}
		case choice == 1:
			p.tunFailed(tun.RetryTUN())
		case choice == 2:
			if p.restoreBlocked(tun) {
				return true
			}
		}
	}
	return false
}

// leaveBlocked is the reader asking to leave a blocked session: back, q, or
// Enter at the stop prompt. Leaving is a restore, so it is asked first. A no
// keeps the reader where they were, and so does a restore that does not go
// through; a q that was answered yes still leaves the manager after.
func (p *plainUI) leaveBlocked(tun tunControl) bool {
	quitting := p.done
	p.done = false
	if p.restoreBlocked(tun) {
		p.done = quitting
		return true
	}
	return false
}

// restoreBlocked asks the restore question and, on a yes, restores. It reports
// whether the restore went through, which ends the session.
func (p *plainUI) restoreBlocked(tun tunControl) bool {
	if !p.confirm(p.e.cat.T("tui.tun.restoreWarn")) {
		return false
	}
	if err := tun.RestoreTUN(); err != nil {
		p.tunFailed(err)
		return false
	}
	p.line(p.e.cat.T("tui.tun.restored"))
	return true
}

// tunFailed says why a retry or restore did not go through; a restore that kept
// the filter gets its own line first, naming the way to try again.
func (p *plainUI) tunFailed(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, privileged.ErrRestoreFailed) {
		p.line(p.e.cat.T("tui.tun.restoreFailed"))
	}
	p.line(p.e.cat.T("plain.error", "error", err.Error()))
}

func plainServerRows(list []app.ServerSummary) []string {
	rows := make([]string, 0, len(list))
	for _, s := range list {
		rows = append(rows, plainServerLine(s))
	}
	return rows
}

// addServer takes a share link, which is the one import a keyboard can give.
func (p *plainUI) addServer() error {
	uri := p.ask(p.e.cat.T("plain.servers.link"))
	if uri == "" {
		return nil
	}
	res, err := p.a.AddServers([]string{uri})
	if err != nil {
		return err
	}
	for _, entry := range res.Entries {
		switch entry.Outcome {
		case app.AddedNew:
			p.line(p.e.cat.T("plain.servers.added", "name", entry.Name))
		case app.AddedDuplicate:
			p.line(p.e.cat.T("plain.servers.duplicate", "name", entry.Name))
		default:
			p.line(p.e.cat.T("plain.servers.rejected", "error", entry.Error+entry.Hint))
		}
	}
	return nil
}

// editServer walks the editable fields one at a time. An empty answer keeps the
// value, which is what makes a linear form bearable: the reader answers only
// what they came to change.
func (p *plainUI) editServer(list []app.ServerSummary) error {
	i, ok := p.pick(p.e.cat.T("plain.servers.pick"), plainServerRows(list))
	if !ok {
		return nil
	}
	full, err := p.a.ResolveServer(list[i].ID)
	if err != nil {
		return err
	}
	var in app.EditServerInput
	in.Name = p.askKeep(p.e.cat.T("plain.edit.name"), full.Name)
	in.Host = p.askKeep(p.e.cat.T("plain.edit.address"), full.Host)
	if v := p.askKeep(p.e.cat.T("plain.edit.port"), strconv.Itoa(full.Port)); v != nil {
		n, err := strconv.Atoi(*v)
		if err != nil {
			return fmt.Errorf("%w: %s", app.ErrBadPort, *v)
		}
		in.Port = &n
	}
	// The credential is asked for only where the protocol has one, and never
	// echoed back as a default: a value shown to be kept is a value on screen.
	switch {
	case full.UUID != "":
		in.UUID = p.askSecret(p.e.cat.T("plain.edit.uuid"))
	case full.Password != "":
		in.Password = p.askSecret(p.e.cat.T("plain.edit.password"))
	}
	if p.done {
		return nil // the input ended part-way through: nothing is applied
	}
	res, err := p.a.EditServer(list[i].ID, in)
	if err != nil {
		return err
	}
	p.line(p.e.cat.T("plain.edit.saved", "name", res.Server.Name))
	if res.LinkDropped {
		p.line("  " + p.e.cat.T("tui.flash.edited.link"))
	}
	if res.Detached {
		p.line("  " + p.e.cat.T("tui.flash.edited.detached"))
	}
	return nil
}

// askKeep asks for a value, showing the current one; an empty answer keeps it
// and returns nil, so the caller can tell "unchanged" from "cleared".
func (p *plainUI) askKeep(label, current string) *string {
	answer := p.ask(p.e.cat.T("plain.prompt.keep", "label", label, "value", current))
	if answer == "" {
		return nil
	}
	return &answer
}

// askSecret asks for a credential without showing the one it replaces.
func (p *plainUI) askSecret(label string) *string {
	answer := p.ask(p.e.cat.T("plain.prompt.secret", "label", label))
	if answer == "" {
		return nil
	}
	return &answer
}

// removeServer asks first, and says the removal can be taken back.
func (p *plainUI) removeServer(list []app.ServerSummary) error {
	i, ok := p.pick(p.e.cat.T("plain.servers.pick"), plainServerRows(list))
	if !ok {
		return nil
	}
	if !p.confirm(p.e.cat.T("tui.confirm.remove", "name", list[i].Name)) {
		return nil
	}
	if _, err := p.a.RemoveServers([]string{list[i].ID}); err != nil {
		return err
	}
	p.line(p.e.cat.N("tui.flash.removed", 1))
	if p.confirm(p.e.cat.T("plain.servers.undo")) {
		n, err := p.a.UndoRemove()
		if err != nil {
			return err
		}
		p.line(p.e.cat.N("tui.flash.undone", n))
	}
	return nil
}

// subscriptions lists the subscriptions and adds, refreshes and removes them.
// It is fifth on the main menu, after the entries a script may already answer
// by number.
func (p *plainUI) subscriptions() error {
	for !p.done {
		list, err := p.a.ListSubscriptions()
		if err != nil {
			return err
		}
		p.blank()
		p.line(p.e.cat.T("plain.subs.title", "n", len(list)))
		rows := plainSubRows(p.e, list)
		for i, r := range rows {
			p.line("  " + strconv.Itoa(i+1) + ") " + r)
		}
		p.blank()
		choice, ok := p.menu([]string{
			p.e.cat.T("plain.subs.add"),
			p.e.cat.T("plain.subs.refresh"),
			p.e.cat.T("plain.subs.remove"),
		})
		if !ok {
			return nil
		}
		switch choice {
		case 1:
			p.step(p.addSubscription)
		case 2:
			p.step(p.refreshSubscriptions)
		case 3:
			p.step(func() error { return p.removeSubscription(list, rows) })
		}
	}
	return nil
}

// plainSubRows is each subscription as a line: its name, how many servers it
// holds, and how its last fetch went.
func plainSubRows(e *env, list []app.SubscriptionSummary) []string {
	rows := make([]string, 0, len(list))
	for _, s := range list {
		row := s.Name + " — " + e.cat.N("subs.list.servers", s.Servers)
		if s.LastError != nil {
			row += " (" + s.LastError.Message + ")"
		}
		rows = append(rows, row)
	}
	return rows
}

// addSubscription takes a URL and fetches it once; nothing is stored unless
// the panel answers.
func (p *plainUI) addSubscription() error {
	u := p.ask(p.e.cat.T("plain.subs.url"))
	if u == "" {
		return nil
	}
	p.line(p.e.cat.T("tui.add.fetching"))
	res, err := p.a.AddSubscription(context.Background(), app.AddSubscriptionInput{URL: u})
	if err != nil {
		return err
	}
	p.line(p.e.cat.N("tui.flash.subAdded", res.Added, "name", res.Subscription))
	return nil
}

// refreshSubscriptions fetches every subscription and says what each changed.
// A panel that is down is that subscription's line, not the end of the menu.
func (p *plainUI) refreshSubscriptions() error {
	outcomes, err := p.a.RefreshAll(context.Background())
	if err != nil {
		return err
	}
	if len(outcomes) == 0 {
		p.line(p.e.cat.T("plain.nothingHere"))
	}
	for _, o := range outcomes {
		r := o.Result
		switch {
		case r == nil:
			p.line(p.e.cat.T("plain.error", "error", o.Subscription+": "+o.Error))
		case r.Changed():
			p.line(p.e.cat.T("subs.refresh.changes", "name", r.Subscription,
				"added", r.Added, "updated", r.Updated, "removed", r.Removed, "servers", r.Added+r.Updated+r.Kept))
		default:
			p.line(p.e.cat.T("subs.refresh.noChanges", "name", r.Subscription, "servers", r.Added+r.Updated+r.Kept))
		}
	}
	return nil
}

// removeSubscription asks first, and says how many servers go with it.
func (p *plainUI) removeSubscription(list []app.SubscriptionSummary, rows []string) error {
	i, ok := p.pick(p.e.cat.T("plain.subs.pick"), rows)
	if !ok {
		return nil
	}
	if !p.confirm(p.e.cat.N("tui.confirm.sub", list[i].Servers, "name", list[i].Name)) {
		return nil
	}
	res, err := p.a.RemoveSubscriptions([]string{list[i].ID})
	if err != nil {
		return err
	}
	p.line(p.e.cat.N("tui.flash.subRemoved", res.Servers, "name", list[i].Name))
	return nil
}

// routes is the routing mode and the profiles.
func (p *plainUI) routes() error {
	for !p.done {
		profiles, err := p.a.ListProfiles()
		if err != nil {
			return err
		}
		p.blank()
		p.line(p.e.cat.T("plain.routes.title"))
		for i, pr := range profiles {
			mark := " "
			if pr.Active {
				mark = "*"
			}
			p.line("  " + strconv.Itoa(i+1) + ") " + mark + " " + pr.Name + " — " + pr.Source + ", " + p.e.cat.N("profiles.rules", pr.Rules))
		}
		p.blank()
		choice, ok := p.menu([]string{
			p.e.cat.T("plain.routes.use"),
			p.e.cat.T("plain.routes.mode"),
		})
		if !ok {
			return nil
		}
		switch choice {
		case 1:
			rows := make([]string, 0, len(profiles))
			for _, pr := range profiles {
				rows = append(rows, pr.Name)
			}
			i, picked := p.pick(p.e.cat.T("plain.routes.pick"), rows)
			if !picked {
				continue
			}
			p.step(func() error {
				if _, err := p.a.SelectProfile(profiles[i].ID); err != nil {
					return err
				}
				p.line(p.e.cat.T("plain.routes.using", "name", profiles[i].Name))
				return nil
			})
		case 2:
			modes := []string{"global", "rules", "direct"}
			i, picked := p.pick(p.e.cat.T("plain.routes.pickMode"), modes)
			if !picked {
				continue
			}
			if modes[i] == "rules" && !slices.ContainsFunc(profiles, func(pr app.ProfileSummary) bool { return pr.Active }) {
				p.line(p.e.cat.T("plain.routes.noProfile"))
				continue
			}
			p.step(func() error {
				if err := p.a.SetRoutingMode(modes[i]); err != nil {
					return err
				}
				p.line(p.e.cat.T("tui.routing.current", "mode", modes[i]))
				return nil
			})
		}
	}
	return nil
}

// session is what is running and how to stop it.
func (p *plainUI) session() error {
	listing, err := p.a.Status()
	if err != nil {
		return err
	}
	p.blank()
	if listing == nil || len(listing.Entries) == 0 {
		p.line(p.e.cat.T("tui.empty.tunnels"))
		p.line("  " + p.e.cat.T("tui.empty.tunnels.why"))
		return nil
	}
	rows := make([]string, 0, len(listing.Entries))
	for _, en := range listing.Entries {
		state := en.Record.Lifecycle
		if !en.Alive {
			state = p.e.cat.T("status.stale")
		}
		surface := en.Record.Surface
		if surface == observe.SurfaceBrowser {
			surface = p.e.cat.T("session.surface.browser")
		}
		rows = append(rows, short(en.Record.SessionID)+" — "+surface+", "+state)
	}
	i, ok := p.pick(p.e.cat.T("plain.session.pick"), rows)
	if !ok {
		return nil
	}
	id := listing.Entries[i].Record.SessionID
	if listing.Entries[i].Record.Surface == observe.SurfaceBrowser {
		// No stop mailbox to ask: the extension owns that core.
		p.line(p.e.cat.T("plain.session.browser", "id", short(id)))
		return nil
	}
	if !p.confirm(p.e.cat.T("plain.session.stop", "id", short(id))) {
		return nil
	}
	out, err := p.a.StopSession(context.Background(), id, 0)
	if err != nil {
		return err
	}
	p.line(p.e.cat.T("plain.session.stopped", "outcome", plainOutcome(out)))
	return nil
}

// plainOutcome names a stop's result without depending on its shape.
func plainOutcome(out *app.StopOutcome) string {
	if out == nil {
		return "unknown"
	}
	return out.Outcome
}

// recover puts back what a crashed owner left behind, after saying what it
// would do.
func (p *plainUI) recover() error {
	preview, err := p.a.Recover(context.Background(), "", true)
	if err != nil {
		return err
	}
	p.blank()
	if len(preview) == 0 {
		p.line(p.e.cat.T("plain.recover.nothing"))
		return nil
	}
	p.line(p.e.cat.T("plain.recover.found", "n", len(preview)))
	for _, s := range preview {
		line := "  " + short(s.SessionID) + " — " + s.Outcome
		if s.Reason != "" {
			line += " (" + s.Reason + ")"
		}
		p.line(line)
	}
	if !p.confirm(p.e.cat.T("plain.recover.apply")) {
		return nil
	}
	done, err := p.a.Recover(context.Background(), "", false)
	if err != nil {
		return err
	}
	p.line(p.e.cat.T("plain.recover.done", "n", len(done)))
	return nil
}
