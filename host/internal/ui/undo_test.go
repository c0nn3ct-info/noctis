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

func undoModel(svc Service) tea.Model {
	return tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 24).WithService(svc).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	}))
}

// A removal says what went and that it can come back; u puts it back. An undo
// nobody knows about is not an undo (§5.8).
func TestUndoLastRemoval(t *testing.T) {
	svc := &fakeService{undoBack: 1}
	m := undoModel(svc)
	m, _ = m.Update(keyPress("d"))
	m, cmd := m.Update(keyPress("y"))
	m, _ = m.Update(runCmd(cmd))
	mm := m.(Model)
	if len(mm.servers) != 1 {
		t.Fatalf("the removal did not take: %d left", len(mm.servers))
	}
	if !strings.Contains(mm.flash, "Removed 1 server") || !strings.Contains(mm.flash, "u to put it back") {
		t.Errorf("removal flash %q", mm.flash)
	}
	// u asks for the undo and the answer says how many came back.
	m2, cmd := m.Update(keyPress("u"))
	if cmd == nil {
		t.Fatal("u issued no undo")
	}
	done, _ := m2.Update(runCmd(cmd))
	if !strings.Contains(done.(Model).flash, "Put 1 server back") || done.(Model).flashErr {
		t.Errorf("undo flash %q", done.(Model).flash)
	}
	// Nothing to undo says so rather than claiming success.
	empty := &fakeService{undoErr: errors.New("nothing to undo")}
	none, _ := undoModel(empty).Update(undoneMsg{err: empty.undoErr})
	if !none.(Model).flashErr || !strings.Contains(none.(Model).flash, "Nothing to undo") {
		t.Errorf("empty undo flash %q", none.(Model).flash)
	}
	// A restore that put nothing back is the same answer.
	zero, _ := undoModel(svc).Update(undoneMsg{restored: 0})
	if !zero.(Model).flashErr {
		t.Error("an undo that restored nothing reported success")
	}
	// A failed removal says why rather than pretending the row is gone.
	failed, _ := undoModel(svc).Update(removeDoneMsg{ids: []string{"1"}, err: errors.New("store is locked")})
	if !failed.(Model).flashErr || !strings.Contains(failed.(Model).flash, "store is locked") {
		t.Errorf("failed removal flash %q", failed.(Model).flash)
	}
	if len(failed.(Model).servers) != 2 {
		t.Error("a failed removal dropped the row anyway")
	}
}
