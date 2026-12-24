package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/compile"
	"noctis/internal/control"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/i18n"
	"noctis/internal/service"
	"noctis/internal/testcore"
	"noctis/internal/ui"
)

// A mode-3 session's meta lists no endpoint for the TUI to show, even if the
// handle still carried one.
func TestRunningConnMetaInModeThree(t *testing.T) {
	r := &app.Running{ID: "sess-123456", Server: "US", Core: domain.Core("sing-box"), System: 3,
		Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}}
	meta := (&runningConn{r: r, mode: 3}).Meta()
	if len(meta.Endpoints) != 0 || meta.Mode != 3 {
		t.Errorf("mode-3 meta = %+v", meta)
	}
}

func TestRunningConnMetaAndNext(t *testing.T) {
	ch := make(chan engine.Event, 4)
	r := &app.Running{
		ID: "sess-123456", Server: "US", Core: domain.Core("sing-box"), Version: "1.13",
		Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 1080}},
		Events:    ch,
	}
	c := &runningConn{r: r, mode: 2}

	meta := c.Meta()
	if meta.Server != "US" || meta.Core != "sing-box" || meta.ID != "sess-123456" || meta.Mode != 2 {
		t.Errorf("meta = %+v", meta)
	}
	if len(meta.Endpoints) == 0 {
		t.Errorf("endpoints not mapped")
	}

	// A log event maps to a log; an exit maps to an exit; a ready is skipped.
	ch <- engine.Event{Kind: engine.EventLog, Line: "hello"}
	if ev, ok := c.Next(); !ok || ev.Log != "hello" || ev.Exit {
		t.Errorf("log event = %+v ok=%v", ev, ok)
	}
	ch <- engine.Event{Kind: engine.EventReady}
	if ev, ok := c.Next(); !ok || ev.Log != "" || ev.Exit {
		t.Errorf("ready event should be an empty pass-through: %+v", ev)
	}
	ch <- engine.Event{Kind: engine.EventExit, Err: nil}
	if ev, ok := c.Next(); !ok || !ev.Exit {
		t.Errorf("exit event = %+v ok=%v", ev, ok)
	}
	// A closed stream ends it.
	close(ch)
	if _, ok := c.Next(); ok {
		t.Errorf("closed stream should end")
	}
}

// `noctis stop` in another process asks through the session's mailbox, and only
// the owner can act on it: the interface hears of it the way it hears of a log
// line. A mailbox that closes first leaves the session's own events to come.
func TestRunningConnHearsAStopRequest(t *testing.T) {
	events, stops := make(chan engine.Event, 1), make(chan control.Request, 1)
	c := &runningConn{r: &app.Running{Events: events, StopRequests: stops}}
	stops <- control.Request{Type: "stop"}
	if ev, ok := c.Next(); !ok || !ev.StopAsked || ev.Exit {
		t.Errorf("stop request = %+v ok=%v", ev, ok)
	}
	close(stops)
	if ev, ok := c.Next(); !ok || ev != (ui.ConnEvent{}) {
		t.Errorf("a closed mailbox = %+v ok=%v", ev, ok)
	}
	events <- engine.Event{Kind: engine.EventExit, Err: errors.New("exit status 2"), Wanted: true}
	if ev, ok := c.Next(); !ok || !ev.Exit || !ev.Wanted || ev.Err != "exit status 2" {
		t.Errorf("exit after the mailbox = %+v ok=%v", ev, ok)
	}
}

// The routing mode is read from the store each time: choosing a profile changes
// it, and so does another process.
func TestAppServiceRoutingMode(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	if err := svc.SetRoutingMode("global"); err != nil {
		t.Fatalf("SetRoutingMode: %v", err)
	}
	if mode, err := svc.RoutingMode(); err != nil || mode != "global" {
		t.Errorf("RoutingMode = %q (%v)", mode, err)
	}
	if err := os.WriteFile(a.Store.Path(), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RoutingMode(); err == nil {
		t.Error("an unreadable store has a routing mode")
	}
}

// A terminal that does not answer about its background may still have said it in
// the environment.
func TestThemeFallback(t *testing.T) {
	for hint, want := range map[string]string{
		"": "", "15": "", "15;0": "dark", "0;15": "light", "0;7": "light", "0;default;15": "light", "12;8": "dark",
	} {
		if got := themeFallback(hint); got != want {
			t.Errorf("COLORFGBG=%q gives %q, want %q", hint, got, want)
		}
	}
}

// appService satisfies ui.Service (compile-time check that the adapter is complete).
var _ ui.Service = appService{}

func TestAppServiceServerURI(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add failed: %s", errw)
	}
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	servers, err := svc.ListServers()
	if err != nil || len(servers) == 0 {
		t.Fatalf("list: %v (%d)", err, len(servers))
	}
	uri, err := svc.ServerURI(servers[0].ID)
	if err != nil {
		t.Fatalf("ServerURI: %v", err)
	}
	if !strings.HasPrefix(uri, "vless://") {
		t.Errorf("uri = %q, want the vless share link", uri)
	}
	// A missing ref errors rather than returning a blank.
	if _, err := svc.ServerURI("nope"); err == nil {
		t.Error("ServerURI on a missing ref did not error")
	}
}

// The log export writes what the interface handed it, where the reader asked,
// readable only by them: a core's log carries endpoints and can carry more.
func TestAppServiceExportLog(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	dir := t.TempDir()
	path := filepath.Join(dir, "session.log")
	got, err := svc.ExportLog(path, []string{"one", "two"})
	if err != nil {
		t.Fatalf("ExportLog: %v", err)
	}
	if got != path {
		t.Errorf("wrote %q, want %q", got, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "one\ntwo\n" {
		t.Errorf("contents %q", data)
	}
	if p := testcore.OwnerOnly(path); p != "" {
		t.Errorf("exported log: %s", p)
	}
	// A bare name resolves against the working directory and comes back absolute.
	rel, err := svc.ExportLog("noctis-export-test.log", nil)
	if err != nil {
		t.Fatalf("relative export: %v", err)
	}
	if !filepath.IsAbs(rel) {
		t.Errorf("relative export returned %q, want an absolute path", rel)
	}
	t.Cleanup(func() { _ = os.Remove(rel) })
	// An empty path and an unwritable one are refused rather than guessed at.
	if _, err := svc.ExportLog("   ", nil); err == nil {
		t.Error("an empty path was accepted")
	}
	if _, err := svc.ExportLog(filepath.Join(dir, "no-such-dir", "x.log"), nil); err == nil {
		t.Error("a path with no directory was accepted")
	}
}

// The profile adapters are the same calls the CLI makes, narrowed to the
// interface's error-only shape. Driving them end to end here is what keeps the
// two surfaces from drifting.
func TestAppServiceProfiles(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	if _, err := svc.CreateProfile("work"); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	profiles, err := svc.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v (%d)", err, len(profiles))
	}
	var id string
	for _, p := range profiles {
		if p.Name == "work" {
			id = p.ID
		}
	}
	if id == "" {
		t.Fatalf("the created profile is not in the list: %+v", profiles)
	}
	if err := svc.SelectProfile(id); err != nil {
		t.Fatalf("SelectProfile: %v", err)
	}
	detail, err := svc.ShowProfile(id)
	if err != nil || detail.Name != "work" {
		t.Fatalf("ShowProfile: %v (%q)", err, detail.Name)
	}
	if err := svc.RenameProfile(id, "office"); err != nil {
		t.Fatalf("RenameProfile: %v", err)
	}
	if d, _ := svc.ShowProfile(id); d.Name != "office" {
		t.Errorf("rename did not take: %q", d.Name)
	}
	if _, err := svc.ForkProfile(id, "office copy"); err != nil {
		t.Fatalf("ForkProfile: %v", err)
	}
	if err := svc.ClearProfile(); err != nil {
		t.Fatalf("ClearProfile: %v", err)
	}
	if err := svc.RemoveProfiles([]string{id}); err != nil {
		t.Fatalf("RemoveProfiles: %v", err)
	}
	if _, err := svc.ShowProfile(id); err == nil {
		t.Error("the removed profile still resolves")
	}
	// A duplicate name is refused rather than silently making a second one.
	if _, err := svc.CreateProfile("office copy"); err == nil {
		t.Error("a duplicate name was accepted")
	}
}

// The undo adapter is the app's own, so a removal made through the interface
// can be taken back the same way the CLI would.
func TestAppServiceUndoRemove(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add failed: %s", errw)
	}
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	servers, _ := svc.ListServers()
	if len(servers) == 0 {
		t.Fatal("nothing to remove")
	}
	if _, err := a.RemoveServers([]string{servers[0].ID}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	n, err := svc.UndoRemove()
	if err != nil || n != 1 {
		t.Fatalf("UndoRemove = %d, %v", n, err)
	}
	if back, _ := svc.ListServers(); len(back) != len(servers) {
		t.Errorf("after undo: %d servers, want %d", len(back), len(servers))
	}
	if _, err := svc.UndoRemove(); err == nil {
		t.Error("a second undo did not report that there was nothing to undo")
	}
}

// The editor's two adapters are the app's own calls, so an edit made in the
// interface is the edit the CLI would make.
func TestAppServiceServerDetailAndEdit(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add failed: %s", errw)
	}
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	servers, _ := svc.ListServers()
	if len(servers) == 0 {
		t.Fatal("nothing to edit")
	}
	id := servers[0].ID
	full, err := svc.ServerDetail(id)
	if err != nil || full == nil {
		t.Fatalf("ServerDetail: %v", err)
	}
	if full.UUID == "" {
		t.Error("the detail hides the credential the editor exists to correct")
	}
	host := "moved.example"
	res, err := svc.EditServer(id, app.EditServerInput{Host: &host})
	if err != nil {
		t.Fatalf("EditServer: %v", err)
	}
	// The link follows the edit rather than being dropped.
	if res.LinkDropped {
		t.Error("the link was dropped instead of rewritten")
	}
	if uri, err := svc.ServerURI(id); err != nil || !strings.Contains(uri, host) {
		t.Errorf("the copied link does not describe the edited server: %q (%v)", uri, err)
	}
	after, _ := svc.ServerDetail(id)
	if after.Host != host {
		t.Errorf("host = %q", after.Host)
	}
	// A refusal comes back as an error rather than a silent no-op.
	bad := 0
	if _, err := svc.EditServer(id, app.EditServerInput{Port: &bad}); err == nil {
		t.Error("port 0 was accepted")
	}
}

// The profile file adapters: a written file comes back, a read one is applied,
// and neither overwrites or guesses.
func TestAppServiceProfileFiles(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	if _, err := svc.CreateProfile("shipping"); err != nil {
		t.Fatalf("create: %v", err)
	}
	profiles, _ := svc.ListProfiles()
	var id string
	for _, p := range profiles {
		if p.Name == "shipping" {
			id = p.ID
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	written, err := svc.ExportProfile(id, path)
	if err != nil || written != path {
		t.Fatalf("ExportProfile = %q, %v", written, err)
	}
	// It will not overwrite: a file the reader did not mean to replace is not
	// something a keystroke should decide.
	if _, err := svc.ExportProfile(id, path); err == nil {
		t.Error("a second export overwrote the file")
	}
	// The file reads back as a profile.
	if err := svc.RemoveProfiles([]string{id}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	kind, err := svc.ImportProfile(path)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}
	if kind != "profile" {
		t.Errorf("imported kind %q", kind)
	}
	back, _ := svc.ListProfiles()
	var found bool
	for _, p := range back {
		if p.Name == "shipping" {
			found = true
		}
	}
	if !found {
		t.Errorf("the profile did not come back: %+v", back)
	}
	// A file that is not there, and one that is not a profile.
	if _, err := svc.ImportProfile(filepath.Join(dir, "nope.json")); err == nil {
		t.Error("a missing file was accepted")
	}
	junk := filepath.Join(dir, "junk.json")
	if err := os.WriteFile(junk, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportProfile(junk); err == nil {
		t.Error("a file that is not a profile was accepted")
	}
}

// The traffic reading comes from the core's own stats controller, and every way
// it can fail reads as "no measurement" rather than as a zero: a rate of zero
// and no answer are different claims (§«Статистика»).
func TestRunningConnStats(t *testing.T) {
	// No controller at all — the case xray is.
	if _, _, ok := (&runningConn{}).Stats(); ok {
		t.Error("a core with no controller reported a measurement")
	}
	body := `{"downloadTotal": 2048, "uploadTotal": 1024}`
	status := http.StatusOK
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	c := &runningConn{clashAddr: addr, clashSecret: "s3cret"}
	up, down, ok := c.Stats()
	if !ok || up != 1024 || down != 2048 {
		t.Errorf("Stats = %d, %d, %v", up, down, ok)
	}
	if gotAuth != "Bearer s3cret" {
		t.Errorf("the secret was not sent: %q", gotAuth)
	}
	// A controller with no secret sends no header.
	plain := &runningConn{clashAddr: addr}
	if _, _, ok := plain.Stats(); !ok {
		t.Error("a controller with no secret did not answer")
	}
	if gotAuth != "" {
		t.Errorf("a header was sent with no secret: %q", gotAuth)
	}
	// A refusal, a body that is not the shape, and an address that answers
	// nothing all read as no measurement.
	status = http.StatusUnauthorized
	if _, _, ok := c.Stats(); ok {
		t.Error("a refused request reported a measurement")
	}
	status, body = http.StatusOK, "not json"
	if _, _, ok := c.Stats(); ok {
		t.Error("an unreadable body reported a measurement")
	}
	dead := &runningConn{clashAddr: "127.0.0.1:1"}
	if _, _, ok := dead.Stats(); ok {
		t.Error("an unreachable controller reported a measurement")
	}
	if _, _, ok := (&runningConn{clashAddr: "\x7f invalid"}).Stats(); ok {
		t.Error("an unbuildable request reported a measurement")
	}
}

// The three adapters that only narrow a result to an error are the app's calls,
// so a refusal reaches the interface rather than being swallowed.
func TestAppServiceNarrowingAdapters(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	if err := svc.SetConfig("theme", "light"); err != nil {
		t.Errorf("SetConfig: %v", err)
	}
	if err := svc.SetConfig("theme", "chartreuse"); err == nil {
		t.Error("a bad value was accepted")
	}
	// With no subscriptions, refreshing all is a no-op that does not error.
	if _, err := svc.RefreshAll(context.Background()); err != nil {
		t.Errorf("RefreshAll: %v", err)
	}
	// A subscription that is not there is a refusal, not a silent success.
	if _, err := svc.RefreshSubscription(context.Background(), "nope"); err == nil {
		t.Error("refreshing a missing subscription did not error")
	}
}

// The subscription adapters: the editor reads a subscription's URL and interval,
// and writes back a rename or a re-point without fetching.
func TestAppServiceSubscriptionEdit(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n")
	if _, errw, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	svc := appService{a}
	subs, _ := svc.ListSubscriptions()
	if len(subs) == 0 {
		t.Fatal("nothing to edit")
	}
	id := subs[0].ID
	got, err := svc.SubscriptionDetail(id)
	if err != nil || got.Name != "Work" {
		t.Fatalf("SubscriptionDetail: %+v (%v)", got, err)
	}
	name := "Home"
	edited, err := svc.EditSubscription(id, app.EditSubscriptionInput{Name: &name})
	if err != nil || edited.Name != "Home" {
		t.Fatalf("EditSubscription: %+v (%v)", edited, err)
	}
	// A re-point that does not fetch leaves the panel untouched.
	before := p.hits.Load()
	url := p.url("/other")
	if _, err := svc.EditSubscription(id, app.EditSubscriptionInput{URL: &url}); err != nil {
		t.Fatalf("re-point: %v", err)
	}
	if p.hits.Load() != before {
		t.Error("editing a subscription fetched from it")
	}
	after, _ := svc.SubscriptionDetail(id)
	if after.URL != url {
		t.Errorf("url = %q", after.URL)
	}
}

func TestAppServiceTUNSupported(t *testing.T) {
	sandbox(t)
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !app.ModeThreeSupported(runtime.GOOS) {
		t.Skip("mode 3 does not exist here")
	}
	// The reason is said to a reader of a screen: what is missing and what puts it
	// right, without the socket it was looked for on.
	for want, probe := range map[string]serviceProbeStub{
		"tui.reach.service.absent":  {},
		"tui.reach.service.stopped": {installed: true},
	} {
		a.Service = probe
		if ok, reason := (appService{a}).TUNSupported(); ok || reason != i18n.Default.T(want) {
			t.Errorf("TUNSupported = %v %q, want %s", ok, reason, want)
		}
	}
	// Switched off by its owner is said the way the diagnostic says it.
	a.Service = serviceProbeStub{installed: true, disabled: true}
	_, why := a.TUNSupported()
	if ok, reason := (appService{a}).TUNSupported(); ok || reason == "" || reason != why {
		t.Errorf("switched off: %v %q", ok, reason)
	}
}

// serviceProbeStub is a machine's service as a test wants it.
type serviceProbeStub struct{ installed, disabled bool }

func (serviceProbeStub) Layout() service.Layout { return service.Layout{} }
func (p serviceProbeStub) Installed() bool      { return p.installed }
func (p serviceProbeStub) Disabled() bool       { return p.disabled }
func (serviceProbeStub) SiblingBuild() string   { return "" }

// The commands c copies are in the language of the shell the reader is in, and a
// session that captures the machine has no address to put in them.
func TestShellSetup(t *testing.T) {
	r := &app.Running{Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 21080}}}
	for shell, want := range map[string]string{
		"/usr/local/bin/fish": "set -gx http_proxy", "/bin/zsh": "export http_proxy", "": "",
	} {
		t.Setenv("SHELL", shell)
		got := shellSetup(r)
		if got == "" || !strings.Contains(got, want) || !strings.Contains(got, "127.0.0.1:21080") {
			t.Errorf("SHELL=%q gives %q", shell, got)
		}
	}
	if meta := (&runningConn{r: r}).Meta(); meta.Shell == "" {
		t.Error("the interface is not told the commands")
	}
	r.System = 3
	if got := shellSetup(r); got != "" {
		t.Errorf("a capture gives %q", got)
	}
	if got := shellSetup(&app.Running{}); got != "" {
		t.Errorf("a session with no address gives %q", got)
	}
}

// The interface's question goes to the session. One whose routing sends nothing
// through its server says it cannot tell.
func TestRunningConnCheck(t *testing.T) {
	r := &app.Running{Core: domain.Core("sing-box"), Mode: domain.RoutingDirect}
	if res := (&runningConn{r: r}).Check(context.Background()); res.Known {
		t.Errorf("a direct session was asked: %+v", res)
	}
}
