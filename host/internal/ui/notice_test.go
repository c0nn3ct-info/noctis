package ui

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/privileged"
)

// The title says how the connection is and never where to: it stands in the tab
// strip of a screen that is shared.
func TestWindowTitle(t *testing.T) {
	idle := base(plainASCII, 80, 24)
	set := func(change func(*Model)) Model { m := idle; change(&m); return m }
	for want, m := range map[string]Model{
		"noctis: not connected":         idle,
		"noctis: connecting":            set(func(m *Model) { m.connecting = true }),
		"noctis: connected":             cardStates(idle)["local"],
		"noctis: connected, no traffic": cardStates(idle)["deaf"],
		"noctis: disconnecting":         set(func(m *Model) { m.stopping = true }),
		"noctis: connection failed":     set(func(m *Model) { m.fail("1", "Secret", "why", nil) }),
		"noctis: traffic is not tunnelled": set(func(m *Model) {
			m.conn, m.connMeta.Mode, m.tunPhase = newFakeConn("one"), 3, privileged.PhaseOff
		}),
		"noctis: network blocked": set(func(m *Model) { m.held = heldNone + 1 }),
	} {
		if got := m.View().WindowTitle; got != want {
			t.Errorf("title = %q, want %q", got, want)
		}
	}
}

// rings reports whether a command writes the bell.
func rings(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.RawMsg:
		return msg.Msg == "\a"
	case tea.BatchMsg:
		for _, c := range msg {
			if rings(c) {
				return true
			}
		}
	}
	return false
}

func TestBellWhenTroubleBeginsOutOfSight(t *testing.T) {
	fine := base(plainASCII, 80, 24)
	broken := fine
	broken.fail("1", "one", "the core stopped", nil)
	away := func(m Model) Model { m.focused = false; return m }
	for name, c := range map[string]struct {
		m    Model
		was  bool
		want bool
	}{
		"begins while away":        {away(broken), false, true},
		"begins in front of them":  {broken, false, false},
		"goes on":                  {away(broken), true, false},
		"nothing is wrong":         {away(fine), false, false},
		"connected without an end": {away(cardStates(fine)["deaf"]), false, true},
	} {
		if got := rings(c.m.ring(c.was, nil)); got != c.want {
			t.Errorf("%s: rang = %v", name, got)
		}
	}
	// Through the update loop: a start that fails while the window is out of sight.
	m := away(fine)
	m.connecting, m.connectID = true, "aaaa1111"
	next, cmd := m.Update(connectFailedMsg{errors.New("the core stopped")})
	if !rings(cmd) {
		t.Error("a failed start did not ring")
	}
	if _, cmd = next.Update(tickMsg{at: goldenNow}); rings(cmd) {
		t.Error("it rang again")
	}
}

// Every setting has a place in the form, and the form follows it.
func TestSettingsAreOrdered(t *testing.T) {
	for _, name := range app.SettingNames() {
		if settingRank(name) == len(settingOrder) {
			t.Errorf("%s has no place in settingOrder", name)
		}
	}
	if want := len(app.SettingNames()); len(settingOrder) != want {
		t.Errorf("%d names in settingOrder, %d settings", len(settingOrder), want)
	}
	m := Model{config: []app.ConfigEntry{{Name: "tun.lanPolicy", Group: "connection"}, {Name: "unknown", Group: "connection"},
		{Name: "bindInterface", Group: "connection"}, {Name: "defaultMode", Group: "connection"}}}
	var got []string
	for _, f := range m.settingsSections()[0].fields {
		got = append(got, f.Name)
	}
	if want := []string{"defaultMode", "bindInterface", "tun.lanPolicy", "unknown"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestOpenedBy(t *testing.T) {
	m := cardStates(base(plainASCII, 100, 24))["local"]
	m.connMeta.ID = "own"
	for want, s := range map[string]Session{
		"this window":    {ID: "own", Surface: "system"},
		"noctis":         {ID: "a", Surface: "system"},
		"noctis run":     {ID: "a", Surface: "run"},
		"browser helper": {ID: "a", Surface: surfaceBrowser},
		"later":          {ID: "a", Surface: "later"},
	} {
		if got := m.openedBy(s); got != want {
			t.Errorf("%+v = %q, want %q", s, got, want)
		}
	}
	if strings.Contains(m.windowTitle(), m.connMeta.Server) {
		t.Error("the title names the server")
	}
}
