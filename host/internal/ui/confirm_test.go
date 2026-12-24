package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func removeModel(svc Service) tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(70, 20).WithService(svc).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	}))
}

func TestRemoveAsksThenRemoves(t *testing.T) {
	svc := &fakeService{}
	m := removeModel(svc)
	m, _ = m.Update(keyPress("down")) // focus "two"
	m, cmd := m.Update(keyPress("d"))
	if cmd != nil {
		t.Error("d issued a command before confirmation")
	}
	out := m.(Model).render()
	if !strings.Contains(out, "Please confirm") || !strings.Contains(out, "two") {
		t.Errorf("confirm overlay missing:\n%s", out)
	}
	// Confirm with y.
	m, cmd = m.Update(keyPress("y"))
	if cmd == nil {
		t.Fatal("y issued no remove command")
	}
	msg := runCmd(cmd)
	if len(svc.removed) != 1 || svc.removed[0] != "2" {
		t.Errorf("removed %v, want [2]", svc.removed)
	}
	m, _ = m.Update(msg)
	// The server is gone from the list.
	if strings.Contains(m.(Model).render(), "two") {
		t.Errorf("removed server still listed:\n%s", m.(Model).render())
	}
}

func TestRemoveCancel(t *testing.T) {
	svc := &fakeService{}
	m := removeModel(svc)
	m, _ = m.Update(keyPress("d"))
	// n cancels; nothing is removed.
	m, cmd := m.Update(keyPress("n"))
	if cmd != nil || m.(Model).confirm != confirmNone {
		t.Errorf("n did not cancel")
	}
	if len(svc.removed) != 0 {
		t.Errorf("cancel still removed: %v", svc.removed)
	}
	// Esc also cancels.
	m, _ = m.Update(keyPress("d"))
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).confirm != confirmNone {
		t.Error("esc did not cancel confirmation")
	}
}

func TestRemoveConfirmIsModal(t *testing.T) {
	svc := &fakeService{}
	m := removeModel(svc)
	m, _ = m.Update(keyPress("d"))
	// A screen digit does not switch while confirming.
	m, _ = m.Update(keyPress("2"))
	if m.(Model).screen != ScreenServers {
		t.Error("digit switched screens during confirmation")
	}
	if m.(Model).confirm != confirmRemove {
		t.Error("confirmation dismissed by an unrelated key")
	}
	// ctrl+c still quits.
	if _, cmd := m.Update(keyPress("ctrl+c")); cmd == nil {
		t.Error("ctrl+c did not quit during confirmation")
	}
}

func TestRemoveServiceError(t *testing.T) {
	svc := &fakeService{selErr: errors.New("locked")}
	m := removeModel(svc)
	m, _ = m.Update(keyPress("d"))
	m, cmd := m.Update(keyPress("y"))
	msg := runCmd(cmd)
	m, _ = m.Update(msg)
	// A failed remove leaves the list intact.
	if !strings.Contains(m.(Model).render(), "one") {
		t.Errorf("a failed remove dropped the server")
	}
}

func TestRemoveGuards(t *testing.T) {
	// A wrong screen: d does nothing, no confirm.
	svc := &fakeService{}
	m := removeModel(svc)
	m, _ = m.Update(keyPress("2")) // Routes
	m, _ = m.Update(keyPress("d"))
	if m.(Model).confirm != confirmNone {
		t.Error("d opened a confirm off the servers screen")
	}
	// An empty list: d does nothing.
	m = tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(70, 20).WithService(svc))
	m, _ = m.Update(keyPress("d"))
	if m.(Model).confirm != confirmNone {
		t.Error("d opened a confirm on an empty list")
	}
	// With no service, confirming removes nothing (the command is a no-op).
	m = tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(70, 20).
		WithServers([]app.ServerSummary{{ID: "1", Name: "x"}}))
	m, _ = m.Update(keyPress("d"))
	m, cmd := m.Update(keyPress("y"))
	if cmd != nil {
		t.Error("confirm with no service issued a command")
	}
	if m.(Model).confirm != confirmNone {
		t.Error("confirm not cleared after y")
	}
}

func TestNoUnresolvedTUIKeys(t *testing.T) {
	// Every overlay and screen renders without a "[tui." fallback marker, which
	// would mean a key referenced from a struct the source walker cannot see is
	// missing from the catalog.
	base := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(90, 22).
		WithServers([]app.ServerSummary{{ID: "1", Name: "s", Protocol: "vless"}}).
		WithProfiles([]app.ProfileSummary{{ID: "p", Name: "p"}}).
		WithSessions([]Session{{ID: "x", Surface: "run", Core: "c", Lifecycle: "active", Alive: true}}).
		WithConfig([]app.ConfigEntry{{Name: "n", Value: "v", Help: "h"}})
	views := []Model{base}
	for _, s := range []Screen{ScreenServers, ScreenRoutes, ScreenTraffic, ScreenLog, ScreenTunnels, ScreenSettings} {
		v := base
		v.screen = s
		views = append(views, v)
	}
	help := base
	help.showHelp = true
	conf := base
	conf.confirm, conf.confirmName = confirmRemove, "s"
	views = append(views, help, conf)
	for _, v := range views {
		if out := v.render(); strings.Contains(out, "[tui.") {
			t.Errorf("unresolved catalog key on screen %d/help/confirm:\n%s", v.screen, out)
		}
	}
}
