package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/observe"
	"noctis/internal/present"
)

func TestInitStartsReloadWithService(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true}).WithService(&fakeService{})
	if m.Init() == nil {
		t.Error("Init with a service should start the reload")
	}
	// No service: nothing scheduled (tests stay quiet).
	if New(i18n.Default, present.Profile{Plain: true}).Init() != nil {
		t.Error("Init with no service should be nil")
	}
}

func TestReloadCmdReadsEverything(t *testing.T) {
	svc := &fakeService{
		listOut: []app.ServerSummary{{ID: "1", Name: "a"}},
		profOut: []app.ProfileSummary{{ID: "p", Name: "prof"}},
		cfgOut:  []app.ConfigEntry{{Name: "theme", Value: "dark"}},
		statusOut: &observe.Listing{Entries: []observe.Entry{
			{Record: observe.Record{SessionID: "s1", Surface: "system", Core: observe.CoreRef{ID: "sing-box"}, Mode: 2, Lifecycle: "active"}, Alive: true},
		}},
	}
	m := New(i18n.Default, present.Profile{Plain: true}).WithService(svc)
	msg := m.reloadCmd()()
	rl, ok := msg.(reloadedMsg)
	if !ok {
		t.Fatalf("reloadCmd returned %T", msg)
	}
	if len(rl.servers) != 1 || len(rl.profiles) != 1 || len(rl.config) != 1 || len(rl.sessions) != 1 {
		t.Errorf("reload missed data: %+v", rl)
	}
	if rl.sessions[0].ID != "s1" || rl.sessions[0].Core != "sing-box" || !rl.sessions[0].Alive {
		t.Errorf("session not mapped: %+v", rl.sessions[0])
	}
}

func TestReloadedMsgStoresAndClamps(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithServers([]app.ServerSummary{{ID: "1"}, {ID: "2"}, {ID: "3"}}))
	m, _ = m.Update(keyPress("end")) // cursor 2
	// A reload with a shorter list clamps the cursor.
	m, _ = m.Update(reloadedMsg{servers: []app.ServerSummary{{ID: "1", Name: "only"}}})
	if c := m.(Model).cursor; c != 0 {
		t.Errorf("cursor not clamped after reload: %d", c)
	}
	if len(m.(Model).servers) != 1 {
		t.Errorf("servers not replaced")
	}
}

func TestTickReschedules(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithService(&fakeService{}))
	_, cmd := m.Update(tickMsg{})
	if cmd == nil {
		t.Error("a tick should schedule the next reload")
	}
}
