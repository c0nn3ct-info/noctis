package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/runtimefs"
)

// failWriter is a stdout that has gone away — a closed pipe, a full disk.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("pipe is gone") }

// sandbox points the directory roots at a temp directory, so a test never
// touches the real store and a machine with no HOME still runs the suite.
func sandbox(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	return home
}

// exec runs the CLI and returns stdout, stderr and the exit code.
func exec(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errw strings.Builder
	code := run(args, &out, &errw)
	return out.String(), errw.String(), code
}

func TestUsageOnNoArguments(t *testing.T) {
	out, _, code := exec(t)
	if code != exitOK {
		t.Errorf("exit = %d", code)
	}
	for _, want := range []string{"noctis", "paths", "version", "--json"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage is missing %q:\n%s", want, out)
		}
	}
	// Nothing in the usage screen may render as an unresolved catalog key.
	if strings.Contains(out, "[cli.") || strings.Contains(out, "[cmd.") {
		t.Errorf("unresolved catalog key in usage:\n%s", out)
	}
}

func TestHelpFlags(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		out, _, code := exec(t, flag)
		if code != exitOK || !strings.Contains(out, "Commands:") {
			t.Errorf("%s: exit %d, out %q", flag, code, out)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	for _, flag := range []string{"-V", "--version"} {
		out, _, code := exec(t, flag)
		if code != exitOK || strings.TrimSpace(out) == "" {
			t.Errorf("%s: exit %d, out %q", flag, code, out)
		}
	}
}

func TestVersionCommand(t *testing.T) {
	out, _, code := exec(t, "version")
	if code != exitOK || !strings.HasPrefix(out, "noctis ") {
		t.Fatalf("exit %d, out %q", code, out)
	}
	out, _, code = exec(t, "version", "--json")
	if code != exitOK {
		t.Fatalf("exit %d, err %q", code, out)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	for _, key := range []string{"version", "platform", "go"} {
		if got[key] == "" {
			t.Errorf("missing %q in %v", key, got)
		}
	}
}

func TestPathsCommand(t *testing.T) {
	home := sandbox(t)
	out, _, code := exec(t, "paths")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, home) {
		t.Errorf("paths did not point at the sandbox:\n%s", out)
	}
	for _, want := range []string{"data", "state", "run"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing the %s root:\n%s", want, out)
		}
	}
}

func TestPathsJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "paths", "--json")
	if code != exitOK {
		t.Fatalf("exit %d, out %q", code, out)
	}
	var got struct {
		Roots []struct {
			Name, Path, Description string
		}
		RunFellBack bool
		Note        string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if len(got.Roots) != 3 {
		t.Fatalf("got %d roots", len(got.Roots))
	}
}

// The global flag is accepted on either side of the command name.
func TestGlobalJSONBeforeCommand(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "--json", "paths")
	if code != exitOK || !strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("exit %d, out %q", code, out)
	}
}

func TestUnknownCommand(t *testing.T) {
	out, errw, code := exec(t, "nope")
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errw, "unknown command nope") {
		t.Errorf("stderr = %q", errw)
	}
	// The usage screen goes to stderr with the error, not to stdout, so a
	// script's stdout stays empty on failure.
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errw, "Commands:") {
		t.Errorf("stderr has no usage screen: %q", errw)
	}
}

func TestUnknownGlobalOption(t *testing.T) {
	_, errw, code := exec(t, "--nope", "paths")
	if code != exitUsage || !strings.Contains(errw, "--nope") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestUnknownCommandOption(t *testing.T) {
	sandbox(t)
	_, errw, code := exec(t, "paths", "--nope")
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errw, "nope") {
		t.Errorf("stderr = %q", errw)
	}
}

func TestExtraArguments(t *testing.T) {
	sandbox(t)
	_, errw, code := exec(t, "paths", "extra")
	if code != exitUsage || !strings.Contains(errw, "extra") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestLocaleOption(t *testing.T) {
	sandbox(t)
	// Both spellings, and an unknown locale falls back instead of failing.
	for _, args := range [][]string{
		{"--locale", "en", "paths"},
		{"--locale=en", "paths"},
		{"--locale", "xx", "paths"},
	} {
		if _, errw, code := exec(t, args...); code != exitOK {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
}

func TestLocaleOptionNeedsValue(t *testing.T) {
	_, errw, code := exec(t, "--locale")
	if code != exitUsage || !strings.Contains(errw, "locale") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

// `--` ends the global options; whatever follows is the command.
func TestDoubleDashEndsGlobals(t *testing.T) {
	_, errw, code := exec(t, "--", "nope")
	if code != exitUsage || !strings.Contains(errw, "unknown command nope") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	// A bare `--` with nothing after it is the usage screen, not a crash.
	if out, _, code := exec(t, "--"); code != exitOK || !strings.Contains(out, "Commands:") {
		t.Errorf("bare --: exit %d", code)
	}
}

// A lone `-` is an argument (stdin, by convention), not an option.
func TestBareDashIsAnArgument(t *testing.T) {
	_, errw, code := exec(t, "-")
	if code != exitUsage || !strings.Contains(errw, "unknown command -") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

// A machine with no HOME cannot have a data directory, and the command says so
// instead of panicking.
func TestPathsWithoutAHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	_, errw, code := exec(t, "paths")
	if code != exitError {
		t.Errorf("exit = %d, want %d", code, exitError)
	}
	if !strings.HasPrefix(errw, "noctis: ") {
		t.Errorf("stderr = %q", errw)
	}
}

// Help must work on a machine where the data directory cannot be created — the
// app is opened lazily for exactly this reason.
func TestHelpWithoutAHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if out, _, code := exec(t, "--help"); code != exitOK || !strings.Contains(out, "Commands:") {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestEmitReportsWriteFailure(t *testing.T) {
	if err := emit(failWriter{}, map[string]string{"a": "b"}); err == nil {
		t.Fatal("want the write failure")
	}
}

// A stdout that has gone away surfaces as an error exit, not a silent success.
func TestCommandWriteFailure(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	if code := run([]string{"paths", "--json"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d, want %d", code, exitError)
	}
	if code := run([]string{"version", "--json"}, failWriter{}, &errw); code != exitError {
		t.Errorf("version: exit = %d, want %d", code, exitError)
	}
}

func TestUsageErrorUnwraps(t *testing.T) {
	base := errors.New("inner")
	if !errors.Is(usageError{base}, base) {
		t.Error("usageError must unwrap to its cause")
	}
}

// On a Linux box with no usable XDG_RUNTIME_DIR the registry lives somewhere
// other than the convention names, and `paths` says so in plain text.
func TestPathsPrintsRuntimeFallbackNote(t *testing.T) {
	home := sandbox(t)
	old := osEnv
	osEnv = func() runtimefs.Env {
		env := old()
		env.GOOS = "linux"
		return env
	}
	t.Cleanup(func() { osEnv = old })

	out, _, code := exec(t, "paths")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "XDG_RUNTIME_DIR") {
		t.Errorf("no fallback note:\n%s", out)
	}
	if !strings.Contains(out, filepath.Join(home, "state")) {
		t.Errorf("run root is not under state:\n%s", out)
	}
}

func TestVersionRejectsExtraArguments(t *testing.T) {
	if _, errw, code := exec(t, "version", "extra"); code != exitUsage || !strings.Contains(errw, "extra") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

// main() is one line, and it is the line that decides what the shell sees.
func TestMainWiresArgsAndExitCode(t *testing.T) {
	sandbox(t)
	oldArgs, oldExit := os.Args, exit
	t.Cleanup(func() { os.Args, exit = oldArgs, oldExit })

	var got int
	exit = func(code int) { got = code }
	os.Args = []string{"noctis", "nope"}
	main()
	if got != exitUsage {
		t.Errorf("exit code = %d, want %d", got, exitUsage)
	}
}
