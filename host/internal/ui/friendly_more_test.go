package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/store"
)

// The terminal's own cursor stands where the next character goes, in every field
// and on both paths: an input method draws its candidates there, and a screen
// reader reads from there. With no field open there is none.
func TestTextCursorIsWhereTheTextIs(t *testing.T) {
	for _, prof := range []present.Profile{plainASCII, richDark} {
		for name, open := range map[string]func(Model) Model{
			"add": func(m Model) Model {
				m.adding, m.addInput = true, newInput("vless://абв", false)
				return m
			},
			"filter": func(m Model) Model {
				m.filtering, m.filter, m.filterInput = true, "вб", newInput("вб", false)
				return m
			},
			"palette": func(m Model) Model {
				m.palette, m.paletteInput = true, newInput("serv", false)
				return m
			},
			"rename": func(m Model) Model {
				m.screen, m.renaming, m.renameKind, m.renameInput = ScreenRoutes, true, renameNewProfile, newInput("work", false)
				return m
			},
			"setting": func(m Model) Model {
				m.screen, m.setPane, m.setField, m.setEditing, m.setInput = ScreenSettings, paneFields, 1, true, newInput("1080", false)
				return m
			},
		} {
			m := open(base(prof, 90, 24))
			v := m.View()
			if v.Cursor == nil {
				t.Errorf("%s: no cursor while typing", name)
				continue
			}
			lines := strings.Split(xansi.Strip(m.render()), "\n")
			before := xansi.Cut(lines[v.Cursor.Y], 0, v.Cursor.X)
			want := map[string]string{"add": "абв", "filter": "вб", "palette": "serv", "rename": "work", "setting": "1080"}[name]
			if !strings.HasSuffix(before, want) {
				t.Errorf("%s: the cursor stands after %q, want after %q", name, before, want)
			}
		}
		idle := base(prof, 90, 24)
		if v := idle.View(); v.Cursor != nil {
			t.Error("a cursor with no field open")
		}
	}
}

// The reload takes the routing another process set, unless this one has changed it
// since the read began: that answer is older than the reader's own choice.
func TestReloadTakesTheRouting(t *testing.T) {
	m := base(plainASCII, 80, 24)
	m.routingGen = 4
	got, _ := m.Update(reloadedMsg{routing: "direct", routingGen: 4, servers: goldenServers, profiles: goldenProfiles})
	if got.(Model).routing != "direct" {
		t.Error("a change made elsewhere was not taken")
	}
	got, _ = m.Update(reloadedMsg{routing: "direct", routingGen: 3, servers: goldenServers, profiles: goldenProfiles})
	if got.(Model).routing != "rules" {
		t.Error("an answer older than the reader's choice replaced it")
	}
}

// On the tunnels screen this window's own session is marked and stopped the way
// the servers screen stops it: through its stream, not through a request to
// itself.
func TestOwnSessionOnTheTunnelsScreen(t *testing.T) {
	m, svc := live(t)
	mm := m.(Model).WithSize(110, 24).WithSessions([]Session{
		{ID: "sess-one", Server: "one", Surface: "tui", Core: "sing-box", Lifecycle: "active", Alive: true},
		{ID: "other", Server: "two", Surface: "cli", Core: "sing-box", Lifecycle: "active", Alive: true},
	})
	mm.screen = ScreenTunnels
	out := mm.render()
	if !strings.Contains(out, ">* one") || !strings.Contains(out, "opened by: this window") {
		t.Errorf("the session is not marked as this window's:\n%s", out)
	}
	next, cmd := tea.Model(mm).Update(keyPress("x"))
	if !next.(Model).stopping || len(svc.stopped) != 0 {
		t.Errorf("stopping=%v, asked by request: %v", next.(Model).stopping, svc.stopped)
	}
	drain(cmd)
	if !svc.connOut.stopped {
		t.Error("the session was not stopped")
	}
}

// Traffic gives the addresses their lines on a short frame, and says how long the
// session has been up.
func TestTrafficOnAShortFrame(t *testing.T) {
	m := cardStates(base(plainASCII, 80, 24))["local"]
	m.screen, m.trafOK = ScreenTraffic, true
	m.trafDown, m.trafUp = 1<<20, 1<<10
	seedTraffic(&m)
	if out := m.render(); !strings.Contains(out, "1 h 23 min") {
		t.Errorf("no duration:\n%s", out)
	}
	m.height = 14
	if out := m.render(); !strings.Contains(out, "socks5://127.0.0.1:1080") {
		t.Errorf("the short frame lost the address:\n%s", out)
	}
	m.screen, m.conn, m.connecting = ScreenLog, nil, true
	if out := m.render(); !strings.Contains(out, "Starting the core") {
		t.Errorf("the log while connecting:\n%s", out)
	}
}

// An http link can be a proxy or a subscription: Tab says which.
func TestTabSwitchesTheReading(t *testing.T) {
	m := tea.Model(addModel(&fakeService{}))
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "https://host:8443")
	if m.(Model).addSub {
		t.Fatal("a bare https address was read as a subscription")
	}
	m, _ = m.Update(keyPress("tab"))
	m = typeKeys(m, "0")
	if !m.(Model).addSub {
		t.Error("the choice did not hold while typing on")
	}
	m, _ = m.Update(keyPress("esc"))
	m, _ = m.Update(keyPress("a"))
	m = typeKeys(m, "vless://x")
	if m, _ = m.Update(keyPress("tab")); m.(Model).addSub {
		t.Error("tab turned a share link into a subscription")
	}
}

// On a wide frame the reference is one page in two columns; on a short one it
// turns by pages.
func TestHelpColumnsAndPages(t *testing.T) {
	m := New(i18n.Default, plainASCII).WithSize(140, 24)
	m.showHelp = true
	out := m.render()
	if !containsAll(out, "Connection", "Servers", "Moving around", "Everywhere") || strings.Contains(out, "scroll") {
		t.Errorf("the reference is not on one page:\n%s", out)
	}
	short := tea.Model(New(i18n.Default, plainASCII).WithSize(80, 14))
	short, _ = short.Update(keyPress("?"))
	short, _ = short.Update(keyPress("pgdown"))
	if short.(Model).helpTop == 0 {
		t.Error("page down did not turn the page")
	}
	short, _ = short.Update(keyPress("pgup"))
	if short.(Model).helpTop != 0 || !short.(Model).showHelp {
		t.Error("page up did not turn it back")
	}
}

// The settings form: Escape goes from the fields to the sections and from there
// home, a section taller than the frame scrolls, and a field being typed in takes
// every key.
func TestSettingsFormMoves(t *testing.T) {
	many := make([]app.ConfigEntry, 0, 30)
	for i := 0; i < 30; i++ {
		many = append(many, app.ConfigEntry{Group: "connection", Name: "opt" + itoaTest(i), Value: "v", Help: "help " + itoaTest(i)})
	}
	mm := New(i18n.Default, plainASCII).WithSize(90, 18).WithService(&fakeService{}).WithConfig(many)
	mm.screen = ScreenSettings
	m := tea.Model(mm)
	m, _ = m.Update(keyPress("tab"))
	for i := 0; i < 29; i++ {
		m, _ = m.Update(keyPress("down"))
	}
	if out := m.(Model).render(); !strings.Contains(out, "opt29") || !strings.Contains(out, "help 29") {
		t.Errorf("the last setting is out of sight:\n%s", out)
	}
	m, _ = m.Update(keyPress("enter"))
	if !m.(Model).setEditing {
		t.Fatal("enter did not open the field")
	}
	m = typeKeys(m, "q")
	if got := m.(Model); got.quitting || got.setInput.value != "vq" {
		t.Errorf("typing q: quitting=%v, field %q", got.quitting, got.setInput.value)
	}
	m, _ = m.Update(keyPress("esc"))
	m, _ = m.Update(keyPress("esc"))
	if got := m.(Model); got.setPane != paneSections || got.screen != ScreenSettings {
		t.Error("escape did not go back to the sections")
	}
	if m, _ = m.Update(keyPress("esc")); m.(Model).screen != ScreenServers {
		t.Error("escape in the sections did not go home")
	}
	// A setting this version has no words for still has its own.
	if got := mm.settingHelp(many[3]); got != "help 3" {
		t.Errorf("help %q", got)
	}
}

// A notice the panel put among the servers is called one, and a server over UDP
// says why it has no figure.
func TestRowsThatAreNotOrdinaryServers(t *testing.T) {
	m := New(i18n.Default, plainASCII).WithSize(110, 24).WithServers([]app.ServerSummary{
		{ID: "1", Name: "quic", Protocol: "hysteria2", UDP: true}, {ID: "2", Name: "Traffic: 3 GB left", Protocol: "vless", Sentinel: "expired"},
	})
	if out := m.render(); !strings.Contains(out, "a notice") || !strings.Contains(out, "udp") {
		t.Errorf("rows:\n%s", out)
	}
	m.showDetail = true
	if out := oneLine(m.render()); !strings.Contains(out, oneLine(i18n.Default.T("tui.lat.udp.why"))) {
		t.Errorf("the details do not say why there is no figure:\n%s", m.render())
	}
}

// Keys with nothing to act on say so rather than doing nothing.
func TestKeysWithNothingToActOn(t *testing.T) {
	empty := New(i18n.Default, plainASCII).WithSize(80, 24).WithService(&fakeService{})
	for _, k := range []string{"/", "f", "s", "p", "enter", "e", "d", "y", "x", "c"} {
		m, cmd := tea.Model(empty).Update(keyPress(k))
		if cmd != nil || m.(Model).flash == "" || m.(Model).filtering {
			t.Errorf("%s on an empty library: message %q", k, m.(Model).flash)
		}
	}
	empty.screen = ScreenRoutes
	for _, k := range []string{"enter", "e", "f", "d", "s", "R"} {
		m, cmd := tea.Model(empty).Update(keyPress(k))
		if cmd != nil || m.(Model).flash == "" || m.(Model).renaming {
			t.Errorf("%s with no profiles: message %q", k, m.(Model).flash)
		}
	}
	// While one connection is on its way another does not start.
	busy := base(plainASCII, 80, 24)
	busy.connecting = true
	if m, cmd := tea.Model(busy).Update(keyPress("enter")); cmd != nil || m.(Model).flash != i18n.Default.T("tui.off.connecting") {
		t.Errorf("enter while connecting: %q", m.(Model).flash)
	}
	if m, cmd := busy.connectTo("bbbb2222"); cmd != nil || m.(Model).connectID != "" {
		t.Error("a second start began")
	}
}

// The clock the reload carries moves the ages on the screen, and never back.
func TestClockMovesForward(t *testing.T) {
	m := cardStates(base(plainASCII, 80, 24))["local"]
	got, _ := m.Update(reloadedMsg{at: goldenNow.Add(10 * time.Minute), servers: goldenServers})
	if out := got.(Model).render(); !strings.Contains(out, "1 h 33 min") {
		t.Errorf("ten minutes on:\n%s", out)
	}
	got, _ = got.Update(reloadedMsg{at: goldenNow, servers: goldenServers})
	if out := got.(Model).render(); !strings.Contains(out, "1 h 33 min") {
		t.Errorf("the clock went back:\n%s", out)
	}
	if ok := (Model{svc: &fakeService{tunOK: true}}).tunSupportCmd()().(tunSupportMsg); !ok.ok {
		t.Error("the answer about the whole machine was lost")
	}
}

// Direct routing is said on its own screen too.
func TestRoutingDirectIsSpelledOut(t *testing.T) {
	m := base(plainASCII, 90, 24).WithRouting("direct")
	m.screen = ScreenRoutes
	if out := m.render(); !strings.Contains(out, "*D nothing") || !strings.Contains(out, i18n.Default.T("tui.routing.direct.what")) {
		t.Errorf("direct:\n%s", out)
	}
}

// A name field is given up with Escape, and an empty name is not a name.
func TestProfileNameField(t *testing.T) {
	svc := &fakeService{}
	m := tea.Model(routesModel(svc))
	m, _ = m.Update(keyPress("a"))
	m, cmd := m.Update(keyPress("enter"))
	if cmd != nil || !m.(Model).renameErr || svc.profCreated != "" {
		t.Errorf("an empty name was accepted: created %q", svc.profCreated)
	}
	m = typeKeys(m, "Home")
	if m, _ = m.Update(keyPress("esc")); m.(Model).renaming || svc.profCreated != "" {
		t.Error("escape did not give the field up")
	}
	m, _ = m.Update(keyPress("i"))
	if out := m.(Model).render(); !strings.Contains(out, i18n.Default.T("tui.profile.import.title")) {
		t.Errorf("the import field:\n%s", out)
	}
}

// Tab walks the settings one by one and comes back to the sections; a switch reads
// as on or off.
func TestTabWalksTheSettings(t *testing.T) {
	mm := base(plainASCII, 90, 24)
	mm.screen, mm.setSection = ScreenSettings, 1
	m := tea.Model(mm)
	for _, want := range []struct {
		pane  settingsPane
		field int
	}{{paneFields, 0}, {paneFields, 1}, {paneSections, 0}} {
		m, _ = m.Update(keyPress("tab"))
		if got := m.(Model); got.setPane != want.pane || got.setField != want.field {
			t.Errorf("tab: pane %v field %d, want %v %d", got.setPane, got.setField, want.pane, want.field)
		}
	}
	if out := m.(Model).render(); !containsAll(out, "[x] on", "[ ] off") {
		t.Errorf("the switches:\n%s", out)
	}
}

// A profile with more rules than the panel has rows says how many are left out,
// and a list of commands longer than its box says where in it the cursor is.
func TestNothingEndsSilently(t *testing.T) {
	m := base(plainASCII, 100, 24)
	m.screen = ScreenRoutes
	m.profileDetailID = "p1"
	for i := 0; i < 40; i++ {
		m.profileDetail.ProxyDomains = append(m.profileDetail.ProxyDomains, "d"+itoaTest(i)+".example")
	}
	if out := m.render(); !strings.Contains(out, " more") || strings.Contains(out, "d39.example") {
		t.Errorf("the panel ends without a word:\n%s", out)
	}
	pal := base(plainASCII, 80, 24)
	pal.palette, pal.paletteCursor = true, 3
	if out := pal.render(); !strings.Contains(strings.SplitN(out, "\n", 2)[0], "4/") {
		t.Errorf("no counter:\n%s", out)
	}
}

// A panel writes a server's name into its link as it is, spaces and all; the name
// comes through whole, and the next link is still the next link.
func TestLinksWithSpacesInTheirNames(t *testing.T) {
	for in, want := range map[string][]string{
		"vless://a@h:443#New York 2":                    {"vless://a@h:443#New York 2"},
		"vless://a@h:443#New York\nss://b@h:1#Tokyo  7": {"vless://a@h:443#New York", "ss://b@h:1#Tokyo 7"},
		"vless://a@h:443 stray":                         {"vless://a@h:443", "stray"},
		"  ":                                            nil,
	} {
		if got := splitLinks(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q splits into %q, want %q", in, got, want)
		}
	}
	svc := &fakeService{addOK: 1}
	m := tea.Model(addModel(svc))
	m, _ = m.Update(pasteOf("vless://a@h:443#New York 2"))
	if out := m.(Model).render(); !strings.Contains(out, "1 share link") {
		t.Errorf("read as:\n%s", out)
	}
	_, cmd := m.Update(keyPress("enter"))
	runCmd(cmd)
	if len(svc.added) != 1 || len(svc.added[0]) != 1 || svc.added[0][0] != "vless://a@h:443#New York 2" {
		t.Errorf("added %q", svc.added)
	}
}

// The choice of reach fits the shortest window there is, with every reach and
// both buttons on it, wherever the cursor stands.
func TestReachChoiceFitsShortWindows(t *testing.T) {
	for _, prof := range []present.Profile{plainASCII, richDark} {
		for _, w := range []int{60, 80, 120} {
			for h := 14; h <= 30; h++ {
				for cur := range reaches {
					for server, choose := range map[string]string{"": "Choose", "aaaa1111": "Connect"} {
						m := base(prof, w, h).WithTUN(true, "")
						m.picking, m.pickCursor, m.pickFor = true, cur, server
						out := xansi.Strip(m.render())
						for _, want := range []string{"Local proxy", "System proxy", "Whole machine", "Cancel", choose} {
							if !strings.Contains(out, want) {
								t.Fatalf("%dx%d rich=%v cursor %d: %q is cut off:\n%s", w, h, m.rich, cur, want, out)
							}
						}
					}
				}
			}
		}
	}
}

// Whatever the state says, the way out and the way to the help stay on the bar.
func TestKeybarKeepsThePinnedKeys(t *testing.T) {
	long := app.ServerSummary{ID: "aaaa1111", Name: strings.Repeat("a long server name ", 5), Protocol: "vless"}
	for w := 60; w <= 90; w++ {
		for name, set := range map[string]func(Model) Model{
			"idle":      func(m Model) Model { return m },
			"connected": func(m Model) Model { return connected(m, "sing-box") },
			"long":      func(m Model) Model { m = connected(m, "sing-box"); m.connMeta.Server = long.Name; return m },
			"failed": func(m Model) Model {
				m.fail("aaaa1111", long.Name, "the core did not answer within ten seconds", nil)
				return m
			},
		} {
			m := set(base(plainASCII, w, 14))
			lines := strings.Split(m.render(), "\n")
			if bar := lines[len(lines)-1]; !strings.Contains(bar, "? help  q quit") {
				t.Errorf("%s at %d columns: %q", name, w, bar)
			}
		}
	}
}

// Leaving, or asking for another reach, while a session is on its way down must
// not bring one up behind the reader's back.
func TestNothingFollowsAnEndedSession(t *testing.T) {
	stopping := func(t *testing.T) Model {
		m := connected(base(plainASCII, 80, 24), "sing-box").WithService(&fakeService{})
		m.conn = &fakeConn{}
		m, _ = press(m, "x")
		if !m.stopping {
			t.Fatal("x did not disconnect")
		}
		return m
	}
	t.Run("reach", func(t *testing.T) {
		m := stopping(t)
		next, _ := m.setReach(2)
		m = next.(Model)
		if m.mode != 2 || m.pendingConnect != "" {
			t.Errorf("mode %d, pending %q", m.mode, m.pendingConnect)
		}
	})
	t.Run("quit", func(t *testing.T) {
		m := stopping(t)
		m.pendingConnect = "aaaa1111" // it was a switch
		m, _ = press(m, "q")
		next, _ := m.Update(streamClosedMsg{})
		if next.(Model).connecting {
			t.Error("a session was started on the way out")
		}
	})
}

// A sample that was read from a session that has since ended says nothing about
// the one that followed it.
func TestLateTrafficSampleIsDropped(t *testing.T) {
	m := connected(base(plainASCII, 80, 24), "sing-box")
	next, _ := m.Update(statsMsg{id: "an older one", up: 5, down: 7, ok: true})
	if m = next.(Model); m.trafOK || m.trafDown != 0 {
		t.Errorf("the sample was taken: %+v", m.trafDown)
	}
	next, _ = m.Update(statsMsg{id: m.connMeta.ID, up: 5, down: 7, ok: true})
	if m = next.(Model); !m.trafOK || m.trafDown != 7 {
		t.Errorf("the session's own sample was dropped")
	}
}

// An error stored by an earlier version still has the subscription's address in
// it, and that is its password.
func TestStoredErrorsLoseTheAddress(t *testing.T) {
	s := goldenSubs[0]
	s.LastAttemptAt, s.LastSucceededAt = goldenNow.Unix(), goldenNow.Add(-3*time.Hour).Unix()
	s.LastError = &store.SubscriptionError{Code: "network",
		Message: `Get "https://panel.example/sub/s3cret?t=abc": dial tcp 192.0.2.1:443: connect: connection refused`}
	out := base(plainASCII, 120, 24).WithSubscriptions([]app.SubscriptionSummary{s}).render()
	if strings.Contains(out, "s3cret") || strings.Contains(out, "panel.example") {
		t.Errorf("the address is on the screen:\n%s", out)
	}
	if !strings.Contains(out, "connection refused") {
		t.Errorf("the reason went with it:\n%s", out)
	}
}

// A window that went away leaves as `q` does, with nobody to answer a question.
func TestLeaveStopsWithoutAsking(t *testing.T) {
	c := newFakeConn("one")
	m := connected(base(plainASCII, 80, 24), "sing-box")
	m.conn = c
	next, cmd := m.Update(LeaveMsg{})
	if m = next.(Model); m.confirm != confirmNone || cmd == nil {
		t.Fatalf("confirm %v, command %v", m.confirm, cmd != nil)
	}
	m.StopSession()
	if !c.stopped {
		t.Error("the session was left running")
	}
	// A start on its way is called off.
	var off bool
	Model{connCancel: func() { off = true }}.StopSession()
	if !off {
		t.Error("the start was left running")
	}
}

// The box over a frame stands in the same column on every row and leaves the row
// its width, wherever a wide character falls against its edges.
func TestModalOverWideNames(t *testing.T) {
	m := base(richDark, 80, 24)
	row := m.rw()
	for shift := 0; shift < 2; shift++ {
		line := strings.Repeat(" ", shift) + strings.Repeat("日", (row-shift)/2)
		line += strings.Repeat(" ", row-present.Width(line))
		for _, boxW := range []int{20, 21, 22, 23} {
			out := m.richComposite(strings.Repeat(line+"\n", 23)+line, strings.Repeat("#", boxW))
			for y, ln := range strings.Split(xansi.Strip(out), "\n") {
				if got := present.Width(ln); got != row {
					t.Errorf("shift %d, box %d, row %d: %d columns, want %d", shift, boxW, y, got, row)
				}
				if at := strings.IndexByte(ln, '#'); at >= 0 && present.Width(ln[:at]) != (row-boxW)/2 {
					t.Errorf("shift %d, box %d: the box starts at column %d", shift, boxW, present.Width(ln[:at]))
				}
			}
		}
	}
}
