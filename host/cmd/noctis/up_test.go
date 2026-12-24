package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"noctis/internal/present"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/app"
	"noctis/internal/compile"
	"noctis/internal/control"
	"noctis/internal/engine"
	"noctis/internal/i18n"
	"noctis/internal/observe"
	"noctis/internal/privileged"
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

// installFakeCores puts fake cores, wrapping this test binary, where the CLI
// looks: a directory on PATH.
func installFakeCores(t *testing.T, names ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range names {
		if err := testcore.Script(filepath.Join(dir, name), "fake "+name+" version 1.13.21", exe); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("SINGBOX_BIN", "")
	t.Setenv("XRAY_BIN", "")
	t.Setenv("MIHOMO_BIN", "")
	t.Setenv("NOCTIS_FAKE_MODE", "")
}

// syncWriter makes a strings.Builder safe for the goroutines a session writes
// from.
type syncWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// startLimit is how long a test waits for a session to come up or go down. A
// mode-2 session makes some forty calls to the fake networksetup each way, and
// under -race every one of them starts slowly.
const startLimit = 30 * time.Second

// startUp runs `up` in the background under a context the test controls and
// returns once the listener is announced (or the command failed).
func startUp(t *testing.T, args ...string) (out, errw *syncWriter, cancel context.CancelFunc, done chan int) {
	t.Helper()
	ctx, cancelFn := context.WithCancel(context.Background())
	old := signalContext
	// The first caller is the `up` under test; a command run beside it (a
	// `stop`, a `status`) gets a context of its own, as it would for real.
	first := true
	signalContext = func() (context.Context, context.CancelFunc) {
		if first {
			first = false
			return ctx, func() {}
		}
		return context.WithCancel(context.Background())
	}
	t.Cleanup(func() { signalContext = old })
	out, errw = &syncWriter{}, &syncWriter{}
	done = make(chan int, 1)
	go func() { done <- run(append([]string{"up"}, args...), out, errw) }()
	deadline := time.Now().Add(startLimit)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "127.0.0.1") || strings.Contains(errw.String(), "noctis:") {
			break
		}
		select {
		case code := <-done:
			done <- code
			return out, errw, cancelFn, done
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	return out, errw, cancelFn, done
}

func waitExit(t *testing.T, done chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(startLimit):
		t.Fatal("up did not stop")
	}
	return 0
}

func TestUpCommand(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	out, errw, cancel, done := startUp(t)
	time.Sleep(150 * time.Millisecond) // a log line or two
	cancel()
	if code := waitExit(t, done); code != exitCancelled {
		t.Fatalf("exit %d, stderr %q", code, errw.String())
	}
	for _, want := range []string{"Frankfurt · sing-box 1.13.21 · session ", "socks5://127.0.0.1:", "http://127.0.0.1:", "routing: global", "Ctrl+C stops the core"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if !strings.Contains(errw.String(), "[sing-box] INFO fake core up") || !strings.Contains(errw.String(), "stopped.") {
		t.Errorf("stderr:\n%s", errw.String())
	}
	// The registry is clean afterwards.
	if o, _, _ := exec(t, "status"); !strings.Contains(o, "No sessions") {
		t.Errorf("status after up: %q", o)
	}
}

func TestUpJSONAndStatusWhileRunning(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "xray")
	exec(t, "add", trojanLink)
	out, errw, cancel, done := startUp(t, "--json", "--core", "xray", "Frankfurt")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"event":"ready"`) {
		time.Sleep(20 * time.Millisecond)
	}
	// While it runs, status sees it alive, with both xray endpoints.
	st, _, code := exec(t, "status")
	if code != exitOK || !strings.Contains(st, "Frankfurt") || !strings.Contains(st, "xray 1.13.21") || !strings.Contains(st, "socks5://127.0.0.1:") || !strings.Contains(st, "http://127.0.0.1:") || !strings.Contains(st, "active") {
		t.Errorf("status while running:\n%s", st)
	}
	stJSON, _, _ := exec(t, "status", "--json")
	var listing struct {
		Entries []struct {
			Alive  bool
			Record struct{ Server, Lifecycle string }
		}
	}
	if err := json.Unmarshal([]byte(stJSON), &listing); err != nil || len(listing.Entries) != 1 || !listing.Entries[0].Alive || listing.Entries[0].Record.Server != "Frankfurt" {
		t.Errorf("status --json: %+v (%v)", listing, err)
	}
	cancel()
	if code := waitExit(t, done); code != exitCancelled {
		t.Errorf("exit %d", code)
	}
	// NDJSON: a ready line, log lines, a stopped line; every line decodes.
	kinds := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var ev struct{ Event string }
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Errorf("not JSON: %q", sc.Text())
		}
		kinds[ev.Event]++
	}
	if kinds["ready"] != 1 || kinds["log"] == 0 || kinds["stopped"] != 1 {
		t.Errorf("events = %v", kinds)
	}
	if errw.String() != "" {
		t.Errorf("stderr in json mode: %q", errw.String())
	}
}

func TestUpFailures(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "xray")
	exec(t, "add", trojanLink, "hysteria2://pw@hy.example:443#HY", "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=meek#KCP")
	// Nothing selected, nothing named.
	if _, errw, code := exec(t, "up"); code != exitError || !strings.Contains(errw, "noctis use") {
		t.Errorf("no server: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "up", "nope"); code != exitError || !strings.Contains(errw, "no server is called") {
		t.Errorf("unknown: exit %d, stderr %q", code, errw)
	}
	// No installed core can run hysteria2; nothing can run kcp: exit 3.
	if _, errw, code := exec(t, "up", "HY"); code != exitUnsupported || !strings.Contains(errw, "no installed core") {
		t.Errorf("no installed core: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "up", "KCP"); code != exitUnsupported || !strings.Contains(errw, "meek") {
		t.Errorf("unsupported: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "up", "--core", "sing-box", "Frankfurt"); code != exitUnsupported || !strings.Contains(errw, "no installed core") {
		t.Errorf("asked core missing: exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "up", "--mode", "weird", "Frankfurt"); code != exitUsage {
		t.Errorf("bad mode: exit %d", code)
	}
	if _, _, code := exec(t, "up", "a", "b"); code != exitUsage {
		t.Errorf("two refs: exit %d", code)
	}
	// The core refuses to start: exit 5 with its words.
	t.Setenv("NOCTIS_FAKE_MODE", "exit-early")
	if _, errw, code := exec(t, "up", "Frankfurt"); code != exitOperation || !strings.Contains(errw, "refuses to start") {
		t.Errorf("exit-early: exit %d, stderr %q", code, errw)
	}
	// The core dies after it was ready: exit 5, record withdrawn.
	t.Setenv("NOCTIS_FAKE_MODE", "exit-after-ready")
	_, errw, code := exec(t, "up", "Frankfurt")
	if code != exitOperation || !strings.Contains(errw, "exited on its own") || !strings.Contains(errw, "exit status 7") {
		t.Errorf("died: exit %d, stderr %q", code, errw)
	}
	if o, _, _ := exec(t, "status"); !strings.Contains(o, "No sessions") {
		t.Errorf("status after death: %q", o)
	}
	out, _, code := exec(t, "up", "--json", "Frankfurt")
	if code != exitOperation || !strings.Contains(out, `"event":"exit"`) {
		t.Errorf("json died: exit %d, out %q", code, out)
	}
	// A stdout that has gone away ends the session cleanly.
	t.Setenv("NOCTIS_FAKE_MODE", "")
	var eb strings.Builder
	if code := run([]string{"up", "--json", "Frankfurt"}, failWriter{}, &eb); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
	if o, _, _ := exec(t, "status"); !strings.Contains(o, "No sessions") {
		t.Errorf("status after write failure: %q", o)
	}
	corruptStore(t)
	if _, e, code := exec(t, "up", "Frankfurt"); code != exitOperation || !strings.Contains(e, "corrupt") {
		t.Errorf("corrupt: exit %d, stderr %q", code, e)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "up", "x"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

// An interrupt that arrives while the core is still coming up is a cancel,
// not a failure.
func TestUpInterruptedDuringStart(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	t.Setenv("NOCTIS_FAKE_MODE", "no-listen")
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	t.Cleanup(func() { signalContext = old })
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	if _, errw, code := exec(t, "up", "Frankfurt"); code != exitCancelled {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestStatusCommand(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "status")
	if code != exitOK || !strings.Contains(out, "No sessions") {
		t.Errorf("empty: exit %d, out %q", code, out)
	}
	// A stale record and a broken one: reported, kept.
	dirOut, _, _ := exec(t, "paths", "--json")
	var paths struct{ Roots []struct{ Name, Path string } }
	if err := json.Unmarshal([]byte(dirOut), &paths); err != nil {
		t.Fatal(err)
	}
	runDir := ""
	for _, r := range paths.Roots {
		if r.Name == "run" {
			runDir = r.Path
		}
	}
	sessions := filepath.Join(runDir, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	// The server name carries a colour sequence, as JSON spells an escape.
	stale := `{"schemaMajor":1,"schemaMinor":0,"sessionID":"deadbeef-0000-4000-8000-000000000000","surface":"system","owner":{"pid":9999999,"startedAt":1,"uid":1},"core":{"id":"sing-box","version":"1.13.21"},"endpoints":[{"tag":"m","kind":"mixed","listen":"127.0.0.1","port":1080}],"lifecycle":"active","server":"Old \u001b[31mred\u001b[0m","startedAt":1,"updatedAt":1}`
	if err := os.WriteFile(filepath.Join(sessions, "deadbeef.json"), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "junk.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errw, code := exec(t, "status")
	if code != exitOK || !strings.Contains(out, "stale (owner gone)") || !strings.Contains(out, "Old red") || strings.Contains(out, "\x1b") {
		t.Errorf("exit %d, out %q", code, out)
	}
	if !strings.Contains(errw, "junk.json") {
		t.Errorf("problem not reported: %q", errw)
	}
	if _, err := os.Stat(filepath.Join(sessions, "deadbeef.json")); err != nil {
		t.Error("status removed a stale record")
	}
	oldMax := observe.MaxRecords
	observe.MaxRecords = 1
	_, errw, _ = exec(t, "status")
	observe.MaxRecords = oldMax
	// A count of one takes the singular form (§5.11).
	if !strings.Contains(errw, "only the first record was read") {
		t.Errorf("truncation not reported: %q", errw)
	}
	if _, _, code := exec(t, "status", "extra"); code != exitUsage {
		t.Errorf("extra: exit %d", code)
	}
	var eb strings.Builder
	if code := run([]string{"status"}, failWriter{}, &eb); code != exitError {
		t.Errorf("write failure: exit %d", code)
	}
	if code := run([]string{"status", "--json"}, failWriter{}, &eb); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
	// The registry directory being a file is an error.
	if err := os.RemoveAll(sessions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessions, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := exec(t, "status"); code != exitError {
		t.Errorf("registry is a file: exit %d", code)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "status"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

func TestSanitizeLine(t *testing.T) {
	cases := map[string]string{
		"plain":                        "plain",
		"\x1b[31mred\x1b[0m":           "red",
		"\x1b]0;title\x07after":        "after",
		"\x1b]8;;http://x\x1b\\link":   "link",
		"tab\there":                    "tab here",
		"bell\x07 del\x7f c1 esc\x1bZ": "bell del c1 esc", // ESC Z is a two-byte sequence
		"\x1b[?25l\x1b[2J":             "",
		"trailing esc \x1b":            "trailing esc ",
		"unterminated \x1b[31":         "unterminated ",
		"unterminated osc \x1b]0;x":    "unterminated osc ",
	}
	for in, want := range cases {
		if got := present.Line(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// In mode 3 the header offers no proxy URLs and no "point your apps here":
// the machine is captured, and the listener is the capture's upstream.
func TestUpHeaderInModeThree(t *testing.T) {
	var out, errw strings.Builder
	e := &env{out: &out, errw: &errw, cat: i18n.Default}
	writeUpHeader(e, &app.Running{ID: "12345678abcd", Server: "Frankfurt", System: 3, Mode: "global",
		Endpoints: []compile.Endpoint{{Tag: "upstream-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}})
	got := out.String()
	if strings.Contains(got, "41001") || strings.Contains(got, "socks5://") || strings.Contains(got, "http://") {
		t.Errorf("a mode-3 header offers the upstream:\n%s", got)
	}
	if !strings.Contains(got, i18n.Default.T("up.system3")) || !strings.Contains(got, i18n.Default.T("up.hint3")) || strings.Contains(got, i18n.Default.T("up.hint")) {
		t.Errorf("a mode-3 header does not say the machine is captured:\n%s", got)
	}
	// Mode 0 still lists the URLs, so the check above is not vacuous.
	out.Reset()
	writeUpHeader(e, &app.Running{ID: "12345678abcd", Server: "Frankfurt", Mode: "global",
		Endpoints: []compile.Endpoint{{Tag: "m", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}})
	if !strings.Contains(out.String(), "socks5://127.0.0.1:41001") {
		t.Errorf("a mode-0 header lost its URLs:\n%s", out.String())
	}
}

// noctis status shows "captured" for a mode-3 record, not its upstream URL.
func TestStatusInModeThree(t *testing.T) {
	sandbox(t)
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "eeee0000-0000-4000-8000-000000000000", Surface: "system", Mode: 3, Server: "Frankfurt",
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1,
		Endpoints: []compile.Endpoint{{Tag: "upstream-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}}); err != nil {
		t.Fatal(err)
	}
	out, _, code := exec(t, "status")
	if code != exitOK || !strings.Contains(out, "captured") || strings.Contains(out, "41001") {
		t.Errorf("mode-3 status: exit %d, out %q", code, out)
	}
}

// A mode-3 record whose owner is gone does not borrow the live capture's phase:
// the capture is another session's (on Windows the registry outlives a reboot).
func TestStatusStaleModeThreeShowsNoCapture(t *testing.T) {
	sandbox(t)
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "ffff0000-0000-4000-8000-000000000000", Surface: "system", Mode: 3, Server: "Frankfurt",
		Owner: observe.Owner{PID: 999999, StartedAt: 1}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	out, _, code := exec(t, "status")
	if code != exitOK || strings.Contains(out, "captured") || !strings.Contains(out, "stale") {
		t.Errorf("stale mode-3 status: exit %d, out %q", code, out)
	}
}

// The run header in mode 3 names no listeners and says the machine is captured.
func TestRunHeaderInModeThree(t *testing.T) {
	var out, errw strings.Builder
	e := &env{out: &out, errw: &errw, cat: i18n.Default}
	writeRunHeader(e, &app.Running{Server: "Frankfurt", Core: "sing-box", System: 3,
		Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}})
	if got := errw.String(); !strings.Contains(got, "captured (mode 3)") || strings.Contains(got, "41001") || strings.Contains(got, "http://") {
		t.Errorf("mode-3 run header = %q", got)
	}
	errw.Reset()
	writeRunHeader(e, &app.Running{Server: "Frankfurt", Core: "sing-box",
		Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}})
	if !strings.Contains(errw.String(), "http://127.0.0.1:41001") {
		t.Errorf("mode-0 run header = %q", errw.String())
	}
}

func TestEndpointURLs(t *testing.T) {
	tun := compile.Endpoint{Tag: "t", Kind: compile.EndpointTUN, Listen: "127.0.0.1", Port: 0}
	if got := endpointURLs(tun); len(got) != 1 || !strings.HasPrefix(got[0], "tun://") {
		t.Errorf("tun = %v", got)
	}
}

// A warning from the compiler shows in the header, and global mode has no
// profile line.
func TestUpHeaderWarnings(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=grpc&serviceName=svc&mode=multi&security=tls#GRPC")
	out, _, cancel, done := startUp(t, "--mode", "global", "GRPC")
	cancel()
	waitExit(t, done)
	if !strings.Contains(out.String(), `note: grpc mode "multi"`) || !strings.Contains(out.String(), "routing: global") || strings.Contains(out.String(), "profile") {
		t.Errorf("header:\n%s", out.String())
	}
}

// An address that is not the usual one says so: the programs set to the usual
// one do not follow it.
func TestUpHeaderBusyPort(t *testing.T) {
	out := &strings.Builder{}
	r := &app.Running{ID: "12345678abcd", Server: "Frankfurt", BusyPort: 23456,
		Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 24000}}}
	writeUpHeader(&env{out: out, cat: i18n.Default}, r)
	if !strings.Contains(out.String(), "port 23456") {
		t.Errorf("header:\n%s", out)
	}
	out.Reset()
	r.BusyPort = 0
	writeUpHeader(&env{out: out, cat: i18n.Default}, r)
	if strings.Contains(out.String(), "taken") {
		t.Errorf("header:\n%s", out)
	}
}

// A profile shows in the header; a stream that ends without an exit is an
// operation failure.
func TestUpProfileAndClosedStream(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	profile := writeTemp(t, "p.json", `{"kind":"noctis-routing-profile","format":1,"name":"Home","routing":{"directDomains":["lan.example"]}}`)
	exec(t, "backup", "import", profile)
	out, _, cancel, done := startUp(t, "--profile", "Home", "Frankfurt")
	cancel()
	waitExit(t, done)
	if !strings.Contains(out.String(), "routing: rules · profile Home") {
		t.Errorf("header:\n%s", out.String())
	}
	closed := make(chan engine.Event)
	close(closed)
	e := &env{out: &strings.Builder{}, errw: &strings.Builder{}, cat: i18n.Default}
	r := &app.Running{Events: closed}
	err := e.follow(context.Background(), nil, r)
	var ce codedError
	if !errors.As(err, &ce) || ce.code != exitOperation {
		t.Errorf("closed stream: %v", err)
	}
}

func TestCodedError(t *testing.T) {
	if (codedError{code: 3}).Error() != "" {
		t.Error("a silent coded error has text")
	}
	inner := os.ErrClosed
	ce := codedError{code: 5, err: inner}
	if ce.Error() != inner.Error() || ce.Unwrap() != inner {
		t.Error("codedError does not wrap")
	}
}

func TestErrString(t *testing.T) {
	if errString(nil) != "exit status 0" || errString(os.ErrClosed) == "" {
		t.Error("errString")
	}
}

// `noctis stop` from another shell ends an `up`: the owner prints who asked
// and exits 0; the asker sees it stopped.
func TestStopCommand(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	if _, errw, code := exec(t, "stop"); code != exitError || !strings.Contains(errw, "no live session") {
		t.Errorf("nothing to stop: exit %d, stderr %q", code, errw)
	}
	out, errw, _, done := startUp(t, "Frankfurt")
	sout, serr, code := exec(t, "stop")
	if code != exitOK || !strings.Contains(sout, "stopped (owner pid") {
		t.Errorf("stop: exit %d, out %q, stderr %q", code, sout, serr)
	}
	if code := waitExit(t, done); code != exitOK {
		t.Errorf("up after stop: exit %d", code)
	}
	if !strings.Contains(errw.String(), "stopped at the request of pid") {
		t.Errorf("owner stderr:\n%s", errw.String())
	}
	_ = out
	if o, _, _ := exec(t, "status"); !strings.Contains(o, "No sessions") {
		t.Errorf("status after stop: %q", o)
	}
	// JSON on both sides.
	out, _, _, done = startUp(t, "--json", "Frankfurt")
	sout, _, code = exec(t, "stop", "--json")
	if code != exitOK || !strings.Contains(sout, `"outcome": "stopped"`) {
		t.Errorf("stop --json: exit %d, out %q", code, sout)
	}
	waitExit(t, done)
	if !strings.Contains(out.String(), `"requestedBy"`) {
		t.Errorf("owner json:\n%s", out.String())
	}
	// An owner that never answers: unknown outcome, exit 7, no kill.
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "deaf0000-0000-4000-8000-000000000000", Surface: "system", Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, serr, code := exec(t, "stop", "--timeout", "300ms"); code != exitUnknown || !strings.Contains(serr, "did not answer") {
		t.Errorf("deaf: exit %d, stderr %q", code, serr)
	}
	if _, _, code := exec(t, "stop", "--session", "nope"); code != exitError {
		t.Errorf("unknown session: exit %d", code)
	}
	// An owner that accepts and never finishes: exit 7 with the accepted
	// line; a second asker is refused: exit 5.
	if err := reg.Write(&observe.Record{SessionID: "slow0000-0000-4000-8000-000000000000", Surface: "system", Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	go control.Open(rootPath(t, dirOut, "run"), "slow0000-0000-4000-8000-000000000000").Watch(wctx, os.Getpid(), func(control.Request) {})
	sout, _, code = exec(t, "stop", "--session", "slow", "--timeout", "600ms")
	if code != exitUnknown || !strings.Contains(sout, "has not finished yet") {
		t.Errorf("slow owner: exit %d, out %q", code, sout)
	}
	if _, serr, code := exec(t, "stop", "--session", "slow", "--timeout", "600ms"); code != exitOperation || !strings.Contains(serr, "already stopping") {
		t.Errorf("second asker: exit %d, stderr %q", code, serr)
	}
	// An interrupted asker is an operation failure with the reason.
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) {
		c, cancel := context.WithCancel(context.Background())
		cancel()
		return c, cancel
	}
	if _, serr, code := exec(t, "stop", "--session", "deaf"); code != exitOperation || !strings.Contains(serr, "context canceled") {
		t.Errorf("interrupted asker: exit %d, stderr %q", code, serr)
	}
	signalContext = old
	if _, _, code := exec(t, "stop", "extra"); code != exitUsage {
		t.Errorf("extra: exit %d", code)
	}
	var eb strings.Builder
	if code := run([]string{"stop", "--session", "deaf", "--timeout", "300ms", "--json"}, failWriter{}, &eb); code != exitUnknown {
		t.Errorf("json write on unknown: exit %d", code)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "stop"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

// The defaultMode setting is what `up` starts with when the command does not
// say; `noctis config` describes it as that.
func TestUpTakesTheDefaultMode(t *testing.T) {
	sandbox(t)
	useFakeNetworksetup(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "config", "set", "defaultMode", "2")
	out, errw, cancel, done := startUp(t, "Frankfurt")
	waitSays(t, out, "system proxy: the machine's")
	cancel()
	if code := waitExit(t, done); code != exitCancelled {
		t.Fatalf("exit %d, stderr %q", code, errw.String())
	}
	// The command's own word wins.
	out, _, cancel, done = startUp(t, "--system", "0", "Frankfurt")
	waitSays(t, out, "Ctrl+C stops the core")
	cancel()
	waitExit(t, done)
	if strings.Contains(out.String(), "system proxy: the machine's") {
		t.Errorf("--system 0 set the system proxy:\n%s", out.String())
	}
	// A mode this machine cannot run is refused, and the refusal says why it was
	// asked for: nothing on the command line did.
	exec(t, "config", "set", "defaultMode", "3")
	_, e, code := exec(t, "up", "Frankfurt")
	if code != exitOperation || !strings.Contains(e, "Mode 3 comes from the defaultMode setting. `noctis up --system 0` connects without it.") {
		t.Errorf("mode 3: exit %d, stderr %q", code, e)
	}
	if _, e, _ := exec(t, "up", "--system", "3", "Frankfurt"); strings.Contains(e, "defaultMode") {
		t.Errorf("an explicit mode blamed on the setting: %q", e)
	}
}

// waitSays waits until the output holds want: the header is written a line at a
// time, and seeing its first line is not seeing the last.
func waitSays(t *testing.T, out *syncWriter, want string) {
	t.Helper()
	waitFor(t, startLimit, want, func() bool { return strings.Contains(out.String(), want) })
}
