package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func TestWithRouting(t *testing.T) {
	for _, mode := range []string{"global", "rules", "direct"} {
		if New(i18n.Default, present.Profile{}).WithRouting(mode).routingMode() != mode {
			t.Errorf("WithRouting(%q) not kept", mode)
		}
	}
	// Anything unexpected falls back to rules.
	if New(i18n.Default, present.Profile{}).WithRouting("junk").routingMode() != "rules" {
		t.Error("bad routing not defaulted to rules")
	}
	// Unset defaults to rules.
	if New(i18n.Default, present.Profile{}).routingMode() != "rules" {
		t.Error("unset routing not rules")
	}
}

func routesModel(svc Service) tea.Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 16).
		WithService(svc).WithRouting("rules").
		WithProfiles([]app.ProfileSummary{{ID: "p", Name: "Work"}})
	m.screen = ScreenRoutes
	return tea.Model(m)
}

func TestRoutingSelectOnRoutesScreen(t *testing.T) {
	svc := &fakeService{}
	m := routesModel(svc)
	// The status shows the current routing.
	// With no profile in use the rules are empty, and an empty set of rules is
	// everything through the server: the line says what happens, not the word
	// in the store.
	if !strings.Contains(m.(Model).render(), "*G everything") {
		t.Errorf("routing not shown:\n%s", m.(Model).render())
	}
	// The routing mode is the screen's own subject, so its keys are upper case
	// (§5.4): G selects global and persists it.
	m, cmd := m.Update(keyPress("G"))
	if m.(Model).routing != "global" {
		t.Errorf("G did not select global: %q", m.(Model).routing)
	}
	runCmd(cmd)
	if svc.routingSet != "global" {
		t.Errorf("global not persisted: %q", svc.routingSet)
	}
	if !strings.Contains(m.(Model).render(), "*G everything") {
		t.Errorf("status not updated:\n%s", m.(Model).render())
	}
	// D selects direct, R selects rules.
	m, _ = m.Update(keyPress("D"))
	if m.(Model).routing != "direct" {
		t.Errorf("D: %q", m.(Model).routing)
	}
	// R needs rules to go by: without a profile in use it says so and changes
	// nothing.
	m, _ = m.Update(keyPress("R"))
	if m.(Model).routing != "direct" || m.(Model).flash == "" {
		t.Errorf("R with no profile: routing %q, message %q", m.(Model).routing, m.(Model).flash)
	}
	mm := m.(Model)
	mm.profiles[0].Active = true
	m, _ = mm.Update(keyPress("R"))
	if m.(Model).routing != "rules" || !strings.Contains(m.(Model).render(), "*R by profile") {
		t.Errorf("R: %q\n%s", m.(Model).routing, m.(Model).render())
	}
	// The footer lists what can be done with the profile under the cursor.
	lines := strings.Split(m.(Model).render(), "\n")
	if !strings.Contains(lines[len(lines)-1], "Enter stop using") {
		t.Errorf("routes footer: %q", lines[len(lines)-1])
	}
	// The routing keys stand beside what they choose rather than on the keybar.
	if strings.Contains(lines[len(lines)-1], "G ") {
		t.Errorf("the keybar repeats the routing line: %q", lines[len(lines)-1])
	}
}

func TestRoutingKeysScopedToRoutes(t *testing.T) {
	svc := &fakeService{}
	// On servers, d removes (opens confirm), g/r do not set routing.
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 16).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, _ = m.Update(keyPress("g")) // Home via navigate, not routing
	if m.(Model).routing == "global" {
		t.Error("g set routing off the Routes screen")
	}
	m, _ = m.Update(keyPress("d")) // remove confirm
	if m.(Model).confirm != confirmRemove {
		t.Error("d off Routes should open the remove confirm")
	}
}

func TestRoutingChangeWhileConnectedReconnects(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 16).
		WithService(svc).WithRouting("direct").WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected, routing direct
	mm := m.(Model)
	mm.screen = ScreenRoutes
	m = tea.Model(mm)
	// G while connected: switch routing and reconnect.
	m, cmd = m.Update(keyPress("G"))
	if m.(Model).routing != "global" || m.(Model).pendingConnect != "1" {
		t.Fatalf("routing switch not queued: routing=%q pending=%q", m.(Model).routing, m.(Model).pendingConnect)
	}
	if cmd == nil {
		t.Fatal("no disconnect/persist command")
	}
}

func TestConnectPassesRouting(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 16).
		WithService(svc).WithRouting("global").WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, cmd := m.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.routing != "global" {
		t.Errorf("connect used routing %q, want global", svc.routing)
	}
}
