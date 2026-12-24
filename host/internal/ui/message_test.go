package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/present"
)

// A message longer than the rule goes on where the keys are, until the next key:
// a reason cut halfway says nothing.
func TestLongMessageIsReadToItsEnd(t *testing.T) {
	const long = "Copying share links is switched off: a link holds the server's password. Settings allows it."
	plain := present.Profile{Plain: true, Glyphs: present.GlyphUnicode}
	for rich, prof := range map[bool]present.Profile{false: plain, true: richProfile()} {
		m := base(prof, 80, 24)
		before := strings.Split(stripped(m), "\n")
		m.warn(long)
		lines := strings.Split(stripped(m), "\n")
		if len(lines) != len(before) {
			t.Fatalf("rich %v: the frame went from %d rows to %d", rich, len(before), len(lines))
		}
		for i, ln := range lines {
			if present.Width(ln) != present.Width(before[i]) {
				t.Errorf("rich %v: row %d is %d wide, it was %d", rich, i, present.Width(ln), present.Width(before[i]))
			}
		}
		said := strings.Join(strings.Fields(strings.Trim(lines[m.keybarRow()-1], "-─ ")+" "+lines[m.keybarRow()]), " ")
		if said != long {
			t.Errorf("rich %v: it says %q", rich, said)
		}
		if _, ok := m.footerKeyAt(2); ok {
			t.Errorf("rich %v: a click on the message presses a key", rich)
		}
		next, _ := m.Update(keyPress("down"))
		if after := strings.Split(stripped(next.(Model)), "\n"); !strings.Contains(after[m.keybarRow()], "help") {
			t.Errorf("rich %v: the keys are not back: %q", rich, after[m.keybarRow()])
		}
	}
}

// Where the state has a line of its own, that line is the one lent, and the keys
// stay; one word too long for the rule, and work under way, are cut as before.
func TestLongMessageElsewhere(t *testing.T) {
	m := base(present.Profile{Plain: true, Glyphs: present.GlyphUnicode}, 60, 30)
	m.screen = ScreenLog
	m.say(strings.Repeat("word ", 14) + "end")
	lines := strings.Split(stripped(m), "\n")
	if !strings.Contains(lines[m.keybarRow()-1], "end") || !strings.Contains(lines[m.keybarRow()], "help") {
		t.Errorf("the last rows are %q", lines[m.keybarRow()-2:])
	}
	m.say(strings.Repeat("x", 90))
	if text, rest := m.messageParts(); rest != "" || present.Width(text) > 56 {
		t.Errorf("one long word is %q and %q", text, rest)
	}
	m.flash, m.refreshing = "", strings.Repeat("name ", 20)
	if text, rest := m.messageParts(); rest != "" || !strings.HasSuffix(strings.TrimSpace(text), "…") {
		t.Errorf("work under way is %q and %q", text, rest)
	}
}

// The whole machine takes the local network away unless Settings lets it through,
// which is said before it is chosen.
func TestReachSaysWhatBecomesOfTheLocalNetwork(t *testing.T) {
	m := base(richProfile(), 100, 30)
	m.tunSupported = true
	if got := m.reachAside(3); !strings.Contains(got, "printer") || m.reachAside(2) != "" {
		t.Errorf("it says %q", got)
	}
	m.config = append([]app.ConfigEntry(nil), app.ConfigEntry{Name: "tun.lanPolicy", Value: "bypass"})
	if got := m.reachAside(3); got != "" {
		t.Errorf("with the local network direct it says %q", got)
	}
}

// The card's own next step takes the place of the pointer an error carries for
// the command line.
func TestFailReason(t *testing.T) {
	err := fmt.Errorf("%w; sing-box could (see `noctis doctor`)", app.ErrNoInstalledCore)
	if got := failReason(err); got != "no installed core can run this server; sing-box could" {
		t.Errorf("got %q", got)
	}
	if got := failReason(errors.New("a\nb")); strings.Contains(got, "\n") {
		t.Errorf("got %q", got)
	}
}
