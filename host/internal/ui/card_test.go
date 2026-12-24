package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/compile"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/systemproxy"
)

// The card's button is where the eye goes, so it is where the pointer goes too:
// in every state a click on it does what its key does, on both paths, and a click
// a column either side of it does not.
func TestCardButtonClicks(t *testing.T) {
	for _, prof := range []present.Profile{plainASCII, richDark} {
		for name, m := range cardStates(base(prof, 80, 24)) {
			b := m.connCard().btn
			y := m.bodyTop()
			line := []rune(xansi.Strip(strings.Split(m.render(), "\n")[y]))
			if b == nil {
				for x := range line {
					if got, ok := m.cardButtonAt(x, y); ok {
						t.Errorf("%s: a card with no button answered %v at %d", name, got, x)
					}
				}
				continue
			}
			first, last := -1, -1
			for x := 0; x < 80; x++ {
				if got, ok := m.cardButtonAt(x, y); ok {
					if got != *b {
						t.Errorf("%s: column %d is %v, want %v", name, x, got, *b)
					}
					if first < 0 {
						first = x
					}
					last = x
				}
			}
			if first < 0 {
				t.Fatalf("%s: the button %q answers nowhere", name, b.text())
			}
			// What is drawn under those columns is the button, whole.
			if drawn := string(line[first : last+1]); strings.Trim(drawn, " []") != b.text() || line[first-1] != ' ' {
				t.Errorf("%s: the clickable columns read %q, want the button %q", name, drawn, b.text())
			}
			if _, ok := m.cardButtonAt(first, y+1); ok {
				t.Errorf("%s: the row under the button answers too", name)
			}
		}
	}
}

func TestCardButtonRunsItsKey(t *testing.T) {
	prof := plainASCII
	prof.Mouse = true
	svc := &fakeService{}
	m := tea.Model(base(prof, 80, 24).WithService(svc))
	at := func(m tea.Model) tea.MouseClickMsg {
		mm := m.(Model)
		for x := 0; x < 80; x++ {
			if _, ok := mm.cardButtonAt(x, mm.bodyTop()); ok {
				return click(x+1, mm.bodyTop())
			}
		}
		t.Fatalf("no button on the card:\n%s", mm.render())
		return tea.MouseClickMsg{}
	}
	m, cmd := m.Update(at(m)) // Connect
	if !m.(Model).connecting || m.(Model).connectID != "aaaa1111" {
		t.Fatal("a click on Connect did not connect")
	}
	m, _ = m.Update(runCmd(cmd))
	m, _ = m.Update(at(m)) // Disconnect
	if !m.(Model).stopping {
		t.Error("a click on Disconnect did not disconnect")
	}
}

// What to do next follows from what went wrong; the reason itself is the error's.
func TestFailureSaysWhatToTry(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{app.ErrNoInstalledCore, "tui.fail.core"},
		{fmt.Errorf("up: %w", app.ErrNoCore), "tui.fail.server"},
		{compile.ErrUnsupported, "tui.fail.server"},
		{app.ErrTUNUnavailable, "tui.fail.reach"},
		{systemproxy.ErrUnsupported, "tui.fail.reach"},
		{errors.New("anything else"), "tui.fail.log"},
		{nil, "tui.fail.log"},
	} {
		m := base(plainASCII, 80, 24)
		m.fail("aaaa1111", "nl-ams-1", "why it failed", c.err)
		if m.failNext() != c.want {
			t.Errorf("%v: next step %q, want %q", c.err, m.failNext(), c.want)
		}
		out := m.render()
		if !strings.Contains(out, "why it failed") || !strings.Contains(out, asciiMarks.Replace(i18n.Default.T(c.want))) {
			t.Errorf("%v: the card lacks the reason or the step:\n%s", c.err, out)
		}
	}
	// A model that failed before the step was known still offers one.
	if got := (Model{}).failNext(); got != "tui.fail.log" {
		t.Errorf("no step recorded: %q", got)
	}
}

// The failure stays until it is dealt with: another key, a tick or another screen
// does not take it away, Escape and a new connection do.
func TestFailureStaysUntilDismissed(t *testing.T) {
	m := tea.Model(base(plainASCII, 80, 24).WithService(&fakeService{}))
	failed := m.(Model)
	failed.fail("aaaa1111", "nl-ams-1", "why it failed", errors.New("x"))
	m = failed
	for _, k := range []string{"down", "up", "2", "1"} {
		m, _ = m.Update(keyPress(k))
	}
	if !strings.Contains(m.(Model).render(), "Could not connect to nl-ams-1") {
		t.Fatalf("the failure went away by itself:\n%s", m.(Model).render())
	}
	// On the server that failed the button repeats; on another it connects there.
	if b := m.(Model).connCard().btn; b == nil || b.label != "Try again" {
		t.Errorf("button on the failed server: %+v", b)
	}
	down, _ := m.Update(keyPress("down"))
	if b := down.(Model).connCard().btn; b == nil || b.label != "Connect" {
		t.Errorf("button on another server: %+v", b)
	}
	gone, _ := m.Update(keyPress("esc"))
	if gone.(Model).connErr != "" || !strings.Contains(gone.(Model).render(), "Not connected") {
		t.Error("Escape did not dismiss the failure")
	}
	again, _ := m.Update(keyPress("enter"))
	if again.(Model).connErr != "" || !again.(Model).connecting {
		t.Error("connecting again kept the old failure")
	}
	// With the cursor on the subscriptions there is no server to try.
	subs := m.(Model)
	subs.pane = paneSubs
	if subs.connCard().btn != nil {
		t.Error("a failure offers to connect to nothing")
	}
}

// A name that is gone from the library is left out, not invented.
func TestCardWithoutTheServersName(t *testing.T) {
	if got := base(plainASCII, 80, 24).serverName("gone"); got != "" {
		t.Errorf("serverName of a missing id = %q", got)
	}
}

// In mode 3 the broker can come up without something; that is worth the card's
// second line, and a capture being taken back is not "connected".
func TestCardInModeThree(t *testing.T) {
	live := cardStates(base(plainASCII, 80, 24))["machine"]
	live.tunWarn = "lookups by name may fail"
	if out := live.render(); !strings.Contains(out, "lookups by name may fail") {
		t.Errorf("the warning is not on the card:\n%s", out)
	}
}

// The subscriptions pane has the cursor: Enter goes to the servers, and the card
// says so. With nothing in the group there is nothing to press.
func TestCardOnTheSubscriptionsPane(t *testing.T) {
	m := base(plainASCII, 100, 24)
	m.pane = paneSubs
	if b := m.connCard().btn; b == nil || b.label == "Connect" {
		t.Errorf("button on the subscriptions pane: %+v", b)
	}
	m.filter = "zzzz"
	m.pane = paneServers
	if b := m.connCard().btn; b != nil {
		t.Errorf("an empty list offers %+v", b)
	}
}
