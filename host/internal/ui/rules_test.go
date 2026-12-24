package ui

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
)

// rulesModel is the open page of a profile that is in use, and the service behind
// it with the profile's rules.
func rulesModel(t *testing.T) (Model, *fakeService) {
	t.Helper()
	svc := &fakeService{connOut: newFakeConn("one"), profDetail: app.ProfileDetail{
		ProfileSummary: app.ProfileSummary{ID: "p1", Name: "Home", Final: "direct", Rules: 3},
		ProxyDomains:   []string{"youtube.com"}, DirectDomains: []string{"example.org"}, BlockDomains: []string{"ads.example.net"}}}
	m := base(plainASCII, 100, 24).WithService(svc).WithConfig(noTest).WithProfiles([]app.ProfileSummary{
		{ID: "p0", Name: "Other", Source: "user", Final: "proxy"},
		{ID: "p1", Name: "Home", Source: "user", Active: true, Rules: 3, Final: "direct"},
	})
	m.screen, m.cursor = ScreenRoutes, 1
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	next, _ = next.Update(runCmd(cmd))
	m = next.(Model)
	if !m.rulesOn() || !m.rules.read {
		t.Fatalf("the page is not open: %+v", m.rules)
	}
	return m, svc
}

// rulePress sends keys, running what each gives back until nothing more comes: the
// store answers as it does in the running program.
func rulePress(t *testing.T, m Model, keys ...string) Model {
	t.Helper()
	for _, k := range keys {
		next, cmd := m.Update(keyPress(k))
		m = next.(Model)
		for n := 0; cmd != nil && n < 10; n++ {
			msg := cmd()
			if _, ok := msg.(rulesStoredMsg); !ok {
				break
			}
			next, cmd = m.Update(msg)
			m = next.(Model)
		}
	}
	return m
}

func ruleTexts(m Model) string {
	var out []string
	for _, r := range m.rules.rows {
		out = append(out, r.text()+">"+r.to)
	}
	return strings.Join(append(out, "*>"+m.rules.rest), " ")
}

const homeRules = "example.org>direct youtube.com>proxy ads.example.net>block *>direct"

func TestRulesPageOpensAndCloses(t *testing.T) {
	m, svc := rulesModel(t)
	if svc.profShown != "p1" || ruleTexts(m) != homeRules {
		t.Errorf("shown %q: %s", svc.profShown, ruleTexts(m))
	}
	if m.rowCount() != 4 {
		t.Errorf("%d rows, want the three rules and the rest", m.rowCount())
	}
	for _, key := range []string{"esc", "h", "tab"} {
		back := rulePress(t, m, "j", key)
		if back.rulesOn() || back.screen != ScreenRoutes || back.cursor != 1 {
			t.Errorf("%s: open %v, screen %v, cursor %d", key, back.rulesOn(), back.screen, back.cursor)
		}
	}
	// A digit leaves the page and its screen, and the list is what 2 comes back to.
	away := rulePress(t, m, "4")
	if away.rulesOn() || away.screen != ScreenLog {
		t.Errorf("4: open %v, screen %v", away.rulesOn(), away.screen)
	}
	if back := rulePress(t, away, "2"); back.rulesOn() || back.cursor != 1 {
		t.Errorf("coming back: open %v, cursor %d", back.rulesOn(), back.cursor)
	}
	// o has nothing to open here, and the panel does not take half the page.
	if rulePress(t, m, "o").showDetail {
		t.Error("o opened details over the rules")
	}
}

// The first look at the profiles is at the one in use; after that the cursor is
// where it was left.
func TestRoutesOpenOnTheProfileInUse(t *testing.T) {
	m, _ := rulesModel(t)
	first := base(plainASCII, 100, 24).WithProfiles(m.profiles)
	first = rulePress(t, first, "2")
	if first.cursor != 1 {
		t.Errorf("the cursor is on row %d", first.cursor)
	}
	if first = rulePress(t, first, "k", "1", "2"); first.cursor != 0 {
		t.Errorf("coming back, the cursor is on row %d", first.cursor)
	}
}

// space sends a site the next way, in place; on the last row it changes where the
// rest goes.
func TestRulesMove(t *testing.T) {
	m, svc := rulesModel(t)
	m = rulePress(t, m, "j", " ")
	if want := "example.org>direct youtube.com>direct ads.example.net>block *>direct"; ruleTexts(m) != want || m.cursor != 1 {
		t.Errorf("after space: %s, cursor %d", ruleTexts(m), m.cursor)
	}
	if want := []app.RuleEdit{{Bucket: "proxy", Kind: "domain", Value: "youtube.com", Remove: true},
		{Bucket: "direct", Kind: "domain", Value: "youtube.com"}}; !reflect.DeepEqual(svc.profEdits[0].Rules, want) {
		t.Errorf("stored %+v", svc.profEdits[0].Rules)
	}
	m = rulePress(t, m, " ", " ")
	if ruleTexts(m) != homeRules {
		t.Errorf("three presses do not come round: %s", ruleTexts(m))
	}
	for _, key := range []string{" ", "enter"} {
		if m = rulePress(t, m, "end", key); m.rules.rest == "direct" == (key == " ") {
			t.Errorf("%q on the last row: the rest goes %s", key, m.rules.rest)
		}
	}
	if m.profiles[1].Final != "direct" || m.profiles[1].Rules != 3 {
		t.Errorf("the list behind the page has %+v", m.profiles[1])
	}
}

// Presses that come faster than the store answers are stored one after another.
func TestRulesQueue(t *testing.T) {
	m, svc := rulesModel(t)
	m.cursor = 1
	var first tea.Cmd
	for i := range 3 {
		next, cmd := m.Update(keyPress(" "))
		m = next.(Model)
		switch {
		case i == 0:
			first = cmd
		case cmd != nil:
			t.Fatal("a change was sent while another was on its way")
		}
	}
	// An answer to a read that went out before is older than what is shown.
	next, _ := m.Update(profileDetailMsg{id: "p1", detail: app.ProfileDetail{ProfileSummary: app.ProfileSummary{ID: "p1"}}})
	m = next.(Model)
	if len(m.rules.rows) != 3 {
		t.Error("a stale read replaced the rules")
	}
	// The page is left before the last change is stored; the rest still go, to
	// their own profile.
	next, _ = m.Update(keyPress("esc"))
	m = next.(Model)
	for cmd := first; cmd != nil; {
		msg, ok := cmd().(rulesStoredMsg)
		if !ok {
			break
		}
		if msg.id != "p1" {
			t.Errorf("a change went to %q", msg.id)
		}
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	if len(svc.profEdits) != 3 || !reflect.DeepEqual(svc.profDetail.ProxyDomains, []string{"youtube.com"}) {
		t.Errorf("%d changes stored, through the server %v", len(svc.profEdits), svc.profDetail.ProxyDomains)
	}
}

// d removes without a question, and u takes any change back, to the place it had.
func TestRulesRemoveAndUndo(t *testing.T) {
	m, _ := rulesModel(t)
	m = rulePress(t, m, "j", "d")
	if strings.Contains(ruleTexts(m), "youtube") || !strings.Contains(m.flash, "u puts it back") {
		t.Errorf("after d: %s, said %q", ruleTexts(m), m.flash)
	}
	m = rulePress(t, m, "end", " ", "u", "u")
	if ruleTexts(m) != homeRules || m.cursor != 1 {
		t.Errorf("after u: %s, cursor %d", ruleTexts(m), m.cursor)
	}
	if m = rulePress(t, m, "u"); !m.flashErr {
		t.Error("u with nothing to take back is silent")
	}
	if m = rulePress(t, m, "end", "d"); !strings.Contains(m.flash, "every other site") {
		t.Errorf("d on the last row said %q", m.flash)
	}
	for range maxRuleUndo + 5 {
		m = rulePress(t, m, " ")
	}
	if len(m.rules.undo) != maxRuleUndo {
		t.Errorf("%d changes are kept", len(m.rules.undo))
	}
}

func TestRulesAdd(t *testing.T) {
	m, svc := rulesModel(t)
	// The rest goes directly, so a new rule goes through the server at first.
	m = rulePress(t, m, "a")
	if !m.ruleForm.open || m.ruleForm.to != "proxy" {
		t.Fatalf("a: %+v", m.ruleForm)
	}
	m = typeKeys(m, "netflix.com").(Model)
	m = rulePress(t, m, "tab", "tab", "enter")
	if !strings.Contains(ruleTexts(m), "netflix.com>block") || m.ruleForm.open || m.cursor != 3 {
		t.Errorf("added: %s, open %v, cursor %d", ruleTexts(m), m.ruleForm.open, m.cursor)
	}
	// Several at once, one of them there already and one that goes elsewhere now.
	m = m.paste("https://www.bank.example/login?x=1, EXAMPLE.org\nyoutube.com")
	if !m.ruleForm.open {
		t.Fatal("a paste on the page did not open the field")
	}
	m = rulePress(t, m, "enter")
	want := "example.org>proxy youtube.com>proxy ads.example.net>block netflix.com>block bank.example>proxy *>direct"
	if got := ruleTexts(m); got != want {
		t.Errorf("added:\n%s, want\n%s", got, want)
	}
	if !strings.Contains(m.flash, "2 rules added: through the server") {
		t.Errorf("said %q", m.flash)
	}
	stored := len(svc.profEdits)
	m = rulePress(t, m, "a")
	m = rulePress(t, typeKeys(m, "youtube.com").(Model), "enter")
	if len(svc.profEdits) != stored || !strings.Contains(m.flash, "already") || m.cursor != 1 {
		t.Errorf("a rule that is there: %d changes, said %q, cursor %d", len(svc.profEdits)-stored, m.flash, m.cursor)
	}
	// Where the rest goes through the server, a new rule goes past it.
	m.rules.rest = "proxy"
	if m = rulePress(t, m, "a", "shift+tab"); m.ruleForm.to != "proxy" {
		t.Errorf("shift+tab from directly gives %q", m.ruleForm.to)
	}
	// What is no rule keeps the field open, and Esc puts it away.
	m = rulePress(t, typeKeys(m, "a_b/ $").(Model), "enter")
	if !m.ruleForm.open || !strings.Contains(m.render(), `"$" is not a site's name`) {
		t.Errorf("a bad name:\n%s", m.render())
	}
	if m = rulePress(t, m, "esc"); m.ruleForm.open {
		t.Error("esc left the field open")
	}
}

func TestRulesEdit(t *testing.T) {
	m, _ := rulesModel(t)
	m = rulePress(t, m, "enter")
	if m.ruleForm.from == nil || m.ruleForm.input.value != "example.org" || m.ruleForm.to != "direct" {
		t.Fatalf("enter: %+v", m.ruleForm)
	}
	same := rulePress(t, m, "enter")
	if len(same.rules.undo) != 0 {
		t.Error("saving a rule unchanged is a change")
	}
	two := rulePress(t, typeKeys(m, " two.example").(Model), "enter")
	if !two.ruleForm.open || !strings.Contains(two.render(), "One rule is being changed") {
		t.Errorf("two in the place of one:\n%s", two.render())
	}
	// Renamed to a site another rule names: that rule goes.
	m.ruleForm.input = newInput("youtube.com", false)
	m = rulePress(t, m, "enter")
	if want := "youtube.com>direct ads.example.net>block *>direct"; ruleTexts(m) != want {
		t.Errorf("after the edit: %s", ruleTexts(m))
	}
}

// A profile that comes with a subscription is not changed: the next fetch would
// undo it. The page says so and offers a copy, which opens on its own rules.
func TestRulesOfASubscription(t *testing.T) {
	m, svc := rulesModel(t)
	m.profiles[1].Subscription = "Acme"
	for _, key := range []string{"a", " ", "enter", "d"} {
		if got := rulePress(t, m, key); !strings.Contains(got.flash, "come with «Acme»") || got.ruleForm.open || len(svc.profEdits) != 0 {
			t.Errorf("%q said %q", key, got.flash)
		}
	}
	if m.paste("youtube.com").ruleForm.open {
		t.Error("a paste opened the field")
	}
	svc.profMade = app.ProfileSummary{ID: "p9", Name: "Home copy", Source: "user"}
	next, cmd := rulePress(t, m, "f").Update(keyPress("enter"))
	next, _ = next.Update(runCmd(cmd))
	copied := next.(Model)
	if copied.rules.id != "p9" || !strings.Contains(copied.flash, "«Home copy» is created") || !strings.Contains(copied.render(), "Rules of") {
		t.Errorf("the copy is not open: %+v, said %q", copied.rules, copied.flash)
	}
}

// A session that runs by the profile takes the changes together, when the page is
// left; one that does not is left alone.
func TestRulesReachTheSession(t *testing.T) {
	m, _ := rulesModel(t)
	m = connected(m, "sing-box")
	m.connMeta.ServerID = "s1"
	conn := m.conn.(*fakeConn)
	unchanged := rulePress(t, m, "esc")
	if unchanged.stopping {
		t.Error("leaving the page as it was reconnects")
	}
	m = rulePress(t, m, " ", "j", " ")
	if conn.stopped || !strings.Contains(m.render(), "takes the changes when this page is left") {
		t.Errorf("stopped %v\n%s", conn.stopped, m.render())
	}
	left := rulePress(t, m, "esc")
	if !left.stopping || left.pendingConnect != "s1" || !strings.Contains(left.flash, "Reconnecting") {
		t.Errorf("left: stopping %v, next %q, said %q", left.stopping, left.pendingConnect, left.flash)
	}
	next, _ := left.startConnect("s1")
	if next.(Model).ruleStore.dirty {
		t.Error("a session started after the change still owes it")
	}
	other, _ := rulesModel(t)
	other = connected(other, "sing-box")
	other.profiles = append([]app.ProfileSummary(nil), other.profiles...)
	other.profiles[1].Active = false
	if other = rulePress(t, other, " ", "esc"); other.stopping || other.ruleStore.dirty {
		t.Error("a session that does not run by the profile was restarted")
	}
	// Changed while a session was coming up: it takes them once it is there.
	up := m
	up.conn, up.connecting = nil, true
	up = rulePress(t, up, "esc")
	if !up.ruleStore.dirty {
		t.Fatal("the change is forgotten")
	}
	next, _ = up.Update(connectedMsg{conn: newFakeConn("one")})
	if !next.(Model).stopping {
		t.Error("the session came up with the old rules and keeps them")
	}
}

// The rules in use were changed, and the page was then left by way of another
// profile's: the session is owed them all the same.
func TestRulesOwedAcrossPages(t *testing.T) {
	m, _ := rulesModel(t)
	m = connected(m, "sing-box")
	m.connMeta.ServerID = "s1"
	m = rulePress(t, m, " ")
	next, _ := m.openRules("p0")
	if next = rulePress(t, next, "esc"); !next.stopping || next.pendingConnect != "s1" {
		t.Errorf("stopping %v, dirty %v", next.stopping, next.ruleStore.dirty)
	}
}

// A change that is refused takes the ones made on top of it with it, and leaves
// another profile's to be stored.
func TestRulesRefusedForOneProfile(t *testing.T) {
	m, svc := rulesModel(t)
	first := app.EditProfileInput{Rules: []app.RuleEdit{{Bucket: "proxy", Kind: "domain", Value: "x.io"}}}
	m.ruleStore = ruleStore{busy: "p0", queue: []ruleEdits{{"p0", first}, {"p1", first}}}
	m.rules.undo = []ruleUndo{{}}
	next, cmd := m.rulesStored(rulesStoredMsg{id: "p0", err: errors.New("disk full")})
	got := next.(Model)
	if got.ruleStore.busy != "p1" || len(got.ruleStore.queue) != 0 || len(got.rules.undo) != 1 || !strings.Contains(got.flash, "disk full") {
		t.Errorf("busy %q, %d waiting, %d to undo, said %q", got.ruleStore.busy, len(got.ruleStore.queue), len(got.rules.undo), got.flash)
	}
	if drain(cmd); len(svc.profEdits) != 1 {
		t.Errorf("%d changes stored, want the other profile's", len(svc.profEdits))
	}
}

// The field a rule is typed into has the terminal's cursor in it.
func TestRuleFieldHasACursor(t *testing.T) {
	m, _ := rulesModel(t)
	if m = rulePress(t, m, "a"); m.View().Cursor == nil {
		t.Error("nothing shows where the next character goes")
	}
}

func TestRulesUse(t *testing.T) {
	m, svc := rulesModel(t)
	if m = rulePress(t, m, "R"); !strings.Contains(m.flash, "in use already") {
		t.Errorf("R on the one in use said %q", m.flash)
	}
	global := m
	global.routing = "global"
	next, cmd := global.Update(keyPress("R"))
	runCmd(cmd)
	if next.(Model).effectiveRouting() != "rules" || svc.routingSet != "rules" {
		t.Errorf("R under another routing: %s, stored %q", next.(Model).effectiveRouting(), svc.routingSet)
	}
	m.profiles = append([]app.ProfileSummary(nil), m.profiles...)
	m.profiles[1].Active = false
	_, cmd = m.Update(keyPress("R"))
	runCmd(cmd)
	if svc.profSelected != "p1" {
		t.Errorf("R selected %q", svc.profSelected)
	}
}

// The store can refuse, and another program can change the profile or remove it.
func TestRulesTrouble(t *testing.T) {
	m, svc := rulesModel(t)
	svc.profErr = errors.New("disk full")
	next, cmd := m.Update(keyPress(" "))
	next, cmd = next.Update(runCmd(cmd))
	bad := next.(Model)
	if !strings.Contains(bad.flash, "disk full") || cmd == nil {
		t.Errorf("a refused change said %q", bad.flash)
	}
	// Reading it again fails too, and the page has nothing true to show.
	for _, msg := range drain(cmd) {
		if read, ok := msg.(profileDetailMsg); ok {
			next, _ = bad.Update(read)
		}
	}
	if next.(Model).rulesOn() {
		t.Error("the page shows rules that could not be read")
	}
	svc.profErr = nil
	if next, _ = bad.Update(profileDetailMsg{id: "p7", err: errors.New("x")}); !next.(Model).rulesOn() {
		t.Error("another profile's failure closed the page")
	}

	same := reloadedMsg{profiles: m.profiles, at: goldenNow}
	if next, cmd = m.Update(same); cmd != nil || !next.(Model).rulesOn() {
		t.Error("a reload with nothing new read the rules again")
	}
	more := append([]app.ProfileSummary(nil), m.profiles...)
	more[1].Rules = 9
	if _, cmd = m.Update(reloadedMsg{profiles: more, at: goldenNow}); cmd == nil {
		t.Error("rules changed by another program are not read again")
	}
	next, _ = m.Update(reloadedMsg{profiles: m.profiles[:1], at: goldenNow})
	if gone := next.(Model); gone.rulesOn() || !strings.Contains(gone.flash, "removed by another program") {
		t.Errorf("a removed profile: open %v, said %q", gone.rulesOn(), gone.flash)
	}
	// Until the rules arrive there is nothing to change.
	loading, _ := m.openRules("p1")
	if loading = rulePress(t, loading, "a"); loading.ruleForm.open || loading.rowCount() != 0 || !strings.Contains(loading.render(), "reading the rules") {
		t.Errorf("before the rules arrive:\n%s", loading.render())
	}
}

func TestReadRules(t *testing.T) {
	for in, want := range map[string]string{
		"youtube.com":                             "youtube.com",
		"  YouTube.com ":                          "youtube.com",
		"https://www.youtube.com/watch?v=1#t":     "youtube.com",
		"http://user@example.com:8080/x":          "example.com",
		"example.com/path":                        "example.com",
		"example.com:443":                         "example.com",
		"*.example.com/*":                         "*.example.com",
		"www.com":                                 "www.com",
		".ru":                                     "ru",
		"||ads.example^":                          "ads.example",
		"domain:example.com":                      "example.com",
		"full:example.com":                        "example.com",
		"госуслуги.рф":                            "госуслуги.рф",
		"https://ПРИМЕР.рф/путь":                  "пример.рф",
		"geosite:Netflix":                         "geosite:netflix",
		"GeoIP:ru":                                "geoip:ru",
		`"example.com"`:                           "example.com",
		"a.example,b.example;c.example d.example": "a.example b.example c.example d.example",
		"a.example A.example www.a.example":       "a.example",
		"":                                        "",
		"10.0.0.1":                                "!ip",
		"10.0.0.0/8":                              "!ip",
		"10.0.0.1:80":                             "!ip",
		"[::1]":                                   "!ip",
		"https://10.0.0.1/x":                      "!ip",
		"geosite:":                                "!name",
		"geosite:a b":                             "geosite:a b",
		"regexp:^a.*$":                            "!name",
		"a..b":                                    "!name",
		"ok.example what?!":                       "!name",
		"://":                                     "!name",
	} {
		rules, bad := readRules(in)
		var got []string
		for _, r := range rules {
			got = append(got, r.text())
		}
		text := strings.Join(got, " ")
		if bad.why != "" {
			text = "!" + bad.why
		}
		if text != want {
			t.Errorf("%q reads as %q, want %q", in, text, want)
		}
	}
}

// What a rule covers is said in words, and so is a rule that cannot work.
func TestRuleWords(t *testing.T) {
	m, _ := rulesModel(t)
	for _, c := range []struct {
		r    ruleRow
		want string
	}{
		{ruleRow{"proxy", "domain", "example.com"}, "example.com and every name under it: through the server."},
		{ruleRow{"direct", "domain", "ru"}, "Every site under .ru: directly."},
		{ruleRow{"block", "domain", "ads.*"}, "Names that match ads.*: blocked."},
		{ruleRow{"proxy", "geosite", "netflix"}, "The sites of the list «netflix»: through the server."},
		{ruleRow{"direct", "geoip", "ru"}, "Addresses in Russia: directly."},
		{ruleRow{"proxy", "geosite", "nosuch"}, "geosite:nosuch is not among the lists sing-box knows: it skips this rule, and other cores may not start."},
		{ruleRow{"proxy", "domain", "mail.example.org"}, "No effect: the rule example.org (directly) comes first and covers this site."},
		{ruleRow{"proxy", "domain", "notexample.org"}, "notexample.org and every name under it: through the server."},
	} {
		m.rules.rows = []ruleRow{{"direct", "domain", "example.org"}, {"direct", "geosite", "cn"}, c.r}
		m.cursor = 2
		if got, _ := m.ruleSentence(); got != c.want {
			t.Errorf("%+v says %q, want %q", c.r, got, c.want)
		}
	}
	if got := m.ruleWhat(ruleRow{"direct", "geoip", "private"}); got != "Addresses of the list «private»" {
		t.Errorf("geoip:private is %q", got)
	}
	// While a list's name is typed, the ones that begin so are shown.
	for text, want := range map[string]string{"geoip:r": "beginning: ru", "geosite:zzz": "knows no list of that name", "geosite:netflix": "«netflix»"} {
		m.ruleForm = ruleForm{open: true, to: "proxy", input: newInput(text, false)}
		if note, _ := m.ruleNote(76); !strings.Contains(strings.Join(note, " "), want) {
			t.Errorf("%q: %q", text, note)
		}
	}
}

// The palette and the help know the page's keys, not the list's.
func TestRulesInPaletteAndHelp(t *testing.T) {
	m, _ := rulesModel(t)
	m = rulePress(t, m, "?")
	if out := m.render(); !strings.Contains(out, "add a site or a list") || strings.Contains(out, "create a profile") {
		t.Errorf("help on the page:\n%s", out)
	}
	m = rulePress(t, m, "esc", "ctrl+p")
	m = typeKeys(m, "site").(Model)
	if m = rulePress(t, m, "enter"); !m.ruleForm.open {
		t.Error("the palette's command did not open the field")
	}
	list := base(plainASCII, 80, 24)
	list.screen = ScreenRoutes
	list = rulePress(t, list, "ctrl+p")
	list = typeKeys(list, "open the rules").(Model)
	if list = rulePress(t, list, "enter"); !list.rulesOn() {
		t.Error("the palette's command did not open the page")
	}
}
