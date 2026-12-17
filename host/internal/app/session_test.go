package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/control"
	"noctis/internal/core"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/observe"
	"noctis/internal/privileged"
	"noctis/internal/store"
	"noctis/internal/testcore"
)

func TestMain(m *testing.M) {
	if testcore.IsChild() {
		os.Exit(testcore.Child())
	}
	if testcore.IsFake() {
		os.Exit(testcore.Main(os.Args[1:]))
	}
	if os.Getenv("NOCTIS_FAKE_NETWORKSETUP") == "1" {
		os.Exit(testcore.FakeNetworksetup(os.Args[1:]))
	}
	// A mode-3 session's watcher would interleave its watches with the calls
	// a test asserts on a shared fake connection; the tests of the watcher
	// turn it on (watching).
	tunWatchOn = false
	// The system paths go under a directory of this binary's own: a machine
	// with the service installed must not answer tests that expect none.
	sysRoot, err := os.MkdirTemp("", "noctis-sysroot-")
	if err != nil {
		panic(err)
	}
	privileged.SetSystemRootForTests(sysRoot)
	code := m.Run()
	testcore.Cleanup()
	os.RemoveAll(sysRoot)
	os.Exit(code)
}

// fakeInstall puts fake cores in a directory the app looks in, each a script
// wrapping this test binary. Returns the directory.
func fakeInstall(t *testing.T, a *App, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := testcore.Script(filepath.Join(dir, name), "fake "+name+" version 1.13.21", exe); err != nil {
			t.Fatal(err)
		}
	}
	env := core.OSEnv()
	env.InstallDirs = []string{dir}
	env.Getenv = func(string) string { return "" }
	env.Executable = func() (string, error) { return "", errors.New("none") }
	env.LookPath = func(string) (string, error) { return "", errors.New("none") }
	a.Cores = env
	return dir
}

func upApp(t *testing.T, names ...string) (*App, string) {
	t.Helper()
	a, _ := subsApp(t)
	dir := fakeInstall(t, a, names...)
	if _, err := a.AddServers([]string{linkDE, linkNL}); err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func TestUpAndStop(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), UpInput{})
	if err != nil {
		t.Fatalf("up: %v", err)
	}
	if r.Server != "Frankfurt" || r.Core != domain.CoreSingBox || r.Version != "1.13.21" || r.Variant != compile.VariantSingBox || r.PID <= 0 || len(r.ID) != 36 {
		t.Errorf("running = %+v", r)
	}
	if len(r.Endpoints) != 1 || r.Endpoints[0].Kind != compile.EndpointMixed || r.Endpoints[0].Port == 0 {
		t.Errorf("endpoints = %+v", r.Endpoints)
	}
	// While it runs, the registry shows it alive.
	l, err := a.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 1 || !l.Entries[0].Alive || l.Entries[0].Record.SessionID != r.ID || l.Entries[0].Record.Server != "Frankfurt" || l.Entries[0].Record.Child.PID != r.PID {
		t.Errorf("status = %+v", l.Entries)
	}
	if l.Entries[0].Record.Lifecycle != "active" || l.Entries[0].Record.AppliedConfigDigest != r.Digest {
		t.Errorf("record = %+v", l.Entries[0].Record)
	}
	// The config sits in the session directory, private.
	if p := testcore.OwnerOnly(filepath.Join(l.Entries[0].Path[:len(l.Entries[0].Path)-5], "config.json")); p != "" {
		t.Errorf("config: %s", p)
	}
	// Log lines come through the channel.
	deadline := time.After(3 * time.Second)
	seen := false
	for !seen {
		select {
		case ev := <-r.Events:
			if ev.Kind == engine.EventLog && strings.Contains(ev.Line, "fake core up") {
				seen = true
			}
		case <-deadline:
			t.Fatal("no log line arrived")
		}
	}
	res := r.Stop(context.Background())
	if res.Killed {
		t.Error("a polite stop escalated")
	}
	<-r.Done()
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("record survived Stop: %+v", l.Entries)
	}
	// The channel is drained and closed after the exit.
	for ev := range r.Events {
		if ev.Kind == engine.EventExit && !ev.Wanted {
			t.Error("exit was not wanted")
		}
	}
}

func TestUpChoices(t *testing.T) {
	a, _ := upApp(t, "sing-box", "xray", "mihomo")
	// xray: two endpoints, on the ports asked for; a named profile means rules.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.RoutingProfiles = append(st.RoutingProfiles, &store.RoutingProfile{ID: "p1", Name: "Work", Source: "user", Routing: domain.Routing{DirectDomains: []string{"lan.example"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p1, p2 := mustFree(t), mustFree(t)
	r, err := a.Up(context.Background(), UpInput{Ref: "Amsterdam", Core: domain.CoreXray, Port: p1, HTTPPort: p2, Profile: "Work"})
	if err != nil {
		t.Fatalf("xray up: %v", err)
	}
	if len(r.Endpoints) != 2 || r.Endpoints[0].Port != p1 || r.Endpoints[1].Port != p2 || r.Mode != domain.RoutingRules || r.Profile != "Work" {
		t.Errorf("xray running = %+v", r)
	}
	r.Stop(context.Background())
	// mihomo, with the preferences' port and an explicit mode.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Preferences.Ports.SOCKS = p1
		st.Preferences.PreferredCore = "mihomo"
		st.Preferences.BindInterface = "none"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err = a.Up(context.Background(), UpInput{Ref: "Amsterdam", Mode: domain.RoutingDirect})
	if err != nil {
		t.Fatalf("mihomo up: %v", err)
	}
	if r.Core != domain.CoreMihomo || r.Endpoints[0].Port != p1 || r.Mode != domain.RoutingDirect || r.Profile != "" {
		t.Errorf("mihomo running = %+v", r)
	}
	r.Stop(context.Background())
	// A bound interface is compiled in.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Preferences.BindInterface = "lo0"
		st.Preferences.Ports.HTTP = p2
		st.Routing.ActiveProfileID = "p1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err = a.Up(context.Background(), UpInput{Ref: "Amsterdam", Core: domain.CoreXray})
	if err != nil {
		t.Fatalf("bound up: %v", err)
	}
	if r.Profile != "Work" || r.Endpoints[1].Port != p2 {
		t.Errorf("active profile / http pref: %+v", r)
	}
	r.Stop(context.Background())
	// xray with no http port anywhere picks a free one.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Preferences.Ports.HTTP = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err = a.Up(context.Background(), UpInput{Ref: "Amsterdam", Core: domain.CoreXray})
	if err != nil || r.Endpoints[1].Port == 0 {
		t.Errorf("free http port: %+v %v", r, err)
	}
	r.Stop(context.Background())
	// An active profile id pointing at nothing is no profile; "auto" binding
	// means the OS routes.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		st.Routing.ActiveProfileID = "gone"
		st.Preferences.BindInterface = "auto"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err = a.Up(context.Background(), UpInput{Ref: "Amsterdam", Core: domain.CoreSingBox})
	if err != nil || r.Profile != "" {
		t.Errorf("dangling profile: %+v %v", r, err)
	}
	r.Stop(context.Background())
}

func mustFree(t *testing.T) int {
	t.Helper()
	p, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUpErrors(t *testing.T) {
	a, _ := upApp(t, "xray")
	ctx := context.Background()
	if _, err := a.Up(ctx, UpInput{}); !errors.Is(err, ErrNoServer) {
		t.Errorf("no selection: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "nope"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown server: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt", Core: "other"}); err == nil || !strings.Contains(err.Error(), "unknown core") {
		t.Errorf("unknown core: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt", Core: domain.CoreSingBox}); !errors.Is(err, ErrNoInstalledCore) {
		t.Errorf("asked core missing: %v", err)
	}
	if _, err := a.AddServers([]string{"hysteria2://pw@hy.example:443#HY", "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=meek#KCP"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "HY", Core: domain.CoreXray}); !errors.Is(err, compile.ErrUnsupported) {
		t.Errorf("asked core cannot: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "HY"}); !errors.Is(err, ErrNoInstalledCore) || !strings.Contains(err.Error(), "sing-box, mihomo could") {
		t.Errorf("no installed core: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "KCP"}); !errors.Is(err, ErrNoCore) {
		t.Errorf("unsupported: %v", err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt", Profile: "nope"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown profile: %v", err)
	}
	// A sing-box whose version cannot be read is refused: the schema depends
	// on it.
	dir := fakeInstall(t, a, "sing-box")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := testcore.Script(filepath.Join(dir, "sing-box"), "no version here", exe); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt", Core: domain.CoreSingBox}); !errors.Is(err, ErrCoreVersion) {
		t.Errorf("no version: %v", err)
	}
	// The store failing fails Up.
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt"}); err == nil {
		t.Error("up on a corrupt store succeeded")
	}
}

func TestUpStartFailureAndUnwantedExit(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	t.Setenv("NOCTIS_FAKE_MODE", "exit-early")
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"}); !errors.Is(err, engine.ErrExited) {
		t.Errorf("exit-early: %v", err)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a failed start left a record: %+v", l.Entries)
	}
	t.Setenv("NOCTIS_FAKE_MODE", "exit-after-ready")
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the core did not die")
	}
	if r.Exited() == nil {
		t.Error("an exit code of 7 should be an error")
	}
	var exit *engine.Event
	for ev := range r.Events {
		if ev.Kind == engine.EventExit {
			e := ev
			exit = &e
		}
	}
	if exit == nil || exit.Wanted {
		t.Errorf("exit = %+v", exit)
	}
	r.Withdraw()
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("withdraw left a record: %+v", l.Entries)
	}
	// A stop after the fact reports and does not hang.
	if res := r.Stop(context.Background()); res.Killed {
		t.Error("stop after exit escalated")
	}
}

// A reader that does not keep up loses log lines and never the exit.
func TestUpEventOverflow(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	t.Setenv("NOCTIS_FAKE_MODE", "chatty")
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // let the chatter overflow the buffer
	r.Stop(context.Background())
	sawExit := false
	for ev := range r.Events {
		if ev.Kind == engine.EventExit {
			sawExit = true
		}
	}
	if !sawExit {
		t.Error("the exit event was lost")
	}
}

func TestUpPublishFailure(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	// The registry cannot be written at all: nothing starts.
	file := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := a.Dirs.Run
	a.Dirs.Run = file
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"}); err == nil {
		t.Error("up with an unwritable registry succeeded")
	}
	// The session started but its record cannot be written: the core is
	// stopped rather than left running unpublished.
	a.Dirs.Run = run
	old := newSessionID
	newSessionID = func() string { return "fixed-session-id" }
	t.Cleanup(func() { newSessionID = old })
	if err := os.MkdirAll(filepath.Join(run, "sessions", "fixed-session-id.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"}); err == nil || !strings.Contains(err.Error(), "publish the session") {
		t.Errorf("record write failure: %v", err)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("entries after a failed publish: %+v", l.Entries)
	}
}

// The other ways a start can fail before the core runs.
func TestUpMoreFailures(t *testing.T) {
	a, _ := upApp(t, "sing-box", "mihomo")
	ctx := context.Background()
	// No port to be had.
	oldFree := freePort
	freePort = func() (int, error) { return 0, errors.New("no ports") }
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt"}); err == nil || !strings.Contains(err.Error(), "no ports") {
		t.Errorf("no ports: %v", err)
	}
	freePort = oldFree
	// A server the matrix admits for mihomo that its builder refuses: anytls
	// over REALITY, which no share link spells and a document can carry.
	if _, err := a.Store.Update(0, func(st *store.State) error {
		s := &domain.Server{Protocol: domain.AnyTLS, Name: "AR", Host: "a.example", Port: 443, Password: "pw", Raw: "anytls://x",
			Security: &domain.Security{Kind: domain.SecurityReality, ServerName: "x.example", PublicKey: "K"}}
		st.Servers = append(st.Servers, domain.Identify(s))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(ctx, UpInput{Ref: "AR", Core: domain.CoreMihomo}); !errors.Is(err, compile.ErrUnsupported) {
		t.Errorf("mihomo anytls reality: %v", err)
	}
	// The data directory cannot hold the core's assets.
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a.Dirs.Data = f
	if _, err := a.Up(ctx, UpInput{Ref: "Frankfurt"}); err == nil {
		t.Error("an unusable data dir was accepted")
	}
	// A cancelled context during the probes is a cancel.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.Up(cancelled, UpInput{Ref: "Frankfurt"}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// The loopback listener failing to open is an error, not a zero port.
	oldListen := listenTCP
	listenTCP = func(string, string) (net.Listener, error) { return nil, errors.New("no loopback") }
	t.Cleanup(func() { listenTCP = oldListen })
	if _, err := freePort(); err == nil {
		t.Error("freePort without loopback succeeded")
	}
}

func TestProvisionGeo(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "data", "mihomo")
	if err := os.WriteFile(filepath.Join(from, "geoip.dat"), []byte("ip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(from, "geosite.dat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := provisionGeo(from, to); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(to, "geoip.dat"))
	if err != nil || string(data) != "ip" {
		t.Errorf("copy: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(to, "geosite.dat")); !os.IsNotExist(err) {
		t.Error("a directory was copied as an asset")
	}
	// Same size: left alone. Different: replaced.
	if err := os.WriteFile(filepath.Join(from, "geoip.dat"), []byte("xy"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = provisionGeo(from, to)
	if data, _ := os.ReadFile(filepath.Join(to, "geoip.dat")); string(data) != "ip" {
		t.Error("a same-size asset was recopied")
	}
	if err := os.WriteFile(filepath.Join(from, "geoip.dat"), []byte("longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = provisionGeo(from, to)
	if data, _ := os.ReadFile(filepath.Join(to, "geoip.dat")); string(data) != "longer" {
		t.Error("a changed asset was not recopied")
	}
	// Failures: a data dir that cannot be made, a destination that cannot
	// be written, a source that cannot be read.
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := provisionGeo(from, filepath.Join(f, "x")); err == nil {
		t.Error("unmakeable data dir accepted")
	}
	// Windows: chmod only sets the read-only attribute, which does not stop
	// writes in a directory.
	if os.Getuid() != 0 && runtime.GOOS != "windows" {
		ro := t.TempDir()
		if err := os.Chmod(ro, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
		if err := provisionGeo(from, ro); err == nil {
			t.Error("unwritable data dir accepted")
		}
	}
	if os.Getuid() != 0 {
		if err := copyFile(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "out")); err == nil {
			t.Error("missing source copied")
		}
	}
	if err := copyFile(filepath.Join(from, "geoip.dat"), filepath.Join(f, "under", "x")); err == nil {
		t.Error("unwritable destination accepted")
	}
}

// The free-port seam and a port picker that fails.
func TestEndpointsFor(t *testing.T) {
	old := freePort
	t.Cleanup(func() { freePort = old })
	freePort = func() (int, error) { return 0, errors.New("no ports") }
	if _, err := endpointsFor(domain.CoreSingBox, UpInput{}, store.Ports{}); err == nil {
		t.Error("sing-box without a port succeeded")
	}
	if _, err := endpointsFor(domain.CoreXray, UpInput{Port: 1080}, store.Ports{}); err == nil {
		t.Error("xray without an http port succeeded")
	}
	eps, err := endpointsFor(domain.CoreXray, UpInput{}, store.Ports{SOCKS: 1, HTTP: 2})
	if err != nil || eps[0].Port != 1 || eps[1].Port != 2 {
		t.Errorf("prefs: %+v %v", eps, err)
	}
	if _, err := old(); err != nil {
		t.Errorf("the real picker: %v", err)
	}
}

// Another process asks through the mailbox; the owner is told and stops; the
// asker sees the record go.
func TestStopSessionThroughTheMailbox(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	// The owner's side, as the CLI runs it: a stop request ends the session.
	ownerDone := make(chan struct{})
	go func() {
		defer close(ownerDone)
		select {
		case req := <-r.StopRequests:
			if req.From != os.Getpid() || req.Type != "stop" {
				t.Errorf("request = %+v", req)
			}
			r.Stop(context.Background())
		case <-time.After(10 * time.Second):
			t.Error("no stop request reached the owner")
		}
	}()
	// A zero deadline is the default one; the owner answers well within it.
	out, err := a.StopSession(context.Background(), "", 0)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if out.Outcome != "stopped" || out.SessionID != r.ID || out.OwnerPID != os.Getpid() {
		t.Errorf("outcome = %+v", out)
	}
	<-ownerDone
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("record left: %+v", l.Entries)
	}
	if _, err := os.Stat(filepath.Join(a.Dirs.Run, "control", r.ID)); !os.IsNotExist(err) {
		t.Error("the mailbox survived the stop")
	}
}

func TestStopSessionOutcomes(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	if _, err := a.StopSession(context.Background(), "", time.Second); !errors.Is(err, ErrNoLiveSession) {
		t.Errorf("none live: %v", err)
	}
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	// The owner accepts but takes its time: accepted, not stopped, within
	// the asker's deadline.
	go func() {
		req := <-r.StopRequests
		_ = req
		time.Sleep(1200 * time.Millisecond)
		r.Stop(context.Background())
	}()
	out, err := a.StopSession(context.Background(), r.ID[:8], 600*time.Millisecond)
	if err != nil || out.Outcome != "accepted" {
		t.Errorf("slow owner: %+v %v", out, err)
	}
	<-r.Done()
	// A dead owner: the record is stale, so there is no live session to ask.
	reg := observe.Open(a.Dirs.Run)
	if err := reg.Write(&observe.Record{SessionID: "dead0000-0000-4000-8000-000000000000", Surface: "system", Owner: observe.Owner{PID: 9999999, StartedAt: 1}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopSession(context.Background(), "dead", time.Second); !errors.Is(err, ErrNoMatch) {
		t.Errorf("dead owner: %v", err)
	}
	// A live record whose owner never reads its mailbox: outcome unknown.
	if err := reg.Write(&observe.Record{SessionID: "deaf0000-0000-4000-8000-000000000000", Surface: "system", Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopSession(context.Background(), "deaf", 400*time.Millisecond); !errors.Is(err, control.ErrOutcomeUnknown) {
		t.Errorf("deaf owner: %v", err)
	}
	// A cancelled asker while waiting for the record to go.
	r2, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-r2.StopRequests
		// The ack is written before the request is handed on, and the asker
		// reads it within one poll; cancelling well after that lands in the
		// wait for the record, never in the wait for the ack.
		time.Sleep(3 * control.PollInterval)
		cancel()
		time.Sleep(200 * time.Millisecond)
		r2.Stop(context.Background())
	}()
	if _, err := a.StopSession(ctx, r2.ID, 10*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled asker: %v", err)
	}
	<-r2.Done()
	// The registry failing while waiting is an error with the outcome so far.
	// Windows: a mode of 0 closes no directory there, so the registry cannot
	// be broken this way.
	skipOnWindows(t, "chmod 0 does not close a directory")
	r3, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(a.Dirs.Run, "sessions")
	go func() {
		<-r3.StopRequests
		// Break the registry under the asker's feet, in one step: removing
		// the directory first would let a read in between see no record at
		// all, which is a stopped session rather than a broken registry.
		_ = os.Chmod(sessions, 0)
	}()
	out, err = a.StopSession(context.Background(), r3.ID, 10*time.Second)
	if err == nil || out == nil || out.Outcome != "accepted" {
		t.Errorf("broken registry: %+v %v", out, err)
	}
	_ = os.Chmod(sessions, 0o700)
	r3.Stop(context.Background())
}

// A stop asked for during `run` interrupts the command; on Windows it ends
// the command's job.
func TestRunStoppedByRequest(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	// The session is handed over on a channel: onReady runs on Run's
	// goroutine, and a plain variable polled from here would race with it.
	ready := make(chan *Running, 1)
	done := make(chan *RunResult, 1)
	go func() {
		res, err := a.Run(context.Background(), RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: command(t, []string{"/bin/sleep", "30"}, "sleep", "30")}, func(r *Running) { ready <- r }, nil)
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	var running *Running
	select {
	case running = <-ready:
	case <-time.After(8 * time.Second):
		t.Fatal("run never became ready")
	}
	out, err := a.StopSession(context.Background(), running.ID, 10*time.Second)
	if err != nil || out.Outcome != "stopped" {
		t.Fatalf("stop: %+v %v", out, err)
	}
	select {
	case res := <-done:
		// Unix interrupts the command (128 + SIGINT); Windows ends its job at
		// once, as a killed command (1), and says who asked.
		want, ended := 130, false
		if onWindows() {
			want, ended = 1, true
		}
		if res.ExitCode != want || res.StopEnded != ended || (ended && res.StopFrom != os.Getpid()) {
			t.Errorf("result = %+v, want exit %d, ended %v", res, want, ended)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end")
	}
}
