package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func pasteOf(s string) tea.PasteMsg { return tea.PasteMsg{Content: s} }

func TestInputPasteJoinsLinesAndSanitises(t *testing.T) {
	in, changed := newInput("ab", false).paste("x\r\n y\t\x1b[31mz\n")
	if !changed || in.value != "abx y z" || in.cursor != 7 {
		t.Errorf("paste = %q at %d, changed %v", in.value, in.cursor, changed)
	}
	if _, changed := newInput("", false).paste(" \n\t "); changed {
		t.Error("a blank paste changed the field")
	}
}

func TestInputPasteIsBoundedOnACharacter(t *testing.T) {
	// A three-byte character straddles the limit: the cut keeps whole ones.
	text := strings.Repeat("a", maxPaste-1) + "€" + "tail"
	in, _ := newInput("", false).paste(text)
	if strings.ContainsRune(in.value, '�') || strings.Contains(in.value, "tail") {
		t.Errorf("cut left a broken character or kept the overflow (len %d)", len(in.value))
	}
	if len(in.value) != maxPaste-1 {
		t.Errorf("kept %d bytes, want %d", len(in.value), maxPaste-1)
	}
}

func TestTypedSpaceStillInserts(t *testing.T) {
	in, changed := newInput("a", false).key(tea.KeyPressMsg{Code: ' ', Text: " "})
	if !changed || in.value != "a " {
		t.Errorf("space typed %q, changed %v", in.value, changed)
	}
}

func TestPasteOutsideAFieldOpensAdd(t *testing.T) {
	m := tea.Model(addModel(&fakeService{}))
	// Pasted text is never a run of commands: "dq" neither removes nor quits.
	m, cmd := m.Update(pasteOf("dq"))
	if cmd != nil {
		t.Fatal("a paste issued a command")
	}
	got := m.(Model)
	if !got.adding || got.addInput.value != "dq" || got.addSub {
		t.Errorf("adding=%v value=%q sub=%v", got.adding, got.addInput.value, got.addSub)
	}
	// A panel URL opens the overlay on the subscription kind.
	m = tea.Model(addModel(&fakeService{}))
	m, _ = m.Update(pasteOf("https://panel.example/sub/abc\n"))
	if got := m.(Model); !got.adding || !got.addSub {
		t.Errorf("subscription URL: adding=%v sub=%v", got.adding, got.addSub)
	}
	// A blank paste opens nothing.
	m = tea.Model(addModel(&fakeService{}))
	if m, _ = m.Update(pasteOf("\n")); m.(Model).adding {
		t.Error("a blank paste opened the add overlay")
	}
}

func TestPasteGoesToTheOpenField(t *testing.T) {
	m := tea.Model(addModel(&fakeService{}))
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "x")
	m, _ = m.Update(pasteOf("vless://a\nvless://b"))
	if v := m.(Model).addInput.value; v != "xvless://a vless://b" {
		t.Errorf("add field = %q", v)
	}
	// A URL pasted into an empty field picks the subscription kind; into one
	// that already holds text it does not change the reader's choice.
	if m.(Model).addSub {
		t.Error("a paste into a non-empty field switched the kind")
	}
	m, _ = m.Update(keyPress("esc"))
	m, _ = m.Update(keyPress("a"))
	m, _ = m.Update(pasteOf("https://panel.example/api?token=1"))
	if !m.(Model).addSub {
		t.Error("a URL pasted into the empty field did not pick the subscription kind")
	}

	// The filter narrows as it would when typed.
	f := tea.Model(groupedModel())
	f, _ = f.Update(keyPress("tab"))
	f, _ = f.Update(keyPress("/"))
	f, _ = f.Update(pasteOf("ams-2"))
	if got := f.(Model); got.filter != "ams-2" || len(got.subServers()) != 1 {
		t.Errorf("filter = %q, %d shown", got.filter, len(got.subServers()))
	}
	// A paste that changes nothing leaves the filter alone.
	f, _ = f.Update(pasteOf(" "))
	if f.(Model).filter != "ams-2" {
		t.Error("an empty paste changed the filter")
	}

	// The palette query, the rename field, the editor's open row and a Settings
	// text field each take it too.
	p := tea.Model(addModel(&fakeService{}))
	p, _ = p.Update(keyPress("ctrl+p"))
	p, _ = p.Update(keyPress("down"))
	p, _ = p.Update(pasteOf("quit"))
	if got := p.(Model); got.paletteInput.value != "quit" || got.paletteCursor != 0 {
		t.Errorf("palette = %q cursor %d", got.paletteInput.value, got.paletteCursor)
	}
	p, _ = p.Update(pasteOf(""))
	if p.(Model).paletteInput.value != "quit" {
		t.Error("an empty paste changed the palette query")
	}

	r := plainModel()
	r.renaming, r.renameInput = true, newInput("", false)
	if got := r.paste("out.log"); got.renameInput.value != "out.log" {
		t.Errorf("rename = %q", got.renameInput.value)
	}

	e := plainModel().buildEditor(&domain.Server{ID: "1", Name: "one", Protocol: "vless", Host: "h", Port: 443})
	if got := e.paste("ignored"); got.editFields[0].value.value != "one" {
		t.Errorf("a closed editor row took a paste: %q", got.editFields[0].value.value)
	}
	e.editActive = true
	if got := e.paste("-2"); got.editFields[e.editCursor].value.value != e.editFields[e.editCursor].value.value+"-2" {
		t.Errorf("editor row = %q", got.editFields[e.editCursor].value.value)
	}

	s := plainModel()
	s.screen = ScreenSettings
	if got := s.paste("x"); got.adding {
		t.Error("a paste on Settings opened the add overlay")
	}
	s.setEditing, s.setInput = true, newInput("80", false)
	if got := s.paste("80"); got.setInput.value != "8080" {
		t.Errorf("settings field = %q", got.setInput.value)
	}
}

func TestPasteIgnoredWhereThereIsNowhereToPutIt(t *testing.T) {
	base := addModel(&fakeService{}).(Model)
	cases := map[string]func(Model) Model{
		"confirm": func(m Model) Model { m.confirm = confirmQuit; return m },
		"detail":  func(m Model) Model { m.showDetail = true; return m },
		"help":    func(m Model) Model { m.showHelp = true; return m },
		"routes":  func(m Model) Model { m.screen = ScreenRoutes; return m },
		"busy":    func(m Model) Model { m.adding, m.addBusy = true, true; return m },
		"small":   func(m Model) Model { return m.WithSize(20, 5) },
	}
	for name, setup := range cases {
		m := setup(base).paste("vless://x")
		if m.addInput.value != "" || (m.adding && !m.addBusy) {
			t.Errorf("%s: the paste landed (adding=%v value=%q)", name, m.adding, m.addInput.value)
		}
	}
}

func TestLooksLikeSubscription(t *testing.T) {
	for in, want := range map[string]bool{
		"https://panel.example/sub/abc":   true,
		"http://panel.example/?token=1":   true,
		"http://user:pw@proxy.example:80": false, // an http proxy share link
		"https://proxy.example:443/":      false,
		"vless://id@host:443?type=ws":     false,
		"https://a.example/x https://b/y": false,
		"":                                false,
		"https://%zz":                     false,
		"panel.example/sub/abc":           false,
		"https:///no-host/sub":            false,
	} {
		if got := looksLikeSubscription(in); got != want {
			t.Errorf("looksLikeSubscription(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAddSubscriptionFlow(t *testing.T) {
	svc := &fakeService{
		subAddRes: &app.RefreshResult{Subscription: "Panel", Added: 2},
		listOut:   groupedServers(),
	}
	m := tea.Model(addModel(svc))
	m, _ = m.Update(keyPress("a"))
	m, _ = m.Update(keyPress("tab"))
	if !m.(Model).addSub || !strings.Contains(m.(Model).render(), "Add a subscription") {
		t.Fatalf("tab did not switch to the subscription kind:\n%s", m.(Model).render())
	}
	m = typeKeys(m, "https://panel.example/sub")
	m, cmd := m.Update(keyPress("enter"))
	if cmd == nil || !m.(Model).addBusy {
		t.Fatal("enter did not start the fetch")
	}
	if !strings.Contains(m.(Model).render(), "Fetching") {
		t.Errorf("no progress while fetching:\n%s", m.(Model).render())
	}
	// While the fetch is out, typing and a second Enter do nothing.
	if busy, again := m.Update(keyPress("enter")); again != nil || busy.(Model).addInput.value != "https://panel.example/sub" {
		t.Error("the field was not held during the fetch")
	}
	m, _ = m.Update(runCmd(cmd))
	got := m.(Model)
	if got.adding || len(svc.subAdded) != 1 || svc.subAdded[0] != "https://panel.example/sub" {
		t.Fatalf("adding=%v subAdded=%v", got.adding, svc.subAdded)
	}
	if !strings.Contains(got.flash, "Panel") || !strings.Contains(got.flash, "2 servers") || len(got.servers) != 4 {
		t.Errorf("flash %q, %d servers", got.flash, len(got.servers))
	}

	// Esc gives up on the fetch; its answer then changes nothing it should not.
	m = tea.Model(addModel(svc))
	m, _ = m.Update(keyPress("a"))
	m, _ = m.Update(keyPress("tab"))
	m, _ = m.Update(keyPress("tab"))
	if m.(Model).addSub {
		t.Error("a second tab did not switch back")
	}
	m, _ = m.Update(keyPress("tab"))
	m = typeKeys(m, "https://p/s")
	m, _ = m.Update(keyPress("enter"))
	if m, _ = m.Update(keyPress("esc")); m.(Model).adding || m.(Model).addBusy {
		t.Error("esc did not close a busy overlay")
	}
}

func TestAddSubscriptionFailureSaysWhy(t *testing.T) {
	svc := &fakeService{subAddErr: errors.New("panel said 403\x1b[2J")}
	m := tea.Model(addModel(svc))
	m, _ = m.Update(keyPress("a"))
	m, _ = m.Update(keyPress("tab"))
	m = typeKeys(m, "https://panel.example/sub")
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	got := m.(Model)
	if !got.adding || got.addBusy || !got.addErr {
		t.Fatalf("adding=%v busy=%v err=%v", got.adding, got.addBusy, got.addErr)
	}
	out := got.render()
	if !strings.Contains(out, "panel said 403") || strings.Contains(out, "\x1b") || !strings.Contains(out, "Nothing was stored") {
		t.Errorf("failure not shown, or shown raw:\n%q", out)
	}
	// Editing the value clears the complaint.
	m = typeKeys(m, "x")
	if m.(Model).addErr || m.(Model).addReason != "" {
		t.Error("an edit kept the old complaint")
	}
	// The rich modal says the same in its own colours.
	r := richModel(80, 24)
	r.adding, r.addSub, r.addErr, r.addReason = true, true, true, "panel said 403"
	if out := stripped(r); !strings.Contains(out, "panel said 403") {
		t.Errorf("rich modal:\n%s", out)
	}
	r.addErr, r.addBusy = false, true
	if out := stripped(r); !strings.Contains(out, "Fetching") {
		t.Errorf("rich busy modal:\n%s", out)
	}
}

func TestAddLinkRefusalSaysWhy(t *testing.T) {
	cases := []struct {
		entry app.AddEntry
		want  string
	}{
		{app.AddEntry{Outcome: app.AddedDuplicate, Name: "nl-ams-1"}, "already stored: nl-ams-1"},
		{app.AddEntry{Outcome: app.AddedSentinel, Name: "0.0.0.0", Hint: "hwid"}, "device limit"},
		{app.AddEntry{Outcome: app.AddedFailed, Error: "missing scheme"}, "missing scheme"},
	}
	for _, c := range cases {
		svc := &fakeService{addEntries: []app.AddEntry{c.entry}}
		m := tea.Model(addModel(svc))
		m, _ = m.Update(keyPress("a"))
		m = typeKeys(m, "vless://a vless://b")
		m, cmd := m.Update(keyPress("enter"))
		m, _ = m.Update(runCmd(cmd))
		if len(svc.added) != 1 || len(svc.added[0]) != 2 {
			t.Errorf("links were not split: %v", svc.added)
		}
		if got := m.(Model); !got.adding || !strings.Contains(got.addReason, c.want) {
			t.Errorf("%s: reason %q, want %q", c.entry.Outcome, got.addReason, c.want)
		}
	}
	// A service error is shown as such; a nil service issues nothing.
	svc := &fakeService{addErr: errors.New("store is locked")}
	m := tea.Model(addModel(svc))
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "vless://a")
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	if !strings.Contains(m.(Model).addReason, "store is locked") {
		t.Errorf("reason %q", m.(Model).addReason)
	}
	if svc := (&fakeService{addErr: errAdd}); runCmd(addModel(svc).(Model).addCmd("plain")) == nil {
		t.Error("ImportText's error did not come back")
	}
	bare := New(i18n.Default, present.Profile{Plain: true})
	if bare.addSubCmd("https://p/s") != nil || bare.removeSubCmd("s1") != nil {
		t.Error("a nil service issued a command")
	}
	if firstRefused(app.AddResult{Entries: []app.AddEntry{{Outcome: app.AddedNew}}}) != nil {
		t.Error("a new server read as refused")
	}
}

// subsModel is the grouped library with the left pane focused, where d is
// about the subscription rather than a server.
func subsModel(svc Service) Model {
	m := groupedModel().WithService(svc)
	m.pane = paneSubs
	return m
}

func TestRemoveSubscriptionAsksThenRemoves(t *testing.T) {
	svc := &fakeService{
		subRemoveRes: app.RemoveSubscriptionResult{Removed: []string{"Alpha"}, Servers: 2},
		listOut:      groupedServers()[2:],
	}
	m := tea.Model(subsModel(svc))
	// The left pane has focus on Alpha: d asks about the subscription.
	m, _ = m.Update(keyPress("d"))
	got := m.(Model)
	if got.confirm != confirmRemoveSub || got.confirmID != "s1" || got.confirmCount != 2 {
		t.Fatalf("confirm=%v id=%q count=%d", got.confirm, got.confirmID, got.confirmCount)
	}
	q := got.confirmQuestion()
	if !strings.Contains(q, "Alpha") || !strings.Contains(q, "2 servers") {
		t.Errorf("question %q", q)
	}
	if !got.destructive() || len(got.buttons()) != 2 || got.buttons()[1].variant != btnRed {
		t.Error("the subscription removal is not drawn as a destructive choice")
	}
	// Enter is the safe answer.
	if back, _ := m.Update(keyPress("enter")); back.(Model).confirm != confirmNone || len(svc.subRemoved) != 0 {
		t.Error("enter removed the subscription")
	}
	m, cmd := m.Update(keyPress("y"))
	m, _ = m.Update(runCmd(cmd))
	got = m.(Model)
	if len(svc.subRemoved) != 1 || svc.subRemoved[0] != "s1" {
		t.Errorf("removed %v", svc.subRemoved)
	}
	if len(got.servers) != 2 || !strings.Contains(got.flash, "Alpha") || got.flashErr {
		t.Errorf("servers %d, flash %q", len(got.servers), got.flash)
	}
}

func TestRemoveSubscriptionOneServerAndFailure(t *testing.T) {
	m := subsModel(&fakeService{})
	m.subCursor = 1 // Beta: one server
	next, _ := m.askRemoveFocused()
	if q := next.(Model).confirmQuestion(); !strings.Contains(q, "1 server goes") {
		t.Errorf("question %q", q)
	}
	// The manual bucket is not a subscription: d there does nothing.
	m.subCursor = 2
	if next, _ := m.askRemoveFocused(); next.(Model).confirm != confirmNone {
		t.Error("d asked to remove the manual bucket")
	}
	// An empty library has nothing to ask about.
	empty := New(i18n.Default, present.Profile{Plain: true}).WithSize(100, 24)
	if next, _ := empty.askRemoveSubscription(); next.(Model).confirm != confirmNone {
		t.Error("an empty library asked")
	}
	// A failed removal says so and keeps the library.
	failing := subsModel(&fakeService{subRemoveErr: errors.New("locked")})
	failed, _ := failing.Update(runCmd(failing.removeSubCmd("s1")))
	if got := failed.(Model); !got.flashErr || !strings.Contains(got.flash, "locked") || len(got.servers) != 4 {
		t.Errorf("flash %q err %v servers %d", got.flash, got.flashErr, len(got.servers))
	}
	// An answer that names nothing still reads as a sentence.
	done, _ := m.Update(removeSubDoneMsg{servers: groupedServers()})
	if got := done.(Model); got.flashErr || got.flash == "" {
		t.Errorf("flash %q", got.flash)
	}
}

// A terminal too narrow for two panes never focuses the subscriptions pane, so
// d only ever removes servers there; the palette is the way to a subscription.
func TestNarrowRemovesSubscriptionFromPalette(t *testing.T) {
	m := groupedModel().WithSize(60, 24)
	if m.serversSplit() {
		t.Fatal("width 60 should be a single table")
	}
	open := func(m Model) tea.Model {
		var tm tea.Model = m
		tm, _ = tm.Update(keyPress("ctrl+p"))
		return typeKeys(tm, "remove this sub")
	}
	tm := open(m)
	if n := len(tm.(Model).paletteFiltered()); n != 1 {
		t.Fatalf("palette offered %d entries for the selected subscription", n)
	}
	tm, _ = tm.Update(keyPress("enter"))
	got := tm.(Model)
	if got.palette || got.confirm != confirmRemoveSub || got.confirmCount != 2 || got.confirmID != "s1" {
		t.Errorf("palette=%v confirm=%v id=%q count=%d", got.palette, got.confirm, got.confirmID, got.confirmCount)
	}
	// The manual bucket is not a subscription: the command is not offered, and
	// neither is it on another screen.
	m.subCursor = 2
	if n := len(open(m).(Model).paletteFiltered()); n != 0 {
		t.Errorf("palette offered %d entries for the manual bucket", n)
	}
	m.subCursor, m.screen = 0, ScreenRoutes
	if n := len(open(m).(Model).paletteFiltered()); n != 0 {
		t.Errorf("palette offered %d entries off the servers screen", n)
	}
}
