package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/store"
)

// The tabs stand where they stood when the screen changes, and a click lands on
// the one drawn there.
func TestTabsStandStill(t *testing.T) {
	for _, prof := range []present.Profile{plainASCII, richDark} {
		for _, w := range []int{60, 72, 80, 100, 140} {
			at := map[Screen]int{}
			for s := ScreenServers; s <= screenCount; s++ {
				m := base(prof, w, 24)
				m.screen = s
				row := 0
				if m.rich {
					row = 1
				}
				line := xansi.Strip(strings.Split(m.render(), "\n")[row])
				for _, sp := range m.tabSpans() {
					cut := xansi.Cut(line, sp.x, sp.x+sp.w)
					if cut != sp.text {
						t.Errorf("w=%d screen %d: the tab %q is drawn as %q in %q", w, s, sp.text, cut, line)
					}
					if got, ok := m.tabAt(sp.x + sp.w/2); !ok || got != sp.screen {
						t.Errorf("w=%d screen %d: a click on %q opens %d", w, s, sp.text, got)
					}
					// The full strip of the rich frame does not move at all.
					if m.rich && w >= 80 {
						if x, seen := at[sp.screen]; seen && x != sp.x {
							t.Errorf("w=%d: the tab of %d moves from %d to %d", w, sp.screen, x, sp.x)
						}
						at[sp.screen] = sp.x
					}
				}
			}
		}
	}
}

// A key is a place on the keyboard: a reader typing in another layout presses the
// same one.
func TestKeysInAnotherLayout(t *testing.T) {
	for _, c := range []struct{ typed, want string }{
		{"ф", "a"}, {"й", "q"}, {"ь", "m"}, {"а", "f"}, {".", "/"}, {",", "?"}, {"Ф", "A"}, {"К", "R"},
		{"ش", "a"}, {"ض", "q"}, {"؟", "?"}, {"۲", "2"}, {"٣", "3"}, {"ש", "a"}, {"α", "a"}, {"і", "s"},
		{"a", "a"}, {"界", "界"},
	} {
		if got := asCommand(keyPress(c.typed)).String(); got != c.want {
			t.Errorf("%q reads as %q, want %q", c.typed, got, c.want)
		}
	}
	// A terminal that says which key it was is believed for a letter in no table.
	if got := asCommand(tea.KeyPressMsg{Code: 'ა', Text: "ა", BaseCode: 'a'}); got.String() != "a" {
		t.Errorf("a key with its place given reads as %q", got)
	}
	if got := asCommand(tea.KeyPressMsg{Code: 'ა', Text: "ა", BaseCode: 'a', Mod: tea.ModShift}); got.String() != "A" {
		t.Errorf("the same with shift reads as %q", got)
	}
	// With ctrl held it is a chord, and it is left alone.
	chord := tea.KeyPressMsg{Code: 'ф', Mod: tea.ModCtrl}
	if got := asCommand(chord); got != chord {
		t.Errorf("a chord became %q", got)
	}
	// End to end: the add form opens, and inside it the letter is a letter.
	m := tea.Model(connModel(&fakeService{}))
	m, _ = m.Update(keyPress("ф"))
	if !m.(Model).adding {
		t.Fatal("ф did not open the add form")
	}
	m, _ = m.Update(keyPress("ф"))
	if got := m.(Model).addInput.value; got != "ф" {
		t.Errorf("typed into the field: %q", got)
	}
}

// One thing moves, only while something is awaited, and only when the reader has
// not switched movement off.
func TestSpinnerRunsOnlyWhileBusy(t *testing.T) {
	prof := plainASCII
	prof.Motion = true
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(New(i18n.Default, prof).WithSize(80, 24).WithService(svc).WithConfig(noTest).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, cmd := m.Update(keyPress("enter"))
	if !m.(Model).spinning || cmd == nil {
		t.Fatal("connecting does not move")
	}
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		seen[m.(Model).cardMark(true)] = true
		m, cmd = m.Update(spinMsg{at: time.Now()})
		if cmd == nil {
			t.Fatal("the spinner stopped while connecting")
		}
	}
	if len(seen) != len(spinASCII) {
		t.Errorf("frames seen: %v", seen)
	}
	m, _ = m.Update(connectedMsg{conn: svc.connOut})
	if m, cmd = m.Update(spinMsg{at: time.Now()}); m.(Model).spinning || cmd != nil {
		t.Error("the spinner went on with nothing awaited")
	}
	if got := m.(Model).cardMark(false); got != "*" {
		t.Errorf("at rest the mark is %q", got)
	}
	// In a window nobody looks at nothing moves.
	busy := m.(Model)
	busy.connecting, busy.focused = true, false
	if next, cmd := busy.stepSpinner(time.Now()); next.(Model).spinning || cmd != nil {
		t.Error("the spinner runs in the background")
	}
	// Movement off: the words are the same, and the mark stands still.
	still := New(i18n.Default, plainASCII).WithSize(80, 24)
	still.pinging = map[string]bool{"1": true}
	if got := still.busyNote(); got != "Checking 1 server" && !strings.HasPrefix(got, "Checking 1 server") {
		t.Errorf("still note %q", got)
	}
	still.profile.Motion = true
	if got := still.busyNote(); !strings.HasPrefix(got, "| Checking") {
		t.Errorf("moving note %q", got)
	}
	uni := New(i18n.Default, plainUnicode)
	uni.profile.Motion = true
	if got := uni.spinner("x"); got != spinUnicode[0] {
		t.Errorf("unicode frame %q", got)
	}
	if msg, ok := spinCmd()().(spinMsg); !ok || msg.at.IsZero() {
		t.Error("the step carries no time")
	}
}

// The line over the table, clause by clause.
func TestGroupLineClauses(t *testing.T) {
	at := goldenNow
	usage := func(used, total, expire int64) *domain.Usage {
		return &domain.Usage{Download: used, Total: total, Expire: expire}
	}
	const gib = 1 << 30
	for _, c := range []struct {
		name string
		sub  app.SubscriptionSummary
		want string
		tone tone
	}{
		{"no allowance", app.SubscriptionSummary{Usage: usage(3*gib, 0, 0)}, "3.0 GiB used", toneDim},
		{"plenty", app.SubscriptionSummary{Usage: usage(10*gib, 100*gib, 0)}, "10 GiB of 100 GiB used", toneDim},
		{"nearly out", app.SubscriptionSummary{Usage: usage(91*gib, 100*gib, 0)}, "91 GiB of 100 GiB used", toneWarn},
		{"out", app.SubscriptionSummary{Usage: usage(100*gib, 100*gib, 0)}, "100 GiB of 100 GiB used", toneBad},
		{"a month", app.SubscriptionSummary{Usage: usage(0, 0, at.Add(30*24*time.Hour).Unix())}, "30 days left", toneDim},
		{"days", app.SubscriptionSummary{Usage: usage(0, 0, at.Add(49*time.Hour).Unix())}, "2 days left", toneWarn},
		{"today", app.SubscriptionSummary{Usage: usage(0, 0, at.Add(3*time.Hour).Unix())}, "less than a day left", toneBad},
		{"over", app.SubscriptionSummary{Usage: usage(0, 0, at.Add(-time.Hour).Unix())}, "expired", toneBad},
		{"failed, no reason", app.SubscriptionSummary{LastError: &store.SubscriptionError{}}, "refresh failed", toneBad},
		{"just now", app.SubscriptionSummary{LastSucceededAt: at.Unix()}, "updated just now", toneDim},
		{"minutes", app.SubscriptionSummary{LastSucceededAt: at.Add(-12 * time.Minute).Unix()}, "updated 12 min ago", toneDim},
		{"days ago", app.SubscriptionSummary{LastSucceededAt: at.Add(-50 * time.Hour).Unix()}, "updated 2 days ago", toneDim},
	} {
		c.sub.ID, c.sub.Name = "s-acme", "acme"
		m := base(plainASCII, 120, 24).WithClock(at).WithSubscriptions([]app.SubscriptionSummary{c.sub})
		found := false
		for _, p := range m.groupParts(true) {
			if strings.Contains(p.text, c.want) {
				found = true
				if p.tone != c.tone {
					t.Errorf("%s: tone %d, want %d", c.name, p.tone, c.tone)
				}
			}
		}
		if !found || !strings.Contains(m.render(), c.want) {
			t.Errorf("%s: no %q in\n%s", c.name, c.want, m.render())
		}
	}
	// Nothing used and nothing sold is nothing said: a zero would read as a fact.
	m := base(plainASCII, 120, 24).WithClock(at).WithSubscriptions([]app.SubscriptionSummary{{ID: "s-acme", Name: "acme", Usage: usage(0, 0, 0)}})
	if parts := m.groupParts(true); len(parts) != 1 {
		t.Errorf("an empty report says %v", parts)
	}
	// Without a clock no time is claimed.
	if _, ok := (Model{cat: i18n.Default}).expiryPart(at.Unix()); ok {
		t.Error("an expiry was counted to no date")
	}
	if got := (Model{}).groupParts(false); got != nil {
		t.Errorf("an empty library has %v", got)
	}
	// A first clause wider than the line is cut rather than dropped.
	narrow := base(plainASCII, 60, 24)
	if got := narrow.groupLine(8, false); present.Width(got) != 8 {
		t.Errorf("a pinched line: %q", got)
	}
}

func TestAges(t *testing.T) {
	m := Model{cat: i18n.Default}
	for d, want := range map[time.Duration]string{
		20 * time.Second: "under a minute", 5 * time.Minute: "5 min", 125 * time.Minute: "2 h 5 min", 53 * time.Hour: "2 d 5 h",
	} {
		if got := m.fmtAge(d); got != want {
			t.Errorf("fmtAge(%v) = %q, want %q", d, got, want)
		}
	}
	// A clock that ran backwards measures nothing.
	m.now = goldenNow
	if _, ok := m.since(goldenNow.Add(time.Minute)); ok {
		t.Error("a moment in the future has an age")
	}
}

// Bits are what a provider sells a line in.
func TestRateInBits(t *testing.T) {
	m := Model{config: []app.ConfigEntry{{Name: "speedUnit", Value: "bits"}}}
	for n, want := range map[int64]string{100: "800 bit/s", 125_000: "1.0 Mbit/s", 1_250: "10 kbit/s", 0: fmtRate(0)} {
		if got := m.rate(n); got != want {
			t.Errorf("rate(%d) = %q, want %q", n, got, want)
		}
	}
	if got := (Model{}).rate(2048); got != fmtRate(2048) {
		t.Errorf("bytes: %q", got)
	}
}

// A subscription stored under its host goes by the name its panel gives it; one
// the reader named keeps that name.
func TestSubscriptionTitle(t *testing.T) {
	host := app.SubscriptionSummary{ID: "a", Name: "panel.example", URL: "https://panel.example/sub", ProfileTitle: "Acme VPN"}
	named := app.SubscriptionSummary{ID: "b", Name: "Mine", URL: "https://panel.example/sub", ProfileTitle: "Acme VPN"}
	plain := app.SubscriptionSummary{ID: "c", Name: "panel.example", URL: "https://panel.example/sub"}
	for _, c := range []struct {
		sub  app.SubscriptionSummary
		want string
	}{{host, "Acme VPN"}, {named, "Mine"}, {plain, "panel.example"}} {
		if got := subName(c.sub); got != c.want {
			t.Errorf("%s is called %q, want %q", c.sub.ID, got, c.want)
		}
	}
	m := New(i18n.Default, plainASCII).WithSubscriptions([]app.SubscriptionSummary{host})
	if m.subTitle("a", "x") != "Acme VPN" || m.subTitle("zz", "x") != "x" {
		t.Error("subTitle")
	}
}

// A setting about the interface changes the interface as it is saved, and the
// message says what does not take effect at once.
func TestSettingsTakeEffectWhenSaved(t *testing.T) {
	m := New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}).
		WithSize(90, 24).WithConfig([]app.ConfigEntry{{Group: "connection", Name: "socksPort", Value: "1080"}}).WithTUN(true, "")
	m.setEdits = map[string]string{"theme": "light", "socksPort": "1090"}

	got := m.saved([][2]string{{"theme", "light"}, {"mouse", "true"}, {"motion", "true"}, {"clipboard", "true"}, {"defaultMode", "2"}})
	if got.profile.Theme != "light" || !got.rich || !got.profile.Mouse || !got.profile.Motion || !got.clipboard || got.mode != 2 {
		t.Errorf("after saving: %+v clipboard=%v mode=%d", got.profile, got.clipboard, got.mode)
	}
	if len(got.setEdits) != 1 || got.setEdits["socksPort"] != "1090" || len(m.setEdits) != 2 {
		t.Errorf("drafts left: %v (before: %v)", got.setEdits, m.setEdits)
	}
	if strings.Contains(got.flash, "restart") || strings.Contains(got.flash, i18n.Default.T("tui.settings.restart")) {
		t.Errorf("message: %q", got.flash)
	}
	got = m.saved([][2]string{{"glyphs", "ascii"}})
	if got.rich || !got.glyphs.ASCII() {
		t.Error("ASCII glyphs did not take effect")
	}
	if back := got.saved([][2]string{{"glyphs", "unicode"}}); !back.rich {
		t.Error("and back")
	}
	for _, e := range [][2]string{{"theme", "auto"}, {"color", "never"}} {
		if got = m.saved([][2]string{e}); !strings.Contains(got.flash, i18n.Default.T("tui.settings.restart")) {
			t.Errorf("%v: %q does not say it waits for a restart", e, got.flash)
		}
	}
	// A live session keeps its port and its reach until it reconnects.
	live := m
	live.conn = newFakeConn("one")
	got = live.saved([][2]string{{"socksPort", "1090"}, {"defaultMode", "2"}})
	if got.mode != 0 || !strings.Contains(got.flash, i18n.Default.T("tui.settings.reconnect")) {
		t.Errorf("mode %d, message %q", got.mode, got.flash)
	}
	// Refused: the setting is named by its title, and the ones that took stay.
	next, _ := m.Update(settingsSavedMsg{saved: [][2]string{{"theme", "light"}}, name: "socksPort", err: errors.New("must be a port")})
	if mm := next.(Model); mm.setErr == "" || mm.profile.Theme != "light" || !strings.Contains(mm.flash, "Proxy port") {
		t.Errorf("a refusal: %q / %q", mm.setErr, mm.flash)
	}
}

// Any server is a few letters of its name away, from any screen.
func TestPaletteFindsServers(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("near")}
	m := tea.Model(speedModel(svc))
	m, _ = m.Update(keyPress("4"))
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "elsew")
	if !strings.Contains(m.(Model).render(), "Connect to elsewhere") {
		t.Fatalf("the server is not offered:\n%s", m.(Model).render())
	}
	m, cmd := m.Update(keyPress("enter"))
	got := m.(Model)
	if got.screen != ScreenServers || !got.connecting || got.connectID != "6" || cmd == nil {
		t.Errorf("screen %d, connecting %v to %q", got.screen, got.connecting, got.connectID)
	}
	if s, _ := got.focusedServer(); s.ID != "6" {
		t.Errorf("the cursor stayed on %q", s.Name)
	}
	// While one is on its way there is nothing to offer, and neither the server in
	// use nor one no core runs is a choice.
	if e := got.paletteServers("near"); e != nil {
		t.Errorf("offered while connecting: %d", len(e))
	}
	idle := speedModel(svc)
	idle.conn, idle.connMeta = newFakeConn("near"), ConnMeta{ServerID: "2"}
	if e := idle.paletteServers("near"); len(e) != 0 {
		t.Error("the server in use is offered")
	}
	if e := idle.paletteServers("norun"); len(e) != 0 {
		t.Error("a server no core runs is offered")
	}
	many := New(i18n.Default, plainASCII).WithServers(manyServers(40))
	if e := many.paletteServers("connect"); len(e) != maxPaletteServers {
		t.Errorf("%d servers offered, want %d", len(e), maxPaletteServers)
	}
}

// A command that cannot run is listed with the reason, and choosing it says it.
func TestPaletteSaysWhyNot(t *testing.T) {
	m := tea.Model(New(i18n.Default, plainASCII).WithSize(100, 24).WithService(&fakeService{}))
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "disconnect")
	if out := m.(Model).render(); !strings.Contains(out, "Disconnect") {
		t.Fatalf("not listed:\n%s", out)
	}
	m, cmd := m.Update(keyPress("enter"))
	if cmd != nil || m.(Model).flash != i18n.Default.T("tui.off.session") {
		t.Errorf("choosing it: %q", m.(Model).flash)
	}
}

// The add form says what it makes of what is in the field, before anything is
// sent anywhere.
func TestAddSaysWhatItReads(t *testing.T) {
	m := New(i18n.Default, plainASCII).WithSize(80, 24)
	for _, c := range []struct {
		value string
		sub   bool
		want  string
	}{
		{"", false, "tui.add.what"},
		{"https://panel.example/sub", true, "tui.add.is.sub"},
		{"http://user:pw@host:8080", false, "tui.add.is.proxy"},
		{"hello there", false, "tui.add.is.unknown"},
		{"dmxlc3M6Ly9hYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5eg==", false, "tui.add.is.text"},
	} {
		m.adding, m.addInput, m.addSub = true, newInput(c.value, false), c.sub
		if out := oneLine(m.render()); !strings.Contains(out, oneLine(i18n.Default.T(c.want))) {
			t.Errorf("%q: want %q in\n%s", c.value, i18n.Default.T(c.want), m.render())
		}
	}
	m.addInput = newInput("vless://a vless://b vless://c", false)
	if out := m.render(); !strings.Contains(out, "3 share links") {
		t.Errorf("three links:\n%s", out)
	}
	// The box is the same height whatever it says.
	heights := map[int]bool{}
	for _, v := range []string{"", "x", "vless://a", "https://panel.example/sub"} {
		m.addInput = newInput(v, false)
		heights[len(m.addLines(60))] = true
	}
	if len(heights) != 1 {
		t.Errorf("the form is %v lines tall", heights)
	}
	// Fetching moves when movement is on, and says so in words either way.
	m.addBusy, m.profile.Motion = true, true
	if note, _ := m.addNote(60); !strings.HasPrefix(note[0], "| ") {
		t.Errorf("fetching: %q", note)
	}
}

// Links that were read and links that were refused are both counted, and the
// first refusal says why.
func TestAddCountsTheRefused(t *testing.T) {
	m := New(i18n.Default, plainASCII).WithSize(100, 24).WithServers(speedServers())
	refused := app.AddEntry{Outcome: app.AddedDuplicate, Name: "near"}
	m.showAdded(addDoneMsg{added: 2, skipped: 1, refused: &refused, first: "2"})
	if !strings.Contains(m.flash, "2") || !strings.Contains(m.flash, "1") {
		t.Errorf("message %q", m.flash)
	}
	if s, _ := m.focusedServer(); s.ID != "2" {
		t.Errorf("the cursor is on %q, not on what was added", s.Name)
	}
	m.showAdded(addDoneMsg{sub: "Acme", subID: "a", added: 0})
	if !m.flashErr || !strings.Contains(m.flash, "A") {
		t.Errorf("a subscription with no servers: %q", m.flash)
	}
	// An answer with no id is not the bucket with no id.
	m.showAdded(addDoneMsg{sub: "Acme", added: 3})
	if !strings.Contains(m.flash, "Acme") {
		t.Errorf("message %q", m.flash)
	}
}
