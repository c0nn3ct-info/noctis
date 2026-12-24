package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/ui"
)

// withTTY stubs the terminal check and the program runner for a test, restoring
// them after.
func withTTY(t *testing.T, tty bool, run func(tea.Model) error) {
	t.Helper()
	oldOut, oldIn, oldRun := stdoutIsTTY, stdinIsTTY, runProgram
	stdoutIsTTY = func() bool { return tty }
	stdinIsTTY = func() bool { return tty }
	runProgram = func(m tea.Model, _ <-chan os.Signal) (tea.Model, error) { return m, run(m) }
	t.Cleanup(func() { stdoutIsTTY, stdinIsTTY, runProgram = oldOut, oldIn, oldRun })
}

func TestUINeedsTTY(t *testing.T) {
	sandbox(t)
	withTTY(t, false, func(tea.Model) error { return nil })
	if _, _, code := exec(t, "ui"); code != exitUsage {
		t.Errorf("non-tty exit %d, want %d", code, exitUsage)
	}
}

func TestUIRuns(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	var got tea.Model
	withTTY(t, true, func(m tea.Model) error { got = m; return nil })
	if _, _, code := exec(t, "ui"); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if _, ok := got.(ui.Model); !ok {
		t.Errorf("did not run a ui.Model, got %T", got)
	}
}

func TestUIProgramError(t *testing.T) {
	sandbox(t)
	withTTY(t, true, func(tea.Model) error { return errors.New("boom") })
	if _, _, code := exec(t, "ui"); code != exitError {
		t.Errorf("program error exit %d, want %d", code, exitError)
	}
}

func TestUIFlagsAndProfile(t *testing.T) {
	sandbox(t)
	withTTY(t, true, func(tea.Model) error { return nil })
	// Valid presentation flags parse and run.
	if _, _, code := exec(t, "ui", "--color", "never", "--glyphs", "ascii", "--theme", "light"); code != exitOK {
		t.Errorf("flags exit %d", code)
	}
	// --plain is the linear manager, not the interface: an end of input leaves
	// it, which is what a test's empty stdin is.
	withPlainInput(t, "")
	if _, _, code := exec(t, "ui", "--plain"); code != exitOK {
		t.Errorf("plain exit %d", code)
	}
	// An unknown flag is a usage error.
	if _, _, code := exec(t, "ui", "--nope"); code != exitUsage {
		t.Errorf("bad flag exit %d", code)
	}
}

func TestUIOpenFailure(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	withTTY(t, true, func(tea.Model) error { return nil })
	if _, _, code := exec(t, "ui"); code != exitError {
		t.Errorf("open failure exit %d", code)
	}
}

func TestUIResolveProfileFromConfig(t *testing.T) {
	sandbox(t)
	// A stored preference reaches the resolved profile through resolveProfile.
	exec(t, "config", "set", "glyphs", "ascii")
	ran := false
	withTTY(t, true, func(m tea.Model) error {
		ran = true
		if _, ok := m.(ui.Model); !ok {
			t.Errorf("not a ui.Model")
		}
		return nil
	})
	if _, _, code := exec(t, "ui"); code != exitOK || !ran {
		t.Errorf("exit %d ran %v", code, ran)
	}
}

func TestBareCommandLaunchesUI(t *testing.T) {
	sandbox(t)
	ran := false
	withTTY(t, true, func(tea.Model) error { ran = true; return nil })
	// No command, a terminal: the interface opens.
	if _, _, code := exec(t); code != exitOK || !ran {
		t.Errorf("bare noctis did not open the UI: exit %d ran %v", code, ran)
	}
}

func TestBareCommandNonTTYShowsUsage(t *testing.T) {
	sandbox(t)
	ran := false
	withTTY(t, false, func(tea.Model) error { ran = true; return nil })
	out, _, code := exec(t)
	if code != exitOK || ran {
		t.Errorf("bare noctis piped should show usage, not the UI: exit %d ran %v", code, ran)
	}
	if !strings.Contains(out, "Commands:") {
		t.Errorf("no usage shown:\n%s", out)
	}
}

// withPlainInput feeds the linear manager a script of answers.
func withPlainInput(t *testing.T, script string) {
	t.Helper()
	old := plainStdin
	plainStdin = strings.NewReader(script)
	t.Cleanup(func() { plainStdin = old })
}
