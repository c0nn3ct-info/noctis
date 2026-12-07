package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func buttonModel(rich bool) Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true}
	if rich {
		prof = present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true}
	}
	return New(i18n.Default, prof).WithSize(90, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
}

// A click on a button runs exactly the path its key runs, on both renderers.
func TestOverlayButtonsAreClickable(t *testing.T) {
	for _, rich := range []bool{false, true} {
		m := buttonModel(rich)
		m.confirm, m.confirmID, m.confirmName = confirmRemove, "1", "one"
		buttons := m.buttons()
		if len(buttons) != 2 {
			t.Fatalf("rich=%v: %d buttons", rich, len(buttons))
		}
		// Every column of the row maps to the button drawn there.
		found := map[string]bool{}
		for col := 0; col < m.width; col++ {
			for row := 0; row < m.height; row++ {
				if b, ok := m.buttonAt(col, row); ok {
					found[b.token] = true
				}
			}
		}
		if !found["y"] || !found["n"] {
			t.Errorf("rich=%v: buttons not reachable by click: %v", rich, found)
		}
		// Clicking the destructive one removes; clicking cancel does not.
		hit := func(token string) (int, int) {
			for row := 0; row < m.height; row++ {
				for col := 0; col < m.width; col++ {
					if b, ok := m.buttonAt(col, row); ok && b.token == token {
						return col, row
					}
				}
			}
			t.Fatalf("rich=%v: no %q button on screen", rich, token)
			return 0, 0
		}
		x, y := hit("n")
		back, _ := tea.Model(m).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
		if back.(Model).confirm != confirmNone {
			t.Errorf("rich=%v: cancel did not close the question", rich)
		}
		x, y = hit("y")
		gone, cmd := tea.Model(m).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
		if gone.(Model).confirm != confirmNone || cmd == nil {
			t.Errorf("rich=%v: the destructive button did not run", rich)
		}
	}
}

// A layer that only reads closes on a click anywhere, as its footer promises; a
// layer that asks something ignores a click that missed its buttons, because
// missing a question is not an answer.
func TestOverlayClickElsewhere(t *testing.T) {
	m := buttonModel(false)
	m.showHelp = true
	closed, _ := tea.Model(m).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 40, Y: 5})
	if closed.(Model).showHelp {
		t.Error("a click did not close the help")
	}
	det := buttonModel(false)
	det.showDetail = true
	closed, _ = tea.Model(det).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 40, Y: 5})
	if closed.(Model).showDetail {
		t.Error("a click did not close the detail")
	}
	ask := buttonModel(false)
	ask.confirm, ask.confirmName = confirmRemove, "one"
	stays, _ := tea.Model(ask).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 40, Y: 5})
	if stays.(Model).confirm == confirmNone {
		t.Error("a click that missed the buttons answered the question")
	}
	// A right click does nothing at all.
	if next, _ := tea.Model(ask).Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 1, Y: 23}); next.(Model).confirm == confirmNone {
		t.Error("a right click answered the question")
	}
	// An overlay with no buttons at all has none to hit.
	bare := buttonModel(false)
	bare.showHelp = true
	if _, ok := bare.buttonAt(1, 23); ok {
		t.Error("the help grew a button")
	}
}

// The editor's Apply is a ctrl chord, and a click on it presses that chord.
func TestEditorApplyButtonClick(t *testing.T) {
	svc := &fakeService{}
	m := buttonModel(false).WithService(svc)
	m = m.buildEditor(&domain.Server{ID: "1", Name: "one", Protocol: "vless", Host: "h", Port: 443, UUID: "u"})
	var x, y int
	var ok bool
	for row := 0; row < m.height && !ok; row++ {
		for col := 0; col < m.width; col++ {
			if b, hit := m.buttonAt(col, row); hit && b.token == "^s" {
				x, y, ok = col, row, true
				break
			}
		}
	}
	if !ok {
		t.Fatalf("no Apply button:\n%s", m.render())
	}
	_, cmd := tea.Model(m).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	if cmd == nil {
		t.Fatal("clicking Apply did nothing")
	}
	runCmd(cmd)
	if svc.edited.Name == nil || *svc.edited.Name != "one" {
		t.Errorf("Apply sent %v", derefStr(svc.edited.Name))
	}
	// The row the buttons are on is the one the renderer drew them on.
	if !strings.Contains(strings.Split(m.render(), "\n")[y], "Apply") {
		t.Errorf("the button row is not where the click found it: row %d", y)
	}
}
