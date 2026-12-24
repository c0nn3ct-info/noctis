package main

import (
	"encoding/json"
	"noctis/internal/app"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/i18n"
)

// useFakeNetworksetup points the mode-2 backend at the test binary's fake
// networksetup, so a real `up --system 2` and `proxy` touch a file, not the
// machine. macOS only — that is the only backend so far.
func useFakeNetworksetup(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the system-proxy backend is macOS only so far")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "networksetup")
	// A binary built with -race sleeps for a second as it exits, and one session
	// runs this one dozens of times.
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nGORACE=atexit_sleep_ms=0 NOCTIS_FAKE_NETWORKSETUP=1 NOCTIS_NETWORKSETUP_STATE="+dir+"/state exec "+exe+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOCTIS_NETWORKSETUP", wrapper)
	return dir
}

func TestProxyCommand(t *testing.T) {
	sandbox(t)
	useFakeNetworksetup(t)
	out, errw, code := exec(t, "proxy")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	if !strings.Contains(out, "System proxy via networksetup") || !strings.Contains(out, "Wi-Fi") || !strings.Contains(out, "direct") {
		t.Errorf("proxy:\n%s", out)
	}
	// A preview at a port.
	out, _, code = exec(t, "proxy", "--port", "3128")
	if code != exitOK || !strings.Contains(out, "Mode 2 at port 3128 would set") || !strings.Contains(out, "http 127.0.0.1:3128") {
		t.Errorf("preview:\n%s", out)
	}
	out, _, code = exec(t, "proxy", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var st struct {
		Capabilities struct {
			Supported bool
			Backend   string
		}
		Baseline struct{ Services []struct{ Name string } }
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || !st.Capabilities.Supported || len(st.Baseline.Services) != 2 {
		t.Errorf("json: %+v (%v)", st, err)
	}
	if _, _, code := exec(t, "proxy", "extra"); code != exitUsage {
		t.Errorf("extra: exit %d", code)
	}
	var eb strings.Builder
	if code := run([]string{"proxy"}, failWriter{}, &eb); code != exitError {
		t.Errorf("write failure: exit %d", code)
	}
	if code := run([]string{"proxy", "--json"}, failWriter{}, &eb); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
}

func TestUpSystem2RoundTrip(t *testing.T) {
	sandbox(t)
	useFakeNetworksetup(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	out, errw, cancel, done := startUp(t, "--system", "2", "Frankfurt")
	// While it runs, the machine points at the session's port.
	waitSays(t, out, "system proxy: the machine's")
	pout, _, _ := exec(t, "proxy")
	if !strings.Contains(pout, "http 127.0.0.1:") {
		t.Errorf("machine not applied while up:\n%s", pout)
	}
	if st, _, _ := exec(t, "status"); !strings.Contains(st, "Frankfurt") {
		t.Errorf("status:\n%s", st)
	}
	cancel()
	if code := waitExit(t, done); code != exitCancelled {
		t.Fatalf("exit %d, stderr %q", code, errw.String())
	}
	// Put back on stop.
	pout, _, _ = exec(t, "proxy")
	if strings.Contains(pout, "http 127.0.0.1:") || !strings.Contains(pout, "direct") {
		t.Errorf("machine not restored after stop:\n%s", pout)
	}
	if _, _, code := exec(t, "up", "--system", "9", "Frankfurt"); code != exitUsage {
		t.Errorf("bad system mode: exit %d", code)
	}
}

func TestRecoverCommand(t *testing.T) {
	sandbox(t)
	dir := useFakeNetworksetup(t)
	// Nothing to recover.
	if o, _, code := exec(t, "recover"); code != exitOK || !strings.Contains(o, "Nothing to recover") {
		t.Errorf("empty: exit %d, out %q", code, o)
	}
	// Forge a stuck journal from a dead owner, with the fake machine still
	// pointing where the journal says it applied.
	stateFile := filepath.Join(dir, "state")
	if err := os.WriteFile(stateFile, []byte("Wi-Fi\t127.0.0.1|3128|1\nUSB LAN\t|0|0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, "dead-1", 9999999, "127.0.0.1", 3128)
	// Preview.
	o, _, code := exec(t, "recover", "--preview")
	if code != exitOK || !strings.Contains(o, "would restore Wi-Fi") {
		t.Errorf("preview: exit %d, out %q", code, o)
	}
	// Recover for real.
	o, _, code = exec(t, "recover")
	if code != exitOK || !strings.Contains(o, "restored 1 services") {
		t.Errorf("recover: exit %d, out %q", code, o)
	}
	// The fake machine is back to direct, and the journal is gone.
	data, _ := os.ReadFile(stateFile)
	if strings.Contains(string(data), "3128|1") {
		t.Errorf("machine not restored: %s", data)
	}
	// A live owner is skipped, exit 0.
	writeJournal(t, "live-1", os.Getpid(), "127.0.0.1", 3128)
	if o, _, code := exec(t, "recover"); code != exitOK || !strings.Contains(o, "skipped, its owner is still running") {
		t.Errorf("live: exit %d, out %q", code, o)
	}
	if _, _, code := exec(t, "recover", "extra"); code != exitUsage {
		t.Errorf("extra: exit %d", code)
	}
	var eb strings.Builder
	if code := run([]string{"recover", "--json"}, failWriter{}, &eb); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
}

// writeJournal forges a mode-2 journal that applied Wi-Fi to server:port.
func writeJournal(t *testing.T, sessionID string, pid int, server string, port int) {
	t.Helper()
	dirOut, _, _ := exec(t, "paths", "--json")
	var paths struct{ Roots []struct{ Name, Path string } }
	if err := json.Unmarshal([]byte(dirOut), &paths); err != nil {
		t.Fatal(err)
	}
	state := ""
	for _, r := range paths.Roots {
		if r.Name == "state" {
			state = r.Path
		}
	}
	dir := filepath.Join(state, "journal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	j := map[string]any{
		"version": 1, "transactionID": "t", "sessionID": sessionID,
		"owner": map[string]any{"pid": pid, "startedAt": 1, "uid": os.Getuid()},
		"phase": "applied", "scope": "services", "generation": 1,
		"steps": []map[string]any{{
			"service": "Wi-Fi", "phase": "verified",
			"before": map[string]any{"name": "Wi-Fi", "id": "Wi-Fi", "web": map[string]any{}, "secureWeb": map[string]any{}, "socks": map[string]any{}},
			"after":  map[string]any{"name": "Wi-Fi", "id": "Wi-Fi", "web": map[string]any{"server": server, "port": port, "enabled": true}, "secureWeb": map[string]any{"server": server, "port": port, "enabled": true}, "socks": map[string]any{}},
		}},
	}
	data, _ := json.Marshal(j)
	if err := os.WriteFile(filepath.Join(dir, sessionID+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReapedKilled(t *testing.T) {
	in := []app.ReapResult{
		{SessionID: "a", Outcome: "killed"},
		{SessionID: "b", Outcome: "gone"},
		{SessionID: "c", Outcome: "preview"},
	}
	out := reapedKilled(in)
	if len(out) != 2 {
		t.Errorf("reapedKilled kept %d, want 2 (killed + preview)", len(out))
	}
}

// Every recovery outcome as it reads, and whether it fails the command. The
// component's outcomes cannot be produced without an installed component, and
// a conflict needs a machine changed under us, so the rendering is proved here.
func TestRenderRecover(t *testing.T) {
	cat := i18n.Default
	for _, tc := range []struct {
		name   string
		res    app.RecoverResult
		want   string
		toErr  bool
		failed bool
	}{
		{name: "session restored", res: app.RecoverResult{SessionID: "abcdefgh-1", Outcome: "restored", Restored: []string{"Wi-Fi"}}, want: "abcdefgh"},
		{name: "session conflicted", res: app.RecoverResult{SessionID: "abcdefgh-1", Outcome: "conflicted", Conflicts: []string{"Wi-Fi"}}, want: "changed by something else", failed: true},
		{name: "session skipped", res: app.RecoverResult{SessionID: "abcdefgh-1", Outcome: "skipped"}, want: "still running"},
		{name: "session preview", res: app.RecoverResult{SessionID: "abcdefgh-1", Outcome: "preview", Restored: []string{"Wi-Fi"}}, want: "would restore"},
		{name: "session failed", res: app.RecoverResult{SessionID: "abcdefgh-1", Outcome: "failed", Reason: "corrupt journal"}, want: "corrupt journal", toErr: true, failed: true},
		{name: "component restored", res: app.RecoverResult{Component: "privileged", Outcome: "restored", Restored: []string{"Wi-Fi", "Ethernet"}}, want: "restored 2 services"},
		{name: "component restored nothing", res: app.RecoverResult{Component: "privileged", Outcome: "restored"}, want: "nothing was left to recover"},
		{name: "component in grace", res: app.RecoverResult{Component: "privileged", Outcome: "restored", Recovering: true}, want: "network stays blocked until it does or its grace ends"},
		{name: "component conflicted", res: app.RecoverResult{Component: "privileged", Outcome: "conflicted", Conflicts: []string{"Wi-Fi"}, Reason: "1 of its journals could not be read"}, want: "could not be read", failed: true},
		{name: "component preview", res: app.RecoverResult{Component: "privileged", Outcome: "preview"}, want: "would be asked"},
		{name: "component failed", res: app.RecoverResult{Component: "privileged", Outcome: "failed", Reason: "connection refused"}, want: "connection refused", toErr: true, failed: true},
	} {
		got := renderRecover(cat, tc.res)
		if !strings.Contains(got.text, tc.want) {
			t.Errorf("%s: text = %q, want it to contain %q", tc.name, got.text, tc.want)
		}
		if got.toErr != tc.toErr || got.failed != tc.failed {
			t.Errorf("%s: toErr/failed = %v/%v, want %v/%v", tc.name, got.toErr, got.failed, tc.toErr, tc.failed)
		}
	}
	// An outcome neither side knows renders nothing rather than an empty line.
	if got := renderRecover(cat, app.RecoverResult{SessionID: "x", Outcome: "?"}); got.text != "" {
		t.Errorf("unknown session outcome = %+v", got)
	}
	if got := renderRecover(cat, app.RecoverResult{Component: "privileged", Outcome: "?"}); got.text != "" {
		t.Errorf("unknown component outcome = %+v", got)
	}
}
