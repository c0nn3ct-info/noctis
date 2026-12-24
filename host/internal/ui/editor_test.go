package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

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
	// The row under the cursor is typed into as it is; no key is a command there.
	m, _ = m.Update(keyPress("q"))
	if m.(Model).quitting {
		t.Fatal("q quit from inside the editor")
	}
	if m.(Model).editFields[0].value.value != "oneq" {
		t.Errorf("name: %q", m.(Model).editFields[0].value.value)
	}
	// The cursor goes over the rows that can be changed and past the ones that
	// cannot, and comes round.
	seen := map[string]bool{}
	for i := 0; i < len(m.(Model).editFields); i++ {
		m, _ = m.Update(keyPress("down"))
		f, ok := m.(Model).editRow()
		if !ok {
			t.Fatalf("the cursor stands on %q, which takes no typing", f.labelKey)
		}
		seen[f.labelKey] = true
	}
	for _, want := range []string{"tui.edit.name", "tui.edit.address", "tui.edit.port", "tui.edit.uuid"} {
		if !seen[want] {
			t.Errorf("down never reached %s: %v", want, seen)
		}
	}
	at := m.(Model).editCursor
	m, _ = m.Update(keyPress("up"))
	m, _ = m.Update(keyPress("tab"))
	if m.(Model).editCursor != at {
		t.Errorf("up and Tab do not cancel out: %d, want %d", m.(Model).editCursor, at)
	}
	// Enter applies, sending what was changed and nothing else.
	m2, cmd := m.Update(keyPress("enter"))
	if cmd == nil {
		t.Fatal("Enter applied nothing")
	}
	msg := runCmd(cmd)
	if svc.edited.Name == nil || *svc.edited.Name != "oneq" {
		t.Errorf("applied name %v", derefStr(svc.edited.Name))
	}
	if svc.edited.Port != nil || svc.edited.Host != nil || svc.edited.UUID != nil || svc.edited.Password != nil {
		t.Errorf("rows nobody touched were sent: %+v", svc.edited)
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
	if !strings.Contains(esc.(Model).flash, "Nothing was saved") {
		t.Errorf("a draft was dropped in silence: %q", esc.(Model).flash)
	}
	// A form nothing was changed in writes nothing, whichever way it is left.
	same := openEditor(t, svc)
	closed, cmd := same.Update(keyPress("enter"))
	if closed.(Model).editing || cmd != nil || !strings.Contains(closed.(Model).flash, "nothing was changed") {
		t.Errorf("Enter on an untouched form: editing=%v flash=%q", closed.(Model).editing, closed.(Model).flash)
	}
	if left, _ := same.Update(keyPress("esc")); left.(Model).flash != "" {
		t.Errorf("Esc on an untouched form said %q", left.(Model).flash)
	}
}

// A refusal stays at the form with the reason, and the draft is still there.
func TestEditorRefusalKeepsTheForm(t *testing.T) {
	svc := &fakeService{editErr: errors.New("a port is 1 to 65535")}
	m := typeKeys(openEditor(t, svc), "x")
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
	pm, _ = pm.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	pm = typeKeys(pm, "abc")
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
	// Both credentials can be changed, because both exist.
	for range 4 {
		m = typeKeys(m, "1")
		m, _ = m.Update(keyPress("down"))
	}
	m = typeKeys(m, "1") // name, address, port, password and user, in some order
	_, cmd := m.Update(keyPress("enter"))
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
	if got := empty.nextEditable(1); got != 0 {
		t.Errorf("empty form cursor = %d", got)
	}
	if _, ok := empty.editRow(); ok {
		t.Error("an empty form has a row to type into")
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
	// Rename, and have it fetched twice a week.
	m3 := m2
	for _, k := range []string{"backspace", "backspace", "backspace", "backspace", "backspace", "Z"} {
		m3, _ = m3.Update(keyPress(k))
	}
	for _, k := range []string{"up", "backspace", "backspace", "3", "d"} {
		m3, _ = m3.Update(keyPress(k))
	}
	// Enter applies to EditSubscription, not EditServer.
	m4, cmd := m3.Update(keyPress("enter"))
	if cmd == nil {
		t.Fatal("Enter applied nothing")
	}
	msg := runCmd(cmd)
	if svc.subEdited.Name == nil || *svc.subEdited.Name != "Z" {
		t.Errorf("applied name %v", derefStr(svc.subEdited.Name))
	}
	if svc.subEdited.Interval == nil || *svc.subEdited.Interval != 72*time.Hour {
		t.Errorf("interval not carried: %v", svc.subEdited.Interval)
	}
	if svc.subEdited.URL != nil {
		t.Error("an address nobody touched was sent")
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
	// A value that is no time is refused on the form, and nothing is sent: it used
	// to be dropped in silence, and the form closed as if it had been taken.
	m3 := m2
	for _, k := range []string{"down", "down", "backspace", "backspace", "backspace", "2", "4"} {
		m3, _ = m3.Update(keyPress(k))
	}
	m3, cmd = m3.Update(keyPress("enter"))
	if r = m3.(Model); cmd != nil || !r.editing || !strings.Contains(r.render(), "24") || !strings.Contains(r.editErr, "is not a time between fetches") {
		t.Errorf("24 with no unit: editing=%v error=%q", r.editing, r.editErr)
	}
	m3, _ = m3.Update(keyPress("h"))
	if r = m3.(Model); r.editErr != "" {
		t.Error("the refusal outlives the value it was about")
	}
	_, cmd = m3.Update(keyPress("enter"))
	runCmd(cmd)
	if svc.subEdited.Interval == nil || *svc.subEdited.Interval != 24*time.Hour {
		t.Errorf("interval %v", svc.subEdited.Interval)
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
	rm3, cmd := typeKeys(rm2, "x").Update(keyPress("enter"))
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
	if !strings.Contains(out, "Edit subscription") || !strings.Contains(out, "fetch every  1h") {
		t.Errorf("subscription editor did not render its form:\n%s", out)
	}
	// Without a service the commands do nothing rather than panic.
	bare := Model{editID: "s1"}
	if bare.subDetailCmd("s1") != nil || bare.applySubEditCmd(app.EditSubscriptionInput{}) != nil {
		t.Error("a subscription command ran without a service")
	}
	if (Model{}).subDetailCmd("") != nil {
		t.Error("subDetailCmd ran with no ref")
	}
}

func TestIntervals(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"off": 0, "": 0, " Never ": 0, "0": 0, "12h": 12 * time.Hour, "1d": 24 * time.Hour, "7 days": 168 * time.Hour,
		"30 min": 30 * time.Minute, "1h30m": 90 * time.Minute, "1 hour": time.Hour,
	} {
		if got, ok := parseInterval(in); !ok || got != want {
			t.Errorf("%q = %v (%v), want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"24", "soon", "-1h", "5 fortnights", "99999999999d", "d"} {
		if got, ok := parseInterval(in); ok {
			t.Errorf("%q was read as %v", in, got)
		}
	}
	// What the form shows reads back as it was.
	for want, d := range map[string]time.Duration{"off": 0, "1d": 24 * time.Hour, "36h": 36 * time.Hour, "90m": 90 * time.Minute, "1m30s": 90 * time.Second} {
		got := formatInterval(d)
		if back, ok := parseInterval(got); got != want || !ok || back != d {
			t.Errorf("%v shows as %q and reads back as %v", d, got, back)
		}
	}
}

// The line about the row under the cursor does not change the form's height.
func TestSubEditorHints(t *testing.T) {
	m := groupedModel().buildSubEditor(app.SubscriptionSummary{ID: "s1", Name: "h.example", ProfileTitle: "Alpha", URL: "https://h.example/s", IntervalMs: 3_600_000})
	if m.editFields[0].value.value != "Alpha" {
		t.Errorf("the name opens as %q, not as the list has it", m.editFields[0].value.value)
	}
	tall := len(m.editorLines(60))
	for i, want := range []string{"The provider does not see it", "Whoever has this address", "12h, 1d, or off"} {
		m.editCursor = i
		lines := m.editorLines(60)
		if len(lines) != tall || !strings.Contains(strings.Join(lines, " "), want) {
			t.Errorf("row %d: %d lines of %d, want %q in %q", i, len(lines), tall, want, lines)
		}
	}
}

// A new address is fetched from at once: the list under it is still the old one's.
func TestSubscriptionMovedIsFetched(t *testing.T) {
	svc := &fakeService{refreshRes: &app.RefreshResult{Added: 2}}
	m := groupedModel().WithService(svc).buildSubEditor(app.SubscriptionSummary{ID: "s1", Name: "Alpha", URL: "https://a.example/s"})
	m.editCursor = 1
	next, cmd := typeKeys(m, "2").Update(keyPress("enter"))
	applied := runCmd(cmd)
	if svc.subEdited.URL == nil || *svc.subEdited.URL != "https://a.example/s2" || svc.subEdited.Name != nil {
		t.Fatalf("sent %+v", svc.subEdited)
	}
	got, cmd := next.Update(applied)
	if g := got.(Model); g.refreshing == "" || cmd == nil || !strings.Contains(g.flash, "Fetching it from the new address") {
		t.Errorf("refreshing=%q flash=%q", g.refreshing, g.flash)
	}
	busy := next.(Model)
	busy.refreshing = "Beta"
	got, _ = busy.Update(applied)
	if g := got.(Model); g.refreshing != "Beta" || !strings.Contains(g.flash, "r fetches this one") {
		t.Errorf("a second fetch beside the first: %q, %q", g.refreshing, g.flash)
	}
}
