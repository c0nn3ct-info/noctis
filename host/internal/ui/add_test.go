package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func addModel(svc Service) tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(70, 20).WithService(svc))
}

func TestAddOpensTypesAndStores(t *testing.T) {
	svc := &fakeService{addOK: 1, listOut: []app.ServerSummary{{ID: "1", Name: "new", Protocol: "vless"}}}
	m := addModel(svc)
	m, _ = m.Update(keyPress("a"))
	if !m.(Model).adding {
		t.Fatal("a did not open the add field")
	}
	m = typeKeys(m, "ss://x")
	out := m.(Model).render()
	if !strings.Contains(out, "Add servers") || !strings.Contains(out, "ss://x") {
		t.Errorf("add overlay:\n%s", out)
	}
	m, cmd := m.Update(keyPress("enter"))
	if cmd == nil {
		t.Fatal("enter issued no add command")
	}
	msg := runCmd(cmd)
	if len(svc.added) != 1 || svc.added[0][0] != "ss://x" {
		t.Errorf("added %v", svc.added)
	}
	m, _ = m.Update(msg)
	if m.(Model).adding {
		t.Error("overlay did not close after a successful add")
	}
	if !strings.Contains(m.(Model).render(), "new") {
		t.Errorf("list not refreshed:\n%s", m.(Model).render())
	}
}

func TestAddInvalidKeepsOverlay(t *testing.T) {
	svc := &fakeService{addOK: 0} // nothing stored
	m := addModel(svc)
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "junk")
	m, cmd := m.Update(keyPress("enter"))
	msg := runCmd(cmd)
	m, _ = m.Update(msg)
	if !m.(Model).adding {
		t.Error("overlay closed on an invalid link")
	}
	// A value with no scheme is read as a subscription body, not as a link.
	if len(svc.imported) != 1 || svc.imported[0] != "junk" || len(svc.added) != 0 {
		t.Errorf("imported %v, added %v", svc.imported, svc.added)
	}
	if !strings.Contains(m.(Model).render(), "not a share link") {
		t.Errorf("no invalid notice:\n%s", m.(Model).render())
	}
}

func TestAddEditAndCancel(t *testing.T) {
	svc := &fakeService{}
	m := addModel(svc)
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "abc")
	m, _ = m.Update(keyPress("backspace"))
	if m.(Model).addInput.value != "ab" {
		t.Errorf("backspace: %q", m.(Model).addInput.value)
	}
	// Enter on empty-after-clear does nothing; Esc cancels.
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).adding {
		t.Error("esc did not cancel add")
	}
	// Enter with only whitespace issues no command.
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "   ")
	if _, cmd := m.Update(keyPress("enter")); cmd != nil {
		t.Error("enter on blank issued a command")
	}
}

func TestAddIsModal(t *testing.T) {
	svc := &fakeService{}
	m := addModel(svc)
	m, _ = m.Update(keyPress("a"))
	// A digit types into the link, it does not switch screens.
	m, _ = m.Update(keyPress("2"))
	if m.(Model).screen != ScreenServers || !strings.Contains(m.(Model).addInput.value, "2") {
		t.Errorf("digit not typed: screen=%d input=%q", m.(Model).screen, m.(Model).addInput.value)
	}
	// ctrl+c still quits.
	if _, cmd := m.Update(keyPress("ctrl+c")); cmd == nil {
		t.Error("ctrl+c did not quit from the add field")
	}
}

func TestAddOnlyOnServers(t *testing.T) {
	svc := &fakeService{}
	m := addModel(svc)
	m, _ = m.Update(keyPress("2")) // Routes
	m, _ = m.Update(keyPress("a"))
	if m.(Model).adding {
		t.Error("a opened the add field off the servers screen")
	}
}

func TestAddNilServiceNoCommand(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(70, 20))
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "ss://x")
	if _, cmd := m.Update(keyPress("enter")); cmd != nil {
		t.Error("add with no service issued a command")
	}
}
