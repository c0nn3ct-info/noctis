package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/privileged"
)

// fakeTUN is a mode-3 capture the manager answers: each state read takes the
// next phase, and Retry and Restore return what they are given.
type fakeTUN struct {
	phases     []privileged.TUNPhase
	stateErr   error
	retryErr   error
	restoreErr error
	retries    int
	restores   int
	// watches is what the session's watcher reports, read by read; the last
	// one stays.
	watches []app.TUNWatch
}

func (f *fakeTUN) TUNState() (privileged.TUNInfo, error) {
	if f.stateErr != nil {
		return privileged.TUNInfo{}, f.stateErr
	}
	p := privileged.PhaseActive
	if len(f.phases) > 0 {
		p, f.phases = f.phases[0], f.phases[1:]
	}
	return privileged.TUNInfo{Phase: p}, nil
}

// TUNWatched answers from watches, one per read, when the fake has a watcher;
// without one the manager reads TUNState.
func (f *fakeTUN) TUNWatched() (app.TUNWatch, bool) {
	if len(f.watches) == 0 {
		return app.TUNWatch{}, false
	}
	w := f.watches[0]
	if len(f.watches) > 1 {
		f.watches = f.watches[1:]
	}
	return w, true
}

func (f *fakeTUN) RetryTUN() error {
	f.retries++
	return f.retryErr
}

func (f *fakeTUN) RestoreTUN() error {
	f.restores++
	return f.restoreErr
}

// plainWith is a manager reading the given answers, and what it printed.
func plainWith(answers ...string) (*plainUI, *bytes.Buffer) {
	var out bytes.Buffer
	in := ""
	if len(answers) > 0 {
		in = strings.Join(answers, "\n") + "\n"
	}
	return &plainUI{e: &env{out: &out, cat: i18n.Default}, in: bufio.NewReader(strings.NewReader(in)), out: &out}, &out
}

// A blocked capture in line mode is the TUI's surface as text: the sentence and
// two numbered choices. Retry goes at once; Restore asks first, and anything
// but yes keeps the block.
func TestPlainBlockedCapture(t *testing.T) {
	tun := &fakeTUN{phases: []privileged.TUNPhase{
		privileged.PhaseBlocked,    // first check: blocked
		privileged.PhaseBlocked,    // after a declined restore
		privileged.PhaseActive,     // after the retry
		privileged.PhaseRecovering, // the reader checks again
		privileged.PhaseBlocked,    // and again: blocked
	}}
	p, out := plainWith(
		"2", "n", // restore, declined
		"1",      // retry
		"c",      // check: recovering
		"c",      // check: blocked
		"2", "y", // restore, agreed
	)
	if !p.waitSession(tun) {
		t.Fatalf("the restore did not end the session:\n%s", out)
	}
	if tun.retries != 1 || tun.restores != 1 {
		t.Errorf("retries %d, restores %d", tun.retries, tun.restores)
	}
	for _, want := range []string{
		"Traffic is blocked: the capture stopped.", "1) Retry", "2) Restore network",
		"Restoring sends traffic outside the tunnel.", "Reconnecting to the privileged component…", "Network restored",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("line mode lacks %q:\n%s", want, out)
		}
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("line mode emitted a control sequence:\n%q", out)
	}
}

// A restore that kept the filter says so and names `noctis recover`; a failed
// retry says why; going back and Enter end the wait without a restore.
func TestPlainBlockedFailures(t *testing.T) {
	tun := &fakeTUN{
		phases:     []privileged.TUNPhase{privileged.PhaseBlocked, privileged.PhaseBlocked, privileged.PhaseBlocked},
		restoreErr: fmt.Errorf("%w: the anchor would not flush", privileged.ErrRestoreFailed),
		retryErr:   errors.New("capture core exited"),
	}
	p, out := plainWith("2", "y", "1", "", "")
	if p.waitSession(tun) {
		t.Fatal("a failed restore ended the session")
	}
	for _, want := range []string{"Restore failed — the filter is still up.", "noctis recover", "would not flush", "capture core exited"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("line mode lacks %q:\n%s", want, out)
		}
	}
	// A state that cannot be read is said, and the wait goes on to the prompt.
	p, out = plainWith("")
	if p.waitSession(&fakeTUN{stateErr: errors.New("broker gone")}) || !strings.Contains(out.String(), "broker gone") {
		t.Errorf("unreadable state:\n%s", out)
	}
	// Outside mode 3 the wait is the plain stop prompt.
	p, out = plainWith("")
	if p.waitSession(nil) || !strings.Contains(out.String(), "Enter to stop") {
		t.Errorf("mode-0 wait:\n%s", out)
	}
	// The input ending mid-check ends the wait.
	p, _ = plainWith()
	if p.waitSession(&fakeTUN{phases: []privileged.TUNPhase{privileged.PhaseBlocked}}) {
		t.Error("a closed input restored")
	}
}
