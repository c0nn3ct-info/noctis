package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
)

// restoredModel is a program's last model that left through a restore.
type restoredModel struct{ tea.Model }

func (restoredModel) RestoredOnQuit() bool { return true }

// A quit that restored a blocked capture is said on the terminal the interface
// gives back: the machine changed after the frame stopped drawing it.
func TestUISaysARestoreOnTheWayOut(t *testing.T) {
	sandbox(t)
	withTTY(t, true, nil)
	runProgram = func(m tea.Model, _ <-chan os.Signal) (tea.Model, error) { return restoredModel{m}, nil }
	out, _, code := exec(t, "ui")
	if code != exitOK || !strings.Contains(out, "Network restored") {
		t.Errorf("exit %d, out %q", code, out)
	}
	runProgram = func(m tea.Model, _ <-chan os.Signal) (tea.Model, error) { return m, nil }
	if out, _, _ := exec(t, "ui"); strings.Contains(out, "Network restored") {
		t.Errorf("an ordinary quit said a restore: %q", out)
	}
}

// forcedModel is a program's last model that left by a quit forced while
// blocked.
type forcedModel struct{ tea.Model }

func (forcedModel) ForcedRestoreOnQuit() bool { return true }

// F9: a quit forced while blocked restored through the session's end, and the
// terminal the interface gives back says whether that stop went through:
// restored when it did, the failed restore otherwise, never nothing.
func TestUISaysHowAForcedQuitRestored(t *testing.T) {
	sandbox(t)
	withTTY(t, true, nil)
	runProgram = func(m tea.Model, _ <-chan os.Signal) (tea.Model, error) { return forcedModel{m}, nil }
	old := tunReleased
	t.Cleanup(func() { tunReleased = old })
	for _, c := range []struct {
		done bool
		err  error
		want string
	}{
		{true, nil, "Network restored"},
		{true, errors.New("eof"), "Restore failed"},
		{false, nil, "Restore failed"},
	} {
		tunReleased = func(*app.App) (bool, error) { return c.done, c.err }
		out, _, code := exec(t, "ui")
		if code != exitOK || !strings.Contains(out, c.want) {
			t.Errorf("released %v %v: exit %d, out %q", c.done, c.err, code, out)
		}
	}
	// Without a release seam the app's own answer is read: nothing ended here.
	tunReleased = old
	if out, _, _ := exec(t, "ui"); !strings.Contains(out, "Restore failed") {
		t.Errorf("a forced quit with no release: %q", out)
	}
}

// leftModel is a program that ended with its session still up.
type leftModel struct {
	tea.Model
	stopped *int
}

func (m leftModel) StopSession() { *m.stopped++ }

// However the interface ended, a session it left behind is stopped: a core that
// outlives it keeps the system proxy pointed at itself.
func TestUIStopsWhatItLeftBehind(t *testing.T) {
	for _, runErr := range []error{nil, errors.New("the terminal is gone")} {
		sandbox(t)
		withTTY(t, true, func(tea.Model) error { return nil })
		stopped := 0
		runProgram = func(m tea.Model, _ <-chan os.Signal) (tea.Model, error) { return leftModel{m, &stopped}, runErr }
		exec(t, "ui")
		if stopped != 1 {
			t.Errorf("ended with %v: the session was stopped %d times", runErr, stopped)
		}
	}
}
