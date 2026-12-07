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

func editorModel(svc Service) tea.Model {
	return tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 24).WithService(svc).WithServers([]app.ServerSummary{
		{ID: "1", Name: "old-name", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	}))
}

// openEditor loads the full record and lays it out: what can be changed as a
// field, what cannot shown anyway and said to be read-only (§5.7).
func openEditor(t *testing.T, svc *fakeService) tea.Model {
	t.Helper()
	m := editorModel(svc)
	m, cmd := m.Update(keyPress("e"))
	if cmd == nil {
		t.Fatal("e asked for nothing")
	}
	m, _ = m.Update(runCmd(cmd))
	if !m.(Model).editing {
		t.Fatal("the editor did not open")
	}
	return m
}

func TestEditorOpensOnTheWholeServer(t *testing.T) {
	svc := &fakeService{}
	m := openEditor(t, svc)
	mm := m.(Model)
	if mm.editID != "1" {
		t.Errorf("editing %q", mm.editID)
	}
	labels := make([]string, 0, len(mm.editFields))
	for _, f := range mm.editFields {
		labels = append(labels, f.labelKey)
	}
	for _, want := range []string{"tui.edit.name", "tui.edit.protocol", "tui.edit.address", "tui.edit.port", "tui.edit.uuid"} {
		var found bool
		for _, l := range labels {
			if l == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s field: %v", want, labels)
		}
	}
	out := mm.render()
	if !strings.Contains(out, "Edit server") || !strings.Contains(out, "one") || !strings.Contains(out, "nl.example") {
		t.Errorf("editor:\n%s", out)
	}
	// The protocol is shown and said to be read-only rather than hidden.
	if !strings.Contains(out, "vless") || !strings.Contains(out, "read-only") {
		t.Errorf("the read-only rows are missing:\n%s", out)
	}
	// The credential is never drawn in the clear.
	if strings.Contains(out, "d342d11e") {
		t.Errorf("the uuid was shown unmasked:\n%s", out)
	}
	if !strings.Contains(out, "****") {
		t.Errorf("the uuid is not masked:\n%s", out)
	}
	// A protocol with no password gets no password box.
	for _, f := range mm.editFields {
		if f.labelKey == "tui.edit.password" {
			t.Error("vless was given a password field")
		}
	}
	// A record the store cannot read says so instead of opening an empty form.
	bad := editorModel(&fakeService{detailErr: errors.New("gone")})
	next, _ := bad.Update(serverDetailMsg{err: errors.New("gone")})
	if next.(Model).editing || !next.(Model).flashErr {
		t.Errorf("a failed read opened the editor: %q", next.(Model).flash)
	}
}

// The form moves, types and applies; Esc throws the draft away.
func TestEditorEditsAndApplies(t *testing.T) {
	svc := &fakeService{}
	m := openEditor(t, svc)
	// Enter opens the focused row for typing; the row takes every key then.
	m, _ = m.Update(keyPress("enter"))
	if !m.(Model).editActive {
		t.Fatal("enter did not open the row")
	}
	m, _ = m.Update(keyPress("q"))
	if m.(Model).quitting {
		t.Fatal("q quit from inside the editor")
	}
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).editFields[0].value.value != "oneq" {
		t.Errorf("name: %q", m.(Model).editFields[0].value.value)
	}
	// A read-only row cannot be opened.
	m, _ = m.Update(keyPress("j")) // protocol
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).editActive {
		t.Error("a read-only row opened for typing")
	}
	// Down wraps, up wraps back.
	before := m.(Model).editCursor
	for i := 0; i < len(m.(Model).editFields); i++ {
		m, _ = m.Update(keyPress("j"))
	}
	if m.(Model).editCursor != before {
		t.Errorf("the cursor did not wrap: %d, want %d", m.(Model).editCursor, before)
	}
	m, _ = m.Update(keyPress("k"))
	if m.(Model).editCursor == before {
		t.Error("up did not move")
	}
	// ^s applies, sending only the editable fields.
	m2, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("^s applied nothing")
	}
	msg := runCmd(cmd)
	if svc.edited.Name == nil || *svc.edited.Name != "oneq" {
		t.Errorf("applied name %v", derefStr(svc.edited.Name))
	}
	if svc.edited.Port == nil || *svc.edited.Port != 443 {
		t.Errorf("applied port %v", svc.edited.Port)
	}
	if svc.edited.Password != nil {
		t.Error("a protocol with no password was sent one")
	}
	done, _ := m2.Update(msg)
	if done.(Model).editing {
		t.Error("a successful apply left the editor open")
	}
	if !strings.Contains(done.(Model).flash, "Saved") {
		t.Errorf("apply flash %q", done.(Model).flash)
	}
	// Esc closes without applying.
	esc, _ := m.Update(keyPress("esc"))
	if esc.(Model).editing {
		t.Error("esc left the editor open")
	}
}

// A refusal stays at the form with the reason, and the draft is still there.
func TestEditorRefusalKeepsTheForm(t *testing.T) {
	svc := &fakeService{editErr: errors.New("a port is 1 to 65535")}
	m := openEditor(t, svc)
	m, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m, _ = m.Update(runCmd(cmd))
	mm := m.(Model)
	if !mm.editing {
		t.Fatal("a refusal closed the editor")
	}
	if !strings.Contains(mm.editErr, "1 to 65535") {
		t.Errorf("editErr %q", mm.editErr)
	}
	if !strings.Contains(mm.render(), "1 to 65535") {
		t.Errorf("the reason is not on the form:\n%s", mm.render())
	}
	// A port that is not a number is refused by the store, not silently dropped.
	port := m.(Model)
	for i, f := range port.editFields {
		if f.labelKey == "tui.edit.port" {
			port.editCursor = i
		}
	}
	pm := tea.Model(port)
	pm, _ = pm.Update(keyPress("enter"))
	pm, _ = pm.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	pm = typeKeys(pm, "abc")
	pm, _ = pm.Update(keyPress("enter"))
	in := pm.(Model).editInput()
	if in.Port == nil || *in.Port != -1 {
		t.Errorf("a non-numeric port was not handed to the store to refuse: %v", in.Port)
	}
}

// The apply says what it had to do beyond taking the fields.
func TestEditorFlashNamesTheConsequences(t *testing.T) {
	svc := &fakeService{editRes: app.EditResult{
		Server:      app.ServerSummary{ID: "1", Name: "one"},
		LinkDropped: true,
		Detached:    true,
	}}
	m := openEditor(t, svc)
	mm := m.(Model)
	mm.conn = newFakeConn("one")
	mm.connMeta = ConnMeta{ServerID: "1", Server: "one"}
	got := mm.editFlash(svc.editRes)
	for _, want := range []string{"Saved", "share link", "left its subscription", "running session"} {
		if !strings.Contains(got, want) {
			t.Errorf("flash %q is missing %q", got, want)
		}
	}
	// With none of them it is one sentence.
	plainRes := app.EditResult{Server: app.ServerSummary{ID: "1", Name: "one"}}
	if got := m.(Model).editFlash(plainRes); strings.Contains(got, "share link") {
		t.Errorf("flash %q", got)
	}
}

// A protocol whose credential is a password gets a password box, and an
// unsupported transport shows the token the panel actually sent (§5.7).
func TestEditorFieldsFollowTheProtocol(t *testing.T) {
	svc := &fakeService{detail: &domain.Server{
		ID: "1", Name: "ss", Protocol: "shadowsocks", Host: "h", Port: 8388,
		Password:    "pw",
		Transport:   &domain.Transport{Type: "quic-ish"},
		Unsupported: []string{"no core runs this"},
	}}
	m := openEditor(t, svc)
	mm := m.(Model)
	var haveUUID, havePassword, haveTransport bool
	for _, f := range mm.editFields {
		switch f.labelKey {
		case "tui.edit.uuid":
			haveUUID = true
		case "tui.edit.password":
			havePassword = true
		case "tui.edit.transport":
			haveTransport = true
			if !strings.Contains(f.fixed, "quic-ish") {
				t.Errorf("the unsupported token was not shown: %q", f.fixed)
			}
		}
	}
	if haveUUID || !havePassword || !haveTransport {
		t.Errorf("fields: uuid=%v password=%v transport=%v", haveUUID, havePassword, haveTransport)
	}
	if !strings.Contains(mm.render(), "no core runs this") {
		t.Errorf("the unsupported reason is not shown:\n%s", mm.render())
	}
}

// derefStr reads a pointer field for a message, without panicking on nil.
func derefStr(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// A protocol whose credential is a user gets a user box, and the editor's
// guards: no server under the cursor, no service, an empty form.
func TestEditorGuardsAndUserField(t *testing.T) {
	svc := &fakeService{detail: &domain.Server{
		ID: "1", Name: "sk", Protocol: "socks", Host: "h", Port: 1080,
		User: "u", Password: "p",
	}}
	m := openEditor(t, svc)
	var haveUser bool
	for _, f := range m.(Model).editFields {
		if f.labelKey == "tui.edit.user" {
			haveUser = true
		}
	}
	if !haveUser {
		t.Error("socks was given no user field")
	}
	// Applying sends both credentials, because both exist.
	m, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	runCmd(cmd)
	if svc.edited.User == nil || svc.edited.Password == nil {
		t.Errorf("credentials sent: user=%v password=%v", svc.edited.User, svc.edited.Password)
	}
	// With nothing under the cursor, e asks for nothing.
	bare := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 24).WithService(svc)
	if _, cmd := bare.openEditor(); cmd != nil {
		t.Error("e asked for a server that is not there")
	}
	// With no service at all, nothing is issued.
	noSvc := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 24).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}})
	if _, cmd := noSvc.openEditor(); cmd != nil {
		t.Error("the editor asked with no service behind it")
	}
	noSvc = noSvc.buildEditor(&domain.Server{ID: "1", Name: "one", Protocol: "vless", Host: "h", Port: 1})
	if noSvc.applyEditCmd() != nil {
		t.Error("apply issued a command with no service")
	}
	// An empty form does not divide by its own length.
	empty := noSvc
	empty.editFields = nil
	if got := empty.prevEditable(1); got != 0 {
		t.Errorf("empty form cursor = %d", got)
	}
	// A narrow frame still lays the form out.
	narrow := noSvc
	narrow.width = minWidth
	for _, ln := range strings.Split(narrow.render(), "\n") {
		if present.Width(ln) != minWidth {
			t.Errorf("narrow editor line %d wide: %q", present.Width(ln), ln)
		}
	}
}

// The subscriptions pane edits the subscription its servers group under: e opens
// a form on its name, url and interval, and ^s writes them back without a fetch.
func TestSubscriptionEditorEditsAndApplies(t *testing.T) {
	svc := &fakeService{subDetail: app.SubscriptionSummary{ID: "s1", Name: "Alpha", URL: "https://a.example/sub", IntervalMs: 86_400_000}}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs // focus the subscriptions pane, Alpha selected
	mm, cmd := m.Update(keyPress("e"))
	if cmd == nil {
		t.Fatal("e on a subscription asked for nothing")
	}
	m2, _ := mm.Update(runCmd(cmd)) // the subscription detail arrives
	r := m2.(Model)
	if !r.editing || r.editTarget != targetSubscription || r.editID != "s1" {
		t.Fatalf("subscription editor did not open: editing=%v target=%v id=%q", r.editing, r.editTarget, r.editID)
	}
	labels := make([]string, 0, len(r.editFields))
	for _, f := range r.editFields {
		labels = append(labels, f.labelKey)
	}
	for _, want := range []string{"tui.edit.name", "tui.edit.url", "tui.edit.interval"} {
		found := false
		for _, l := range labels {
			if l == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s field: %v", want, labels)
		}
	}
	// Rename: open the first row, type, close it.
	m3, _ := m2.Update(keyPress("enter"))
	for _, k := range []string{"backspace", "backspace", "backspace", "backspace", "backspace", "Z"} {
		m3, _ = m3.Update(keyPress(k))
	}
	m3, _ = m3.Update(keyPress("enter"))
	// ^s applies to EditSubscription, not EditServer.
	m4, cmd := m3.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("^s applied nothing")
	}
	msg := runCmd(cmd)
	if svc.subEdited.Name == nil || *svc.subEdited.Name != "Z" {
		t.Errorf("applied name %v", derefStr(svc.subEdited.Name))
	}
	if svc.subEdited.Interval == nil || *svc.subEdited.Interval != 24*3600*1e9 {
		t.Errorf("interval not carried: %v", svc.subEdited.Interval)
	}
	done, reload := m4.Update(msg)
	if done.(Model).editing {
		t.Error("a successful apply left the subscription editor open")
	}
	if reload == nil {
		t.Error("the apply did not reload")
	}
	if !strings.Contains(done.(Model).flash, "Saved") {
		t.Errorf("apply flash %q", done.(Model).flash)
	}
}

// e on the manual bucket does nothing: it is not a subscription.
func TestSubscriptionEditorNoOpOnManual(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs
	m.subCursor = 2 // Manual
	mm, cmd := m.Update(keyPress("e"))
	if cmd != nil || mm.(Model).editing {
		t.Error("e opened an editor on the manual bucket")
	}
}

func TestSubscriptionEditorIntervalAndErrors(t *testing.T) {
	// An interval of zero opens as "off"; leaving it "off" sends a zero duration.
	svc := &fakeService{subDetail: app.SubscriptionSummary{ID: "s1", Name: "Alpha", URL: "https://a/sub", IntervalMs: 0}}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs
	mm, cmd := m.Update(keyPress("e"))
	m2, _ := mm.Update(runCmd(cmd))
	r := m2.(Model)
	if r.editFields[2].value.value != "off" {
		t.Errorf("zero interval opened as %q, want off", r.editFields[2].value.value)
	}
	// Type garbage into the interval: an unparseable value is left alone.
	m3 := m2
	m3, _ = m3.Update(keyPress("j")) // url
	m3, _ = m3.Update(keyPress("j")) // interval
	m3, _ = m3.Update(keyPress("enter"))
	for _, k := range []string{"backspace", "backspace", "backspace", "x", "y", "z"} {
		m3, _ = m3.Update(keyPress(k))
	}
	m3, _ = m3.Update(keyPress("enter"))
	_, cmd = m3.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	_ = runCmd(cmd)
	if svc.subEdited.Interval != nil {
		t.Errorf("an unparseable interval was sent: %v", svc.subEdited.Interval)
	}

	// The detail read failing flashes rather than opening a blank form.
	fail := groupedModel().WithService(&fakeService{subDetailErr: errors.New("nope")})
	fail.pane = paneSubs
	fm, cmd := fail.Update(keyPress("e"))
	fm2, _ := fm.Update(runCmd(cmd))
	if fm2.(Model).editing || fm2.(Model).flash == "" {
		t.Error("a failed subscription read opened the editor or said nothing")
	}

	// A refused apply keeps the form open with the reason.
	bad := app.SubscriptionSummary{ID: "s1", Name: "Alpha", URL: "https://a/sub", IntervalMs: 0}
	rej := groupedModel().WithService(&fakeService{subDetail: bad, subEditErr: errors.New("taken")})
	rej.pane = paneSubs
	rm, cmd := rej.Update(keyPress("e"))
	rm2, _ := rm.Update(runCmd(cmd))
	rm3, cmd := rm2.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	rm4, _ := rm3.Update(runCmd(cmd))
	if !rm4.(Model).editing || rm4.(Model).editErr == "" {
		t.Error("a refused subscription apply did not keep the form open with a reason")
	}
}

// The subscription editor renders its own title and rows, and its commands are
// inert without a service.
func TestSubEditorRenderAndGuards(t *testing.T) {
	svc := &fakeService{subDetail: app.SubscriptionSummary{ID: "s1", Name: "Alpha", URL: "https://a/sub", IntervalMs: 3_600_000}}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs
	mm, cmd := m.Update(keyPress("e"))
	m2, _ := mm.Update(runCmd(cmd))
	out := m2.(Model).render()
	if !strings.Contains(out, "Edit subscription") || !strings.Contains(out, "interval") {
		t.Errorf("subscription editor did not render its form:\n%s", out)
	}
	// Without a service the commands do nothing rather than panic.
	bare := Model{editID: "s1"}
	if bare.subDetailCmd("s1") != nil || bare.applySubEditCmd() != nil {
		t.Error("a subscription command ran without a service")
	}
	if (Model{}).subDetailCmd("") != nil {
		t.Error("subDetailCmd ran with no ref")
	}
}
