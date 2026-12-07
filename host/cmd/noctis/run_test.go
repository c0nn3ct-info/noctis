package main

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/observe"
)

func TestRunCommand(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	out, errw, code := exec(t, append([]string{"run", "--"}, childCommand(t, []string{"/bin/sh", "-c", `echo "via $http_proxy and $all_proxy"`}, "expand", "via $http_proxy and $all_proxy", "0")...)...)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	if !strings.Contains(out, "via http://127.0.0.1:") || !strings.Contains(out, "and socks5h://127.0.0.1:") {
		t.Errorf("stdout = %q", out)
	}
	if !strings.Contains(errw, "Frankfurt · sing-box · http://127.0.0.1:") || !strings.Contains(errw, "the command's environment is set") {
		t.Errorf("stderr = %q", errw)
	}
	// The command's exit code is the command's.
	if _, _, code := exec(t, append([]string{"run", "--server", "Frankfurt", "--"}, childCommand(t, []string{"/bin/sh", "-c", "exit 4"}, "expand", "", "4")...)...); code != 4 {
		t.Errorf("exit 4 -> %d", code)
	}
	// Without `--` the first non-flag word starts the command.
	if _, _, code := exec(t, append([]string{"run"}, childCommand(t, []string{"/bin/sh", "-c", "true"}, "true")...)...); code != exitOK {
		t.Errorf("no --: %d", code)
	}
	if _, _, code := exec(t, "run", "--nope", "--", "/bin/sh"); code != exitUsage {
		t.Errorf("bad flag: %d", code)
	}
	if o, _, _ := exec(t, "status"); !strings.Contains(o, "No sessions") {
		t.Errorf("status after run: %q", o)
	}
}

// `noctis stop` from another shell during `run`: on unix the command gets
// SIGINT and `run` exits with its 130; on Windows the command's job is ended
// at once (exit 1, a killed command's) and `run` says who asked.
func TestRunStoppedByCommand(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	errw := &syncWriter{}
	done := make(chan int, 1)
	go func() {
		done <- run(append([]string{"run", "--server", "Frankfurt", "--"}, childCommand(t, []string{"/bin/sleep", "30"}, "sleep", "30")...), &syncWriter{}, errw)
	}()
	deadline := time.Now().Add(8 * time.Second)
	for !strings.Contains(errw.String(), "the command's environment is set") {
		if time.Now().After(deadline) {
			t.Fatalf("run never became ready: %q", errw.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sout, serr, code := exec(t, "stop"); code != exitOK || !strings.Contains(sout, "stopped (owner pid") {
		t.Fatalf("stop: exit %d, out %q, stderr %q", code, sout, serr)
	}
	want, ended := 130, false
	if runtime.GOOS == "windows" {
		want, ended = 1, true
	}
	if code := waitExit(t, done); code != want {
		t.Errorf("run after stop: exit %d, want %d", code, want)
	}
	if got := strings.Contains(errw.String(), "the command was ended at the request of pid"); got != ended {
		t.Errorf("stderr says the command was ended: %v, want %v:\n%s", got, ended, errw.String())
	}
}

func TestRunFailures(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	if _, errw, code := exec(t, "run"); code != exitUsage || !strings.Contains(errw, "after --") {
		t.Errorf("no command: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, append([]string{"run", "--"}, childCommand(t, []string{"/bin/sh", "-c", "true"}, "true")...)...); code != exitError || !strings.Contains(errw, "noctis use") {
		t.Errorf("no server: exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "run", "--server", "Frankfurt", "--", "/definitely/missing"); code != exitOperation {
		t.Errorf("missing command: exit %d", code)
	}
	// A core that dies mid-command is said on stderr; a core that has to be
	// killed afterwards too. The command's result stands.
	t.Setenv("NOCTIS_FAKE_MODE", "exit-after-ready")
	if _, errw, code := exec(t, append([]string{"run", "--server", "Frankfurt", "--"}, childCommand(t, []string{"/bin/sleep", "1"}, "sleep", "1")...)...); code != exitOK || !strings.Contains(errw, "sing-box exited on its own") {
		t.Errorf("core died: exit %d, stderr %q", code, errw)
	}
	t.Setenv("NOCTIS_FAKE_MODE", "ignore-term")
	if _, errw, code := exec(t, append([]string{"run", "--server", "Frankfurt", "--"}, childCommand(t, []string{"/bin/sh", "-c", "true"}, "true")...)...); code != exitOK || !strings.Contains(errw, "was killed") {
		t.Errorf("stubborn core: exit %d, stderr %q", code, errw)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, append([]string{"run", "--"}, childCommand(t, []string{"/bin/sh", "-c", "true"}, "true")...)...); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

func TestEnvCommand(t *testing.T) {
	sandbox(t)
	// Nothing live: an error, not an export of nothing.
	if _, errw, code := exec(t, "env"); code != exitError || !strings.Contains(errw, "no live session") {
		t.Errorf("none: exit %d, stderr %q", code, errw)
	}
	// --unset needs no session at all.
	out, _, code := exec(t, "env", "--unset")
	if code != exitOK || !strings.HasPrefix(out, envUnsetPrefix()) || strings.Contains(out, "export") {
		t.Errorf("unset: exit %d, out %q", code, out)
	}
	if _, _, code := exec(t, "env", "--unset", "--shell", "zsh"); code != exitUsage {
		t.Errorf("unknown shell on unset: exit %d", code)
	}
	// A live session: our own pid owns the record.
	dirOut, _, _ := exec(t, "paths", "--json")
	runDir := rootPath(t, dirOut, "run")
	reg := observe.Open(runDir)
	write := func(id string, port int) {
		if err := reg.Write(&observe.Record{SessionID: id, Surface: "system", Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active,
			Endpoints: []compile.Endpoint{{Tag: "m", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: port}}, StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	write("aaaa0000-0000-4000-8000-000000000000", 1080)
	out, _, code = exec(t, "env")
	wantHTTP, wantSOCKS := "export http_proxy='http://127.0.0.1:1080'", "export ALL_PROXY='socks5h://127.0.0.1:1080'"
	if runtime.GOOS == "windows" {
		wantHTTP, wantSOCKS = "$env:http_proxy = 'http://127.0.0.1:1080'", "$env:all_proxy = 'socks5h://127.0.0.1:1080'"
	}
	if code != exitOK || !strings.Contains(out, wantHTTP) || !strings.Contains(out, wantSOCKS) {
		t.Errorf("default shell: exit %d, out %q", code, out)
	}
	out, _, _ = exec(t, "env", "--shell", "fish")
	if !strings.Contains(out, "set -gx http_proxy 'http://127.0.0.1:1080'") {
		t.Errorf("fish: %q", out)
	}
	if _, errw, code := exec(t, "env", "--shell", "zsh"); code != exitUsage || !strings.Contains(errw, "unknown shell") {
		t.Errorf("unknown shell: exit %d, stderr %q", code, errw)
	}
	// Two live sessions need --session.
	write("bbbb0000-0000-4000-8000-000000000000", 2080)
	if _, errw, code := exec(t, "env"); code != exitError || !strings.Contains(errw, "--session") {
		t.Errorf("two: exit %d, stderr %q", code, errw)
	}
	out, _, code = exec(t, "env", "--session", "bbbb")
	if code != exitOK || !strings.Contains(out, "127.0.0.1:2080") {
		t.Errorf("by prefix: exit %d, out %q", code, out)
	}
	if _, _, code := exec(t, "env", "--session", "cccc"); code != exitError {
		t.Errorf("unknown session: exit %d", code)
	}
	// A record with no listeners has nothing to export.
	if err := reg.Write(&observe.Record{SessionID: "cccc0000-0000-4000-8000-000000000000", Surface: "system", Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active}); err != nil {
		t.Fatal(err)
	}
	if _, errw, code := exec(t, "env", "--session", "cccc"); code != exitError || !strings.Contains(errw, "no http or socks listener") {
		t.Errorf("no endpoints: exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "env", "extra"); code != exitUsage {
		t.Errorf("extra: exit %d", code)
	}
	var eb strings.Builder
	if code := run([]string{"env", "--unset"}, failWriter{}, &eb); code != exitError {
		t.Errorf("unset write failure: exit %d", code)
	}
	if code := run([]string{"env", "--session", "aaaa"}, failWriter{}, &eb); code != exitError {
		t.Errorf("write failure: exit %d", code)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "env"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

// rootPath reads one directory root out of `paths --json`.
func rootPath(t *testing.T, pathsJSON, name string) string {
	t.Helper()
	var paths struct{ Roots []struct{ Name, Path string } }
	if err := jsonUnmarshal(pathsJSON, &paths); err != nil {
		t.Fatal(err)
	}
	for _, r := range paths.Roots {
		if r.Name == name {
			return r.Path
		}
	}
	t.Fatalf("no %s root", name)
	return ""
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// A mode-3 session's only listener is the capture's credentialed upstream: env
// exports nothing for it, removes what a shell may still carry, and says why.
func TestEnvInModeThree(t *testing.T) {
	sandbox(t)
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "dddd0000-0000-4000-8000-000000000000", Surface: "system", Mode: 3,
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1,
		Endpoints: []compile.Endpoint{{Tag: "upstream-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 41001}}}); err != nil {
		t.Fatal(err)
	}
	out, errw, code := exec(t, "env")
	if code != exitOK || !strings.HasPrefix(out, envUnsetPrefix()) || strings.Contains(out, "export") || strings.Contains(out, "41001") {
		t.Errorf("mode-3 env: exit %d, out %q", code, out)
	}
	if !strings.Contains(errw, "mode 3 captures the whole machine; no proxy variables are needed") {
		t.Errorf("stderr = %q", errw)
	}
	unset, _, _ := exec(t, "env", "--unset")
	if out != unset {
		t.Errorf("mode-3 env is not the unset script:\n%q\n%q", out, unset)
	}
}

func TestDefaultEnvShell(t *testing.T) {
	for goos, want := range map[string]string{"windows": "powershell", "darwin": "sh", "linux": "sh"} {
		if got := defaultEnvShell(goos); got != want {
			t.Errorf("defaultEnvShell(%q) = %q, want %q", goos, got, want)
		}
	}
}

func envUnsetPrefix() string {
	if runtime.GOOS == "windows" {
		return "Remove-Item Env:HTTP_PROXY"
	}
	return "unset HTTP_PROXY"
}
