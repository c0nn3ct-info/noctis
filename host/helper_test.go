package main

// Shared test infrastructure.
//
// TestMain doubles as a fake proxy-core binary (the helper-process pattern
// from the os/exec docs): tests generate a tiny shell wrapper that re-execs
// the test binary with NOCTIS_FAKE_CORE=1, and point SINGBOX_BIN/XRAY_BIN/
// MIHOMO_BIN at it. The fake answers version probes and, in run mode, binds
// the SOCKS port injected into its config file so waitReady succeeds.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"noctis/internal/observe"
)

func TestMain(m *testing.M) {
	if os.Getenv("NOCTIS_FAKE_CORE") == "1" || isFakeCoreExe() {
		fakeCoreMain()
		return
	}
	// No test reaches this machine's broker or writes into its registry: a
	// test that wants either installs a fake of its own.
	defaultDialTUN, defaultOpenRegistry = dialTUN, openRegistry
	dialTUN = func() (tunConn, error) { return nil, errors.New("no broker in tests") }
	regDir, err := os.MkdirTemp("", "noctis-host-registry-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	openRegistry = func() (*observe.Registry, error) { return observe.Open(regDir), nil }
	// Starting a core asks 1.1.1.1 for the proxy server's address. Tests stay
	// off the network unless they swap the lookups themselves.
	directLookup = answeringDirectLookup
	code := m.Run()
	removeFakeCores()
	_ = os.RemoveAll(regDir)
	os.Exit(code)
}

// fakeCoreMain emulates a proxy core. Behavior is driven by the config file
// itself (extra keys pass through InjectPort untouched):
//
//	test_behavior: "" (bind socks port) | "nobind" (never bind) |
//	               "ignoreterm" (bind, ignore SIGTERM so stop() must SIGKILL) |
//	               "dieafterbind" (bind, then exit(7) on its own) |
//	               "exitbeforebind" (print test_log, exit(1) without binding)
//	test_log:      line printed to stdout and stderr after startup
//
// fakeTester emulates a `delay` tester instance: no inbound, a Clash API. The
// first outbound's test_delay picks the answer: "ok" (42ms), "timeout",
// "garbage" (not JSON), "zero" (a 200 with no delay), "exit" (log a fatal line
// and exit before the API is up), "noapi" (never serve), "noproxy" (the API
// answers but the proxy is not loaded yet, as mihomo does while it starts),
// "dieinload" (the API answers, then the core exits while loading the proxy),
// "hangup" (the delay request is cut off without an answer). A file named in
// NOCTIS_FAKE_QUERY_COPY receives the delay request's query.
func fakeTester(doc, exp map[string]any) {
	api, _ := exp["clash_api"].(map[string]any)
	addr, _ := api["external_controller"].(string)
	secret, _ := api["secret"].(string)
	behavior := ""
	if obs, ok := doc["outbounds"].([]any); ok && len(obs) > 0 {
		if m, ok := obs[0].(map[string]any); ok {
			behavior, _ = m["test_delay"].(string)
		}
	}
	serveFakeTester(addr, secret, behavior)
}

// fakeMihomoTester emulates a `delay` tester instance for mihomo: the Clash
// API sits at the top-level external-controller, and the test behavior is on
// the proxy named proxy-out.
func isFakeMihomoTester(doc map[string]any) bool {
	proxies, _ := doc["proxies"].([]any)
	for _, v := range proxies {
		if m, ok := v.(map[string]any); ok && m["name"] == delayTag {
			_, ok := m["test_delay"]
			return ok
		}
	}
	return false
}

func fakeMihomoTester(doc map[string]any) {
	addr, _ := doc["external-controller"].(string)
	secret, _ := doc["secret"].(string)
	behavior := ""
	if proxies, ok := doc["proxies"].([]any); ok {
		for _, v := range proxies {
			if m, ok := v.(map[string]any); ok && m["name"] == delayTag {
				behavior, _ = m["test_delay"].(string)
			}
		}
	}
	serveFakeTester(addr, secret, behavior)
}

func serveFakeTester(addr, secret, behavior string) {
	switch behavior {
	case "exit":
		fmt.Fprintln(os.Stderr, "FATAL[0000] start service: tester refused")
		os.Exit(1)
	case "noapi":
		time.Sleep(30 * time.Second)
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"version":"fake"}`)
			return
		}
		if r.URL.Path == "/proxies/"+delayTag {
			if behavior == "dieinload" {
				fmt.Fprintln(os.Stderr, "FATAL[0000] load proxy: tester refused")
				os.Exit(1)
			}
			if behavior == "noproxy" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"resource not found"}`)
				return
			}
			fmt.Fprint(w, `{"name":"proxy-out"}`)
			return
		}
		if p := os.Getenv("NOCTIS_FAKE_QUERY_COPY"); p != "" {
			_ = os.WriteFile(p, []byte(r.URL.RawQuery), 0o600)
		}
		switch behavior {
		case "hangup":
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				c.Close()
			}
		case "timeout":
			fmt.Fprintln(os.Stderr, "ERROR[0003] outbound/hysteria2[proxy-out]: handshake timed out")
			w.WriteHeader(http.StatusGatewayTimeout)
			fmt.Fprint(w, `{"message":"Timeout"}`)
		case "refused":
			fmt.Fprintln(os.Stderr, "ERROR[0001] connection refused by peer")
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"message":"An error occurred in the delay test"}`)
		case "garbage":
			fmt.Fprint(w, "not json")
		case "zero":
			fmt.Fprint(w, `{}`)
		default:
			fmt.Fprintf(w, `{"delay":42,"url":%q}`, r.URL.Query().Get("url"))
		}
	})
	_ = http.ListenAndServe(addr, mux)
}

// fakeSocks answers one SOCKS5 CONNECT (no auth) and splices the connection
// to the requested target, so a request through the fake core's port reaches
// a test server for real.
func fakeSocks(c net.Conn) {
	defer c.Close()
	buf := make([]byte, 262)
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	if _, err := io.ReadFull(c, buf[:buf[1]]); err != nil {
		return
	}
	_, _ = c.Write([]byte{5, 0})
	if _, err := io.ReadFull(c, buf[:4]); err != nil {
		return
	}
	var host string
	switch buf[3] {
	case 1:
		if _, err := io.ReadFull(c, buf[:4]); err != nil {
			return
		}
		host = net.IP(buf[:4]).String()
	case 3:
		if _, err := io.ReadFull(c, buf[:1]); err != nil {
			return
		}
		n := int(buf[0])
		if _, err := io.ReadFull(c, buf[:n]); err != nil {
			return
		}
		host = string(buf[:n])
	default:
		return
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	port := int(buf[0])<<8 | int(buf[1])
	up, err := net.Dial("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(up, c) }()
	_, _ = io.Copy(c, up)
}

// setTempDir points os.TempDir at dir for the test: TMPDIR on unix, TMP and
// TEMP on Windows, which reads those instead.
func setTempDir(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", dir)
		t.Setenv("TEMP", dir)
		return
	}
	t.Setenv("TMPDIR", dir)
}

// underAFile is a path no directory can be made at on any OS: one under a
// regular file.
func underAFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, "nope")
}

// quickExit is a child that exits 0 at once on every OS: the test binary
// running no tests.
func quickExit(t *testing.T) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exec.Command(exe, "-test.run=^$")
}

// fakeCoreName is the name a fake core runs under where it cannot be a shell
// script (Windows): the test binary itself, linked under this name.
const fakeCoreName = "fake-core.exe"

func isFakeCoreExe() bool {
	exe, err := os.Executable()
	return err == nil && filepath.Base(exe) == fakeCoreName
}

// fakeCoreVersion is the version the fake core answers: the script passes it in
// NOCTIS_FAKE_VERSION; fake-core.exe reads it from the file beside it.
func fakeCoreVersion() string {
	if v := os.Getenv("NOCTIS_FAKE_VERSION"); v != "" {
		return v
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(exe + ".version")
	return string(b)
}

func fakeCoreMain() {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "version" || args[0] == "-v") {
		fmt.Printf("fake core version %s (test)\n", fakeCoreVersion())
		return
	}
	var cfgPath string
	for i, a := range args {
		if (a == "-c" || a == "-f") && i+1 < len(args) {
			cfgPath = args[i+1]
		}
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		os.Exit(3)
	}
	// A test that wants to read a config the helper deletes after the run
	// names a file for a copy.
	if p := os.Getenv("NOCTIS_FAKE_CONFIG_COPY"); p != "" {
		_ = os.WriteFile(p, raw, 0o600)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		if yerr := yaml.Unmarshal(raw, &doc); yerr != nil {
			os.Exit(3)
		}
	}
	if exp, ok := doc["experimental"].(map[string]any); ok && doc["inbounds"] == nil {
		fakeTester(doc, exp)
		return
	}
	if isFakeMihomoTester(doc) {
		fakeMihomoTester(doc)
		return
	}
	behavior, _ := doc["test_behavior"].(string)
	if behavior == "ignoreterm" {
		// os.Interrupt is how CTRL_BREAK reaches a Go process on Windows.
		signal.Ignore(syscall.SIGTERM, os.Interrupt)
	}
	if line, _ := doc["test_log"].(string); line != "" {
		fmt.Fprintln(os.Stdout, line)
		fmt.Fprintln(os.Stderr, line)
	}
	if behavior == "exitbeforebind" {
		os.Exit(1)
	}
	if behavior != "nobind" {
		port := 0
		if ibs, ok := doc["inbounds"].([]any); ok {
			for _, ib := range ibs {
				if m, ok := ib.(map[string]any); ok {
					if p, ok := m["listen_port"].(float64); ok && p > 0 {
						port = int(p)
					}
					// xray names it `port`.
					if p, ok := m["port"].(float64); ok && p > 0 {
						port = int(p)
					}
				}
			}
		}
		if port == 0 {
			os.Exit(4)
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			os.Exit(5)
		}
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				if behavior == "socks" {
					go fakeSocks(c)
					continue
				}
				c.Close()
			}
		}()
		if behavior == "dieafterbind" {
			time.Sleep(300 * time.Millisecond)
			os.Exit(7)
		}
	}
	time.Sleep(30 * time.Second) // parked until SIGTERM / SIGKILL
}

// stashVersionCache swaps in an empty version cache for the test and restores
// the previous one afterwards.
func stashVersionCache(t *testing.T) {
	t.Helper()
	versionCacheMu.Lock()
	saved := versionCache
	versionCache = map[string]*versionEntry{}
	versionCacheMu.Unlock()
	t.Cleanup(func() {
		versionCacheMu.Lock()
		versionCache = saved
		versionCacheMu.Unlock()
	})
}

func seedVersion(t *testing.T, id, v string) {
	t.Helper()
	done := make(chan struct{})
	close(done)
	versionCacheMu.Lock()
	versionCache[id] = &versionEntry{done: done, val: v}
	versionCacheMu.Unlock()
}

type testEvent struct {
	name    string
	payload any
}

// collectNotify returns a notifyFn that records events on a buffered channel.
func collectNotify() (notifyFn, chan testEvent) {
	ch := make(chan testEvent, 256)
	return func(name string, payload any) {
		select {
		case ch <- testEvent{name, payload}:
		default:
		}
	}, ch
}

func waitEvent(t *testing.T, ch chan testEvent, name string, timeout time.Duration) testEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.name == name {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q event", name)
		}
	}
}

// waitLogLine waits for a log event whose payload line matches want. The
// helper emits its own log events (e.g. the picked bind interface), so a plain
// waitEvent(…, "log") can hand back a line the caller never asked about.
func waitLogLine(t *testing.T, ch chan testEvent, want string, timeout time.Duration) testEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.name != "log" {
				continue
			}
			if m, ok := ev.payload.(map[string]any); ok && m["line"] == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for log line %q", want)
		}
	}
}

// socksConfig is a minimal sing-box style config the fake core understands.
func socksConfig(extra map[string]any) []byte {
	doc := map[string]any{
		"inbounds": []any{
			map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": 0},
		},
		"outbounds": []any{
			map[string]any{"type": "vless", "tag": "proxy-out"},
		},
	}
	for k, v := range extra {
		doc[k] = v
	}
	raw, _ := json.Marshal(doc)
	return raw
}
