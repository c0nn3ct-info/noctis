package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"noctis/internal/app"
	"noctis/internal/control"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/i18n"
	"noctis/internal/proxyenv"
	"noctis/internal/runtimefs"
	"noctis/internal/ui"
)

// appService adapts *app.App to ui.Service. Every method but Connect is the
// app's own; Connect starts a session with app.Up and wraps the running handle
// so the interface can stream and stop it without knowing the engine.
type appService struct{ *app.App }

// TUNSupported is the app's answer with the reason said to a reader of a screen.
// The app names the component, its socket and what it found there, which is what a
// diagnostic is read for; here the two reasons there usually are come down to what
// is missing and the command that puts it right.
func (s appService) TUNSupported() (bool, string) {
	ok, reason := s.App.TUNSupported()
	if ok || !app.ModeThreeSupported(runtime.GOOS) {
		return ok, reason
	}
	switch s.ServiceStatus().State {
	case app.ServiceAbsent:
		return false, i18n.Default.T("tui.reach.service.absent")
	case app.ServiceStopped:
		return false, i18n.Default.T("tui.reach.service.stopped")
	}
	return false, reason
}

// Connect starts a session for the server in the asked mode and wraps it. ctx
// covers the start: cancelling it before the core has answered abandons the
// session, and has no effect on one that is up.
func (s appService) Connect(ctx context.Context, ref string, mode int, routing string) (ui.Conn, error) {
	r, err := s.App.Up(ctx, app.UpInput{Ref: ref, SystemMode: mode, Mode: domain.RoutingMode(routing)})
	if err != nil {
		return nil, err
	}
	addr, secret := r.ClashAPI()
	return &runningConn{r: r, mode: mode, clashAddr: addr, clashSecret: secret}, nil
}

// RoutingMode is the stored routing mode, read afresh: choosing a profile changes
// it, and so can another process.
func (s appService) RoutingMode() (string, error) {
	st, err := s.App.Store.Read()
	if err != nil {
		return "", err
	}
	return string(st.Routing.Mode), nil
}

func (s appService) SetConfig(name, value string) error {
	_, err := s.App.SetConfig(name, value)
	return err
}

func (s appService) ServerURI(ref string) (string, error) {
	srv, err := s.App.ResolveServer(ref)
	if err != nil {
		return "", err
	}
	return srv.Raw, nil
}

// The routing-profile lifecycle, narrowed to the interface's error-only shape:
// the TUI re-reads the list to show the outcome, so it needs only whether the
// call failed. ShowProfile is the exception — the detail panel renders it.
func (s appService) ShowProfile(ref string) (app.ProfileDetail, error) {
	return s.App.ShowProfile(ref)
}

func (s appService) SelectProfile(ref string) error {
	_, err := s.App.SelectProfile(ref)
	return err
}

// RenameProfile is an edit of exactly one field, which is what the interface's
// single-field overlay offers.
func (s appService) RenameProfile(ref, name string) error {
	_, err := s.App.EditProfile(ref, app.EditProfileInput{Name: &name})
	return err
}

func (s appService) RemoveProfiles(refs []string) error {
	_, err := s.App.RemoveProfiles(refs)
	return err
}

// ServerDetail and EditServer are the app's own, unchanged: the interface's
// editor is the same call a CLI edit would make.
func (s appService) ServerDetail(ref string) (*domain.Server, error) { return s.App.ResolveServer(ref) }

func (s appService) EditServer(ref string, in app.EditServerInput) (app.EditResult, error) {
	return s.App.EditServer(ref, in)
}

// SubscriptionDetail and EditSubscription are the app's own: the interface's
// subscription editor is the same call `noctis subs edit` would make.
func (s appService) SubscriptionDetail(ref string) (app.SubscriptionSummary, error) {
	return s.App.Subscription(ref)
}

func (s appService) EditSubscription(ref string, in app.EditSubscriptionInput) (app.SubscriptionSummary, error) {
	return s.App.EditSubscription(ref, in)
}

// ExportProfile and ImportProfile are the `noctis profiles export` and
// `import` commands without their flags: the interface always names a path, and
// never overwrites — a file the reader did not mean to replace is not something
// a keystroke should decide.
func (s appService) ExportProfile(ref, path string) (string, error) {
	return s.App.WriteProfile(ref, path, false)
}

func (s appService) ImportProfile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	res, err := s.App.ImportProfile(data, false)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", errors.New("nothing was imported")
	}
	return res.Kind, nil
}

// UndoRemove is the app's own one-step undo, unchanged.
func (s appService) UndoRemove() (int, error) { return s.App.UndoRemove() }

// ExportLog writes the session log where the reader asked. A bare name lands in
// the working directory, which is where a terminal's reader expects a file they
// just named to be; the absolute path is returned so the interface can say
// where it went. The file is written owner-only (0600; a protected DACL on
// Windows): a core's log carries endpoints and can carry more.
func (s appService) ExportLog(path string, lines []string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("no path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, ln := range lines {
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	if err := runtimefs.WriteAtomic(abs, []byte(b.String()), runtimefs.FilePerm); err != nil {
		return "", err
	}
	return abs, nil
}

// runningConn presents an *app.Running as a ui.Conn: its metadata, a blocking
// read of the next event mapped to the interface's small event type, and a stop.
type runningConn struct {
	r           *app.Running
	mode        int
	clashAddr   string
	clashSecret string
	mailboxDone bool // the mailbox closed; Next has only the events to wait for
	stop        sync.Once
}

func (c *runningConn) Meta() ui.ConnMeta {
	// Mode 3 publishes no listener for apps; the TUI says the machine is
	// captured where the address would be.
	eps := make([]string, 0, len(c.r.Endpoints))
	if c.r.System != 3 {
		for _, ep := range c.r.Endpoints {
			eps = append(eps, endpointURLs(ep)...)
		}
	}
	return ui.ConnMeta{
		Server: c.r.Server, Core: string(c.r.Core), Version: c.r.Version,
		ID: c.r.ID, Endpoints: eps, Mode: c.mode, Shell: shellSetup(c.r), BusyPort: c.r.BusyPort,
	}
}

// shellSetup is what `noctis env` prints for the session, in the language of the
// shell the reader uses, or "" when the session has no address to point one at.
func shellSetup(r *app.Running) string {
	if r.System == 3 {
		return ""
	}
	shell := defaultEnvShell(runtime.GOOS)
	switch own := os.Getenv("SHELL"); {
	case filepath.Base(own) == "fish":
		shell = "fish"
	case own != "":
		shell = "sh" // a Unix shell on Windows sets it too
	}
	script, err := proxyenv.Script(shell, app.SessionEndpoints(r.Endpoints), false, runtime.GOOS)
	if err != nil {
		return ""
	}
	return script
}

// Check asks the session whether its server answers.
func (c *runningConn) Check(ctx context.Context) app.CheckResult { return c.r.Check(ctx) }

// Next is the next thing the session has to say: a line, its exit, or a stop
// another process asked for through the mailbox (§3.4), which only the owner can
// act on.
func (c *runningConn) Next() (ui.ConnEvent, bool) {
	select {
	case ev, ok := <-c.r.Events:
		if !ok {
			return ui.ConnEvent{}, false
		}
		switch ev.Kind {
		case engine.EventLog:
			return ui.ConnEvent{Log: ev.Line}, true
		case engine.EventExit:
			return ui.ConnEvent{Exit: true, Err: errString(ev.Err), Wanted: ev.Wanted}, true
		}
		return ui.ConnEvent{}, true // nothing to show: keep reading
	case _, ok := <-c.stopRequests():
		if !ok {
			c.mailboxDone = true
			return ui.ConnEvent{}, true
		}
		return ui.ConnEvent{StopAsked: true}, true
	}
}

// stopRequests is the mailbox, or a channel that never answers once it has closed.
func (c *runningConn) stopRequests() <-chan control.Request {
	if c.mailboxDone {
		return nil
	}
	return c.r.StopRequests
}

// Stats reads the core's cumulative bytes from its clash stats controller. A
// core without one (xray) or an unreadable controller reports not-ok, and the
// traffic screen says so rather than showing a fake zero.
func (c *runningConn) Stats() (up, down int64, ok bool) {
	if c.clashAddr == "" {
		return 0, 0, false
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+c.clashAddr+"/connections", nil)
	if err != nil {
		return 0, 0, false
	}
	if c.clashSecret != "" {
		req.Header.Set("Authorization", "Bearer "+c.clashSecret)
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false
	}
	var body struct {
		DownloadTotal int64 `json:"downloadTotal"`
		UploadTotal   int64 `json:"uploadTotal"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, 0, false
	}
	return body.UploadTotal, body.DownloadTotal, true
}

// Stop ends the session and returns once the machine is back as it was. Leaving
// while a session is already going down asks twice; the second caller waits for
// the first.
func (c *runningConn) Stop() { c.stop.Do(func() { c.r.Stop(context.Background()) }) }
