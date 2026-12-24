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

// drain runs a command and everything a batch or a sequence holds, and returns
// the messages, the way the program would deliver them. A command that schedules
// a timer is not for it.
func drain(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, drain(c)...)
		}
		return out
	default:
		return []tea.Msg{msg}
	}
}

func live(t *testing.T) (tea.Model, *fakeService) {
	t.Helper()
	svc := &fakeService{connOut: newFakeConn("one")}
	m, cmd := connModel(svc).Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	if m.(Model).conn == nil {
		t.Fatal("not connected")
	}
	return m, svc
}

// A start can be given up: Escape and x both do it, the card says it is being
// cancelled, and the outcome is a message and not a failure.
func TestCancelAConnection(t *testing.T) {
	for _, key := range []string{"esc", "x"} {
		svc := &fakeService{connErr: errors.New("context canceled")}
		m, cmd := connModel(svc).Update(keyPress("enter"))
		m, none := m.Update(keyPress(key))
		if !m.(Model).cancelling || none != nil {
			t.Fatalf("%s did not cancel the start", key)
		}
		if out := m.(Model).render(); !strings.Contains(out, "Cancelling") {
			t.Errorf("%s: the frame does not say so:\n%s", key, out)
		}
		// Asked twice is asked once.
		m, _ = m.Update(keyPress(key))
		m, _ = m.Update(runCmd(cmd))
		got := m.(Model)
		if got.connecting || got.cancelling || got.connErr != "" || got.flash != i18n.Default.T("tui.flash.cancelled") {
			t.Errorf("%s: connecting=%v error=%q message=%q", key, got.connecting, got.connErr, got.flash)
		}
	}
}

// The core can come up in the moment it is being given up. It is taken down
// again, not adopted, and not left running.
func TestCancelledButCameUp(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m, cmd := connModel(svc).Update(keyPress("enter"))
	up := runCmd(cmd)
	m, _ = m.Update(keyPress("esc"))
	m, stop := m.Update(up)
	if m.(Model).conn != nil {
		t.Fatal("the abandoned session was adopted")
	}
	m, _ = m.Update(runCmd(stop))
	if got := m.(Model); !svc.connOut.stopped || got.connecting || got.flash != i18n.Default.T("tui.flash.cancelled") {
		t.Errorf("stopped=%v connecting=%v message=%q", svc.connOut.stopped, got.connecting, got.flash)
	}
}

// Quitting while connecting waits for the start to be abandoned: the core may be
// running already. Asked again, it leaves at once.
func TestQuitWhileConnecting(t *testing.T) {
	svc := &fakeService{connErr: errors.New("context canceled")}
	m, cmd := connModel(svc).Update(keyPress("enter"))
	m, now := m.Update(keyPress("q"))
	if !m.(Model).quitting || !m.(Model).cancelling || now != nil {
		t.Fatal("q did not give up the start first")
	}
	if _, quit := m.Update(runCmd(cmd)); !isQuit(quit) {
		t.Error("the start ended and the program did not")
	}
	if _, quit := m.Update(cancelledMsg{}); !isQuit(quit) {
		t.Error("the abandoned session ended and the program did not")
	}
	if _, quit := m.Update(keyPress("q")); !isQuit(quit) {
		t.Error("asked twice, it still waited")
	}
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// A core that dies leaves the system proxy pointing at its port and the session on
// record. Ending the session is what puts both right, and the card keeps why.
func TestCoreExitClearsUpAfterItself(t *testing.T) {
	m, svc := live(t)
	m, cmd := m.Update(eventMsg{ev: ConnEvent{Exit: true, Err: "exit status 2"}})
	if !m.(Model).stopping {
		t.Fatal("the session of a dead core was not ended")
	}
	var closed tea.Msg
	for _, msg := range drain(cmd) {
		closed = msg
	}
	if !svc.connOut.stopped {
		t.Error("nothing was put back after the core")
	}
	m, _ = m.Update(closed)
	got := m.(Model)
	if got.conn != nil || !strings.Contains(got.render(), "Disconnected from one: the core stopped") || !strings.Contains(got.render(), "exit status 2") {
		t.Errorf("after the exit:\n%s", got.render())
	}
	// With no error the card says that, rather than an empty reason.
	m, _ = live(t)
	m, _ = m.Update(eventMsg{ev: ConnEvent{Exit: true}})
	if got := m.(Model).connErr; got != i18n.Default.T("tui.conn.exited.quietly") {
		t.Errorf("a silent exit reads %q", got)
	}
	// An exit that was asked for is not a crash.
	m, _ = live(t)
	m, _ = m.Update(eventMsg{ev: ConnEvent{Exit: true, Wanted: true}})
	if got := m.(Model); got.crashed || got.connErr != "" {
		t.Errorf("a wanted exit reads as a failure: %q", got.connErr)
	}
	// An event of a session already gone changes nothing.
	idle := connModel(svc).(Model)
	if after, cmd := idle.Update(eventMsg{ev: ConnEvent{Exit: true, Err: "late"}}); cmd != nil || after.(Model).connErr != "" {
		t.Error("a late event of a finished session was taken for a new one")
	}
}

// `noctis stop` in another terminal reaches this session through its mailbox,
// which only its owner reads. The interface stops it and says who asked.
func TestStopAskedFromOutside(t *testing.T) {
	m, svc := live(t)
	m, cmd := m.Update(eventMsg{ev: ConnEvent{StopAsked: true}})
	if !m.(Model).stopping || m.(Model).flash != i18n.Default.T("tui.flash.stopAsked") {
		t.Fatalf("stopping=%v message=%q", m.(Model).stopping, m.(Model).flash)
	}
	drain(cmd)
	if !svc.connOut.stopped {
		t.Error("the session was not stopped")
	}
}

// The address goes to the clipboard and to the message: a terminal may refuse the
// clipboard and say nothing.
func TestCopyAddress(t *testing.T) {
	m, _ := live(t)
	m, cmd := m.Update(keyPress("c"))
	if cmd == nil || !strings.Contains(m.(Model).flash, "socks5://127.0.0.1:1080") {
		t.Errorf("message %q", m.(Model).flash)
	}
	idle, cmd := connModel(&fakeService{}).Update(keyPress("c"))
	if cmd != nil || idle.(Model).flash != i18n.Default.T("tui.off.session") {
		t.Errorf("with nothing connected: %q", idle.(Model).flash)
	}
	// The whole machine has no address to give.
	whole := m.(Model)
	whole.connMeta.Mode = 3
	got, cmd := whole.Update(keyPress("c"))
	if cmd != nil || got.(Model).flash != i18n.Default.T("tui.off.address") {
		t.Errorf("in mode 3: %q", got.(Model).flash)
	}
}

// Connecting while a session is going down waits for it; x then takes it back.
func TestConnectWhileStopping(t *testing.T) {
	m, _ := live(t)
	m, _ = m.Update(keyPress("x"))
	m, _ = m.Update(keyPress("down"))
	m, cmd := m.Update(keyPress("enter"))
	if m.(Model).pendingConnect != "2" || cmd != nil {
		t.Fatalf("pending %q", m.(Model).pendingConnect)
	}
	if !strings.Contains(m.(Model).render(), "Switching to two") {
		t.Errorf("the card does not say it is switching:\n%s", m.(Model).render())
	}
	m, _ = m.Update(keyPress("x"))
	if m.(Model).pendingConnect != "" {
		t.Error("x did not take the switch back")
	}
	m, _ = m.Update(streamClosedMsg{})
	if m.(Model).connecting {
		t.Error("connected to a server whose switch was taken back")
	}
	// With nothing going on, x says there is nothing to disconnect.
	m, cmd = m.Update(keyPress("x"))
	if cmd != nil || m.(Model).flash != i18n.Default.T("tui.off.session") {
		t.Errorf("x with no session: %q", m.(Model).flash)
	}
}

// What a refresh came to, in each way it can come out.
func TestRefreshSaysWhatChanged(t *testing.T) {
	servers := []app.ServerSummary{{ID: "1", Name: "one", SubscriptionID: "a", Subscription: "Acme"}}
	base := func(svc *fakeService) tea.Model {
		svc.listOut = servers
		return New(i18n.Default, plainASCII).WithSize(120, 24).WithService(svc).WithServers(servers)
	}
	res := func(added, removed, updated, kept int) *app.RefreshResult {
		r := &app.RefreshResult{Subscription: "Acme"}
		r.Added, r.Removed, r.Updated, r.Kept = added, removed, updated, kept
		return r
	}
	for _, c := range []struct {
		name string
		key  string
		svc  *fakeService
		want []string
		bad  bool
	}{
		{"changed", "r", &fakeService{refreshRes: res(2, 1, 0, 5)}, []string{"Acme", "2", "1"}, false},
		{"same", "r", &fakeService{refreshRes: res(0, 0, 0, 7)}, []string{"Acme", "7"}, false},
		{"failed", "r", &fakeService{refreshErr: errors.New("the panel answered 503")}, []string{"Acme", "503"}, true},
		{"all", "R", &fakeService{refreshAllRes: []app.RefreshOutcome{{ID: "a", Subscription: "Acme", Result: res(3, 0, 0, 1)}}}, []string{"3"}, false},
		{"all, one failed", "R", &fakeService{refreshAllRes: []app.RefreshOutcome{
			{ID: "a", Subscription: "Acme", Error: "the panel answered 503"}, {ID: "b", Subscription: "Beta", Result: res(1, 0, 0, 0)}}},
			[]string{"Acme", "503"}, true},
		{"all failed to start", "R", &fakeService{refreshErr: errors.New("the store is locked")}, []string{"locked"}, true},
	} {
		m, cmd := base(c.svc).Update(keyPress(c.key))
		if !strings.Contains(m.(Model).render(), "Refreshing") {
			t.Errorf("%s: no word that a fetch is out:\n%s", c.name, m.(Model).render())
		}
		if _, again := m.Update(keyPress(c.key)); again != nil {
			t.Errorf("%s: a second fetch started over the first", c.name)
		}
		m, _ = m.Update(runCmd(cmd))
		got := m.(Model)
		if got.flashErr != c.bad || !containsAll(got.flash, c.want...) || got.refreshing != "" {
			t.Errorf("%s: message %q (error %v)", c.name, got.flash, got.flashErr)
		}
	}
	// A library with no subscription has nothing to fetch.
	manual := New(i18n.Default, plainASCII).WithSize(80, 24).WithService(&fakeService{}).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}})
	for _, k := range []string{"r", "R"} {
		if m, cmd := tea.Model(manual).Update(keyPress(k)); cmd != nil || m.(Model).flash == "" {
			t.Errorf("%s with no subscription: %q", k, m.(Model).flash)
		}
	}
}

// Stopping a session of another process has three outcomes, and each is said.
func TestStopOutcomes(t *testing.T) {
	for _, c := range []struct {
		svc  *fakeService
		want string
		bad  bool
	}{
		{&fakeService{}, "tui.flash.stopped", false},
		{&fakeService{stopOutcome: "pending"}, "tui.flash.stopPending", true},
		{&fakeService{stopErr: errors.New("no such session")}, "tui.flash.stopErr", true},
	} {
		m, cmd := tunnelsModel(c.svc).Update(keyPress("x"))
		m, _ = m.Update(runCmd(cmd))
		got := m.(Model)
		if lead := strings.SplitN(i18n.Default.T(c.want), "{", 2)[0]; !strings.HasPrefix(got.flash, lead) || got.flashErr != c.bad {
			t.Errorf("%s: %q (error %v)", c.want, got.flash, got.flashErr)
		}
	}
}

// The routing that did not take is said, and the store read again for what holds.
func TestRoutingThatWasNotStored(t *testing.T) {
	m := New(i18n.Default, plainASCII).WithSize(90, 24).WithService(&fakeService{})
	got, cmd := m.Update(routingSetMsg{err: errors.New("the store is locked")})
	if cmd == nil || !strings.Contains(got.(Model).flash, "locked") {
		t.Errorf("message %q", got.(Model).flash)
	}
	if _, cmd = m.Update(routingSetMsg{}); cmd != nil {
		t.Error("a stored routing read everything again")
	}
	// The answer about the whole machine replaces the one it started with.
	got, _ = m.Update(tunSupportMsg{ok: false, reason: "not installed"})
	if mm := got.(Model); mm.tunSupported || mm.reachOff(3) != "not installed" {
		t.Errorf("reach 3 off: %q", mm.reachOff(3))
	}
}

// A profile put in use is the routing from then on, and a live session follows it.
func TestProfileInUseReachesTheSession(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one"), routingStored: "rules",
		profOut: []app.ProfileSummary{{ID: "p", Name: "Work", Active: true}}}
	m := tea.Model(connModel(svc).(Model).WithProfiles([]app.ProfileSummary{{ID: "p", Name: "Work"}}).WithRouting("global"))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	m, _ = m.Update(keyPress("2"))
	m, cmd = m.Update(keyPress("enter"))
	m, stop := m.Update(runCmd(cmd))
	got := m.(Model)
	if svc.profSelected != "p" || got.routing != "rules" || got.effectiveRouting() != "rules" {
		t.Errorf("selected %q, routing %q", svc.profSelected, got.routing)
	}
	if stop == nil || got.pendingConnect != "1" || !strings.Contains(got.flash, "Work") {
		t.Errorf("the live session was not restarted: pending %q, message %q", got.pendingConnect, got.flash)
	}
	// Out of use again.
	svc.profOut[0].Active, svc.routingStored = false, "global"
	off := New(i18n.Default, plainASCII).WithSize(90, 24).WithService(svc).WithRouting("rules").
		WithProfiles([]app.ProfileSummary{{ID: "p", Name: "Work", Active: true}})
	off.screen = ScreenRoutes
	m, cmd = tea.Model(off).Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	if got = m.(Model); svc.profCleared != 1 || got.routing != "global" || !strings.Contains(got.flash, "Work") {
		t.Errorf("cleared %d, routing %q, message %q", svc.profCleared, got.routing, got.flash)
	}
	// Whatever refused is said, and nothing on the screen pretends it took.
	for _, broken := range []*fakeService{{profErr: errors.New("gone")}, {routingErr: errors.New("gone")}} {
		n := off.WithService(broken)
		m, cmd = tea.Model(n).Update(keyPress("enter"))
		m, _ = m.Update(runCmd(cmd))
		if got = m.(Model); !got.flashErr || got.routing != "rules" {
			t.Errorf("a refused change: routing %q, message %q", got.routing, got.flash)
		}
	}
}

// Escape leads back to where the interface starts, undoing the nearest thing
// first.
func TestEscapeGoesBack(t *testing.T) {
	m := tea.Model(connModel(&fakeService{}))
	for _, k := range []string{"2", "3", "4", "5", "6"} {
		m, _ = m.Update(keyPress(k))
		if m, _ = m.Update(keyPress("esc")); m.(Model).screen != ScreenServers {
			t.Errorf("escape on screen %s stayed there", k)
		}
	}
	filtered := m.(Model)
	filtered.filter = "two"
	filtered.clampCursor()
	m, _ = tea.Model(filtered).Update(keyPress("esc"))
	if got := m.(Model); got.filter != "" {
		t.Error("escape kept the filter")
	} else if s, _ := got.focusedServer(); s.Name != "two" {
		t.Errorf("clearing the filter moved the cursor to %q", s.Name)
	}
}

// The subscriptions screen and the tunnels: a key that cannot act says why, and
// Enter on a session opens its details.
func TestEnterOnTunnelsOpensDetails(t *testing.T) {
	m, _ := tunnelsModel(&fakeService{}).Update(keyPress("enter"))
	if !m.(Model).showDetail {
		t.Error("enter on a session opened nothing")
	}
	m = New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 24)
	m, _ = m.Update(keyPress("4"))
	m, _ = m.Update(keyPress("f"))
	if m.(Model).logFollow {
		t.Error("f on the log did not hold it")
	}
	if m, cmd := m.Update(keyPress("s")); cmd != nil || m.(Model).renaming || m.(Model).flash == "" {
		t.Error("saving an empty log did not say there is none")
	}
}
