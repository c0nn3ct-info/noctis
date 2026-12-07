package ui

import (
	"errors"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func copyModel(clip bool, svc Service) Model {
	return New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 24).WithService(svc).WithClipboard(clip).
		WithServers([]app.ServerSummary{{ID: "s1", Name: "one", Protocol: "vless"}})
}

func TestCopyOffFlashesHint(t *testing.T) {
	m := copyModel(false, &fakeService{})
	mm, cmd := m.Update(keyPress("y"))
	if cmd != nil {
		t.Error("y issued a command while copying is off")
	}
	r := mm.(Model)
	if !r.flashErr || !strings.Contains(r.flash, "off") {
		t.Errorf("no off flash: %q err=%v", r.flash, r.flashErr)
	}
	// A later key clears the flash.
	mm, _ = mm.Update(keyPress("j"))
	if mm.(Model).flash != "" {
		t.Error("flash not cleared on the next key")
	}
}

func TestCopyOnSetsClipboard(t *testing.T) {
	svc := &fakeService{}
	m := copyModel(true, svc)
	mm, cmd := m.Update(keyPress("y"))
	if cmd == nil {
		t.Fatal("y issued no command with clipboard on")
	}
	msg := runCmd(cmd)
	cm, ok := msg.(copiedMsg)
	if !ok {
		t.Fatalf("expected copiedMsg, got %T", msg)
	}
	if cm.uri != "vless://s1@example.net:443" {
		t.Errorf("copied uri %q", cm.uri)
	}
	// Applying it flashes success and issues the clipboard command.
	m2, clip := mm.Update(cm)
	if clip == nil {
		t.Error("no SetClipboard command")
	}
	if m2.(Model).flashErr || !strings.Contains(m2.(Model).flash, "Copied") {
		t.Errorf("no success flash: %q", m2.(Model).flash)
	}
}

func TestCopyErrorFlashes(t *testing.T) {
	m := copyModel(true, &fakeService{uriErr: errors.New("gone")})
	_, cmd := m.Update(keyPress("y"))
	m2, _ := m.Update(runCmd(cmd))
	if !m2.(Model).flashErr || !strings.Contains(m2.(Model).flash, "Could not") {
		t.Errorf("no error flash: %q", m2.(Model).flash)
	}
}

func TestCopyOffServersScreen(t *testing.T) {
	m := copyModel(true, &fakeService{})
	m.screen = ScreenRoutes
	_, cmd := m.Update(keyPress("y"))
	if cmd != nil {
		t.Error("y acted off the servers screen")
	}
}

func TestFlashShownInFooter(t *testing.T) {
	m := copyModel(false, &fakeService{})
	mm, _ := m.Update(keyPress("y"))
	if !strings.Contains(mm.(Model).render(), "off") {
		t.Errorf("flash not shown in the footer:\n%s", mm.(Model).render())
	}
}

func TestCopyCmdNilGuards(t *testing.T) {
	// No service: no command.
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 24).WithClipboard(true).
		WithServers([]app.ServerSummary{{ID: "s1", Name: "one"}})
	if m.copyCmd("s1") != nil {
		t.Error("copyCmd with no service returned a command")
	}
	// Empty ref: no command.
	m = m.WithService(&fakeService{})
	if m.copyCmd("") != nil {
		t.Error("copyCmd with an empty ref returned a command")
	}
}

func TestCopyNoFocusedServer(t *testing.T) {
	// Empty library: y finds no server and does nothing.
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 24).WithService(&fakeService{}).WithClipboard(true)
	_, cmd := m.Update(keyPress("y"))
	if cmd != nil {
		t.Error("y acted with no focused server")
	}
}

func TestRichKeybarFlash(t *testing.T) {
	m := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(80, 24).WithServers([]app.ServerSummary{{ID: "1", Name: "a", Protocol: "vless"}})
	m.flash, m.flashErr = "Copied the share link.", false
	if !strings.Contains(stripped(m), "Copied") {
		t.Errorf("success flash not in rich keybar")
	}
	m.flash, m.flashErr = "Could not read it.", true
	if !strings.Contains(stripped(m), "Could not") {
		t.Errorf("error flash not in rich keybar")
	}
}
