package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/privileged"
)

// quickChecks makes the check's timers fire at once, and pins the clock.
func quickChecks(t *testing.T) *time.Time {
	t.Helper()
	every, again, sure, c := checkEvery, checkAgain, checkSure, clock
	now := goldenNow
	checkEvery, checkAgain, checkSure = time.Millisecond, time.Millisecond, time.Millisecond
	clock = func() time.Time { return now }
	t.Cleanup(func() { checkEvery, checkAgain, checkSure, clock = every, again, sure, c })
	return &now
}

// checkedModel is a session that has just come up with its first question out,
// and the session's answer still to give.
func checkedModel(t *testing.T, mode int) (Model, *fakeConn, tea.Cmd) {
	t.Helper()
	c := newFakeConn("one")
	c.meta.ServerID, c.meta.Mode = "1", mode
	m := base(plainASCII, 80, 24).WithService(&fakeService{connOut: c})
	next, cmd := m.Update(connectedMsg{conn: c})
	return next.(Model), c, cmd
}

// answer runs the check's part of what a step gave back, and feeds it in. The
// stream's own command would wait for an event for ever, so the question is put
// through startCheck's own command rather than found in the batch.
func answer(t *testing.T, m Model, res app.CheckResult) (Model, tea.Cmd) {
	t.Helper()
	if !m.live.out {
		t.Fatal("no question is out")
	}
	next, cmd := m.Update(checkedMsg{gen: m.live.gen, res: res})
	return next.(Model), cmd
}

var (
	goodCheck = app.CheckResult{Known: true, OK: true, LatencyMs: 84, Address: "203.0.113.7", Country: "NL"}
	badCheck  = app.CheckResult{Known: true, Err: "context deadline exceeded"}
)

// A session is asked as soon as it is up, and is not called connected before the
// server has answered.
func TestCheckRunsOnConnect(t *testing.T) {
	quickChecks(t)
	m, c, cmd := checkedModel(t, 0)
	if m.checkShown() != checkRunning || !strings.Contains(m.render(), "testing") {
		t.Errorf("the first question is not shown:\n%s", m.render())
	}
	c.check = goodCheck
	var got tea.Msg
	for _, sub := range cmd().(tea.BatchMsg) {
		msg := make(chan tea.Msg, 1)
		go func() { msg <- runCmd(sub) }()
		select {
		case v := <-msg:
			if _, ok := v.(checkedMsg); ok {
				got = v
			}
		case <-time.After(200 * time.Millisecond): // the stream, waiting for its first event
		}
	}
	if got == nil || c.checks != 1 {
		t.Fatalf("connecting put %d questions, answer %v", c.checks, got)
	}
	next, tick := m.Update(got)
	m = next.(Model)
	if m.live.state != checkOK || !strings.Contains(m.render(), "Sites see 203.0.113.7, Netherlands") {
		t.Errorf("the answer is not on the card:\n%s", m.render())
	}
	// The next question comes by its timer, and changes nothing on the screen
	// until it is answered.
	next, cmd = m.Update(runCmd(tick))
	if m = next.(Model); !m.live.out || m.checkShown() != checkOK {
		t.Errorf("the repeated question: out %v, shown %v", m.live.out, m.checkShown())
	}
	if runCmd(cmd); c.checks != 2 {
		t.Errorf("%d questions after the timer, want 2", c.checks)
	}
	c.Stop()
}

// A server that does not answer from the start is said so at once; one that has
// been answering is asked twice before it is.
func TestCheckDoubt(t *testing.T) {
	quickChecks(t)
	m, _, _ := checkedModel(t, 0)
	bad, _ := answer(t, m, badCheck)
	if !bad.deaf() || !strings.Contains(bad.render(), "No traffic through one") {
		t.Errorf("a first failure is not shown:\n%s", bad.render())
	}
	ok, _ := answer(t, m, goodCheck)
	ok, _ = ok.startCheck(false)
	once, cmd := answer(t, ok, badCheck)
	if once.deaf() || !once.live.doubt || cmd == nil {
		t.Error("one lost request turned the card red")
	}
	next, _ := once.Update(runCmd(cmd))
	again := next.(Model)
	if !again.live.out {
		t.Fatal("the server in doubt is not asked again")
	}
	if twice, _ := answer(t, again, badCheck); !twice.deaf() {
		t.Error("two failures in a row are not shown")
	}
	if back, _ := answer(t, again, goodCheck); back.deaf() || back.live.doubt {
		t.Error("an answer after one failure leaves the doubt")
	}
	// Asked by the reader, one failure is the answer.
	asked, _ := ok.startCheck(true)
	if asked, _ = answer(t, asked, badCheck); !asked.deaf() || !strings.Contains(asked.flash, "does not answer") {
		t.Errorf("the reader's own question: deaf %v, said %q", asked.deaf(), asked.flash)
	}
}

// An answer or a timer of a question nobody waits for changes nothing.
func TestCheckIgnoresOldQuestions(t *testing.T) {
	quickChecks(t)
	m, _, _ := checkedModel(t, 0)
	for _, msg := range []tea.Msg{checkedMsg{gen: m.live.gen - 1, res: badCheck}, checkTickMsg{gen: m.live.gen - 1}} {
		if next, cmd := m.Update(msg); cmd != nil || next.(Model).live.state != checkNone || !next.(Model).live.out {
			t.Errorf("%T of an old question was taken in", msg)
		}
	}
	// The session ends with the question out: its answer has nobody to go to.
	next, _ := m.Update(streamClosedMsg{})
	gone := next.(Model)
	if next, _ = gone.Update(checkedMsg{gen: m.live.gen, res: goodCheck}); next.(Model).live.state != checkNone {
		t.Error("an answer that came after the session was taken in")
	}
	if next, cmd := gone.Update(checkTickMsg{gen: gone.live.gen}); cmd != nil || next.(Model).live.out {
		t.Error("a question was put with no session")
	}
}

// t asks at once and says what it came to.
func TestCheckKey(t *testing.T) {
	quickChecks(t)
	m, c, _ := checkedModel(t, 0)
	m, _ = answer(t, m, goodCheck)
	next, cmd := m.Update(keyPress("t"))
	m = next.(Model)
	if m.checkShown() != checkRunning || cmd == nil {
		t.Fatal("t put no question")
	}
	c.check = goodCheck
	next, _ = m.Update(runCmd(cmd))
	if m = next.(Model); !strings.Contains(m.flash, "Sites see 203.0.113.7") {
		t.Errorf("t said %q", m.flash)
	}
	// Asked while a question is out already, it joins it.
	m, _ = m.startCheck(false)
	if next, cmd = m.Update(keyPress("t")); cmd != nil || !next.(Model).live.asked {
		t.Error("t did not join the question on its way")
	}
	// A session that cannot be asked says why.
	if m, _ = answer(t, next.(Model), app.CheckResult{}); m.live.state != checkNone || !strings.Contains(m.flash, "xray") {
		t.Errorf("an unknown answer: state %v, said %q", m.live.state, m.flash)
	}
	// With nothing to test, the key says why instead of nothing.
	idle := base(plainASCII, 80, 24)
	next, _ = idle.Update(keyPress("t"))
	if next.(Model).flash == "" {
		t.Error("t with no session is silent")
	}
	m.routing = "direct"
	next, _ = m.Update(keyPress("t"))
	if !strings.Contains(next.(Model).flash, "direct") {
		t.Errorf("t under direct routing said %q", next.(Model).flash)
	}
}

// With the setting off nothing is asked unless the reader does, and then once.
func TestCheckSettingOff(t *testing.T) {
	quickChecks(t)
	c := newFakeConn("one")
	c.meta.ServerID = "1"
	m := base(plainASCII, 80, 24).WithService(&fakeService{connOut: c}).WithConfig(noTest)
	next, _ := m.Update(connectedMsg{conn: c})
	m = next.(Model)
	if m.live.out {
		t.Fatal("a question was put with the test off")
	}
	next, _ = m.Update(keyPress("t"))
	m, cmd := answer(t, next.(Model), goodCheck)
	if m.live.state != checkOK || cmd != nil {
		t.Error("the answer to the key is lost, or asks for another")
	}
	if _, cmd = m.recheck(); cmd != nil {
		t.Error("coming back to the window put a question")
	}
}

// Coming back to the window asks again when what is on the card is old or bad.
func TestCheckOnFocus(t *testing.T) {
	now := quickChecks(t)
	m, _, _ := checkedModel(t, 0)
	m, _ = answer(t, m, goodCheck)
	focus := func(m Model) Model {
		next, _ := m.Update(tea.BlurMsg{})
		next, _ = next.Update(tea.FocusMsg{})
		return next.(Model)
	}
	if focus(m).live.out {
		t.Error("a fresh answer was asked for again")
	}
	*now = now.Add(2 * time.Minute)
	if !focus(m).live.out {
		t.Error("an old answer was not asked for again")
	}
	m, _ = m.startCheck(true)
	if m, _ = answer(t, m, badCheck); !focus(m).live.out {
		t.Error("bad news was not asked about again")
	}
}

// With the network held closed there is nothing to ask through: the question
// waits.
func TestCheckWaitsForTheNetwork(t *testing.T) {
	quickChecks(t)
	m := connected(base(plainASCII, 80, 24), "nl-ams-1")
	m.mode, m.connMeta.Mode = 3, 3
	m.tunPhase = privileged.PhaseRecovering
	m, cmd := m.startCheck(false)
	if m.live.out || cmd == nil {
		t.Fatalf("asked through a closed network: out %v", m.live.out)
	}
	if msg, ok := runCmd(cmd).(checkTickMsg); !ok || msg.gen != m.live.gen {
		t.Errorf("the question does not wait: %v", msg)
	}
}

// The reason is as a rule in the core's log, and a line may come before the
// answer or after it.
func TestCheckReadsTheLog(t *testing.T) {
	now := quickChecks(t)
	line := eventMsg{ev: ConnEvent{Log: "ERROR connection: reality verification failed"}}
	early, _, _ := checkedModel(t, 0)
	next, _ := early.Update(line)
	early, _ = answer(t, next.(Model), app.CheckResult{Known: true, Err: "EOF"})
	late, _, _ := checkedModel(t, 0)
	late, _ = answer(t, late, app.CheckResult{Known: true, Err: "EOF"})
	if strings.Contains(late.render(), "REALITY") {
		t.Fatal("the reason is there before its line")
	}
	next, _ = late.Update(line)
	late = next.(Model)
	for name, m := range map[string]Model{"before": early, "after": late} {
		if !strings.Contains(m.render(), "REALITY keys") {
			t.Errorf("a line %s the answer is not read:\n%s", name, m.render())
		}
	}
	// Long after the answer a line is about something else, and a busy core does
	// not fill the memory.
	*now = now.Add(time.Minute)
	if next, _ = late.Update(line); len(next.(Model).live.log) != 1 {
		t.Error("a line long after the answer was kept with it")
	}
	m, _, _ := checkedModel(t, 0)
	for range maxCheckLog + 10 {
		m.noteCheckLine("x")
	}
	if len(m.live.log) != maxCheckLog {
		t.Errorf("%d lines kept, want %d", len(m.live.log), maxCheckLog)
	}
}

// Fetching the subscription again is offered for a failure its new settings can
// cure, on a server of the list that is open.
func TestDeafOffersTheSubscription(t *testing.T) {
	m := cardStates(base(plainASCII, 120, 30))["deaf"]
	if !strings.Contains(m.render(), "r fetches the subscription again") {
		t.Errorf("not offered:\n%s", m.render())
	}
	timeout := m
	timeout.live.res, timeout.live.log = badCheck, nil
	foreign := m
	foreign.connMeta.ServerID = "gone"
	for name, m := range map[string]Model{"a server that is silent": timeout, "a server that is not listed": foreign} {
		if strings.Contains(m.render(), "r fetches") {
			t.Errorf("%s: offered", name)
		}
	}
}

// The Traffic screen says what the test came to in each state.
func TestCheckLine(t *testing.T) {
	m, _, _ := checkedModel(t, 0)
	if got := m.checkLine(); got != "testing" {
		t.Errorf("on its way: %q", got)
	}
	m.live = liveCheck{}
	if got := m.checkLine(); got != "" {
		t.Errorf("never asked: %q", got)
	}
}

// c steps through the forms of the address, and any other key starts it over.
func TestCopyAddressForms(t *testing.T) {
	m := connected(base(plainASCII, 100, 24), "nl-ams-1")
	m.connMeta.Endpoints = []string{"socks5://127.0.0.1:1080", "http://127.0.0.1:1081"}
	m.connMeta.Shell = "export http_proxy=http://127.0.0.1:1081"
	press := func(key string) (string, string) {
		next, cmd := m.Update(keyPress(key))
		m = next.(Model)
		var text string
		if key == "c" {
			text = fmt.Sprint(runCmd(cmd))
		}
		return m.flash, text
	}
	for i, want := range [][2]string{
		{"socks5://127.0.0.1:1080 · c again: HTTP", "socks5://127.0.0.1:1080"},
		{"http://127.0.0.1:1081 · c again: shell commands", "http://127.0.0.1:1081"},
		{"shell commands that set the proxy · c again: SOCKS", "export http_proxy=http://127.0.0.1:1081"},
		{"socks5://127.0.0.1:1080 · c again: HTTP", "socks5://127.0.0.1:1080"},
	} {
		if said, text := press("c"); !strings.HasSuffix(said, want[0]) || text != want[1] {
			t.Errorf("press %d: said %q, copied %q", i+1, said, text)
		}
	}
	press("down")
	if said, _ := press("c"); !strings.Contains(said, "socks5://") {
		t.Errorf("after another key c gave %q", said)
	}
	m.connMeta.Endpoints, m.connMeta.Shell = m.connMeta.Endpoints[:1], ""
	if said, _ := press("c"); strings.Contains(said, "again") {
		t.Errorf("the only form offers another: %q", said)
	}
}

// A port that was taken this time is said: programs set to the usual one are
// talking to somebody else.
func TestBusyPortIsSaid(t *testing.T) {
	c := newFakeConn("one")
	c.meta.BusyPort = 23456
	m := base(plainASCII, 100, 24).WithService(&fakeService{connOut: c}).WithConfig(noTest)
	next, _ := m.Update(connectedMsg{conn: c})
	if got := next.(Model).flash; !strings.Contains(got, "Port 23456 is taken") {
		t.Errorf("said %q", got)
	}
	c.meta.Mode = 2
	next, _ = m.Update(connectedMsg{conn: c})
	if got := next.(Model).flash; strings.Contains(got, "23456") {
		t.Errorf("under the system proxy nobody typed the port, and it said %q", got)
	}
}

// The list opens at its top. The servers are known before the window's size, and
// a scroll worked out for a window of no height hid the first rows.
func TestListOpensAtTheTop(t *testing.T) {
	servers := manyServers(30)
	servers[2].Selected = true
	m := New(i18n.Default, plainASCII).WithServers(servers)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if got := next.(Model).top; got != 0 {
		t.Errorf("the list opens scrolled by %d", got)
	}
}

// A question that is out as the capture falters is not waited for any more, and
// the next one is asked when it is back.
func TestCheckSurvivesARecovery(t *testing.T) {
	quickChecks(t)
	m, _, _ := checkedModel(t, 3)
	if !m.live.out {
		t.Fatal("no question is out")
	}
	m.tunPhase = privileged.PhaseRecovering
	next, _ := m.startCheck(true)
	if next.live.out || next.live.asked {
		t.Errorf("a question nobody will answer is still waited for: %+v", next.live)
	}
	refused, _ := m.Update(keyPress("t"))
	if got := refused.(Model).flash; !strings.Contains(got, "is being restored") {
		t.Errorf("t during the recovery said %q", got)
	}
	next.tunPhase = privileged.PhaseActive
	if again, cmd := next.startCheck(false); !again.live.out || cmd == nil {
		t.Error("it is never asked again")
	}
}

// What a question comes to once its session is being taken down is not news.
func TestCheckOfAnEndingSession(t *testing.T) {
	m, _, _ := checkedModel(t, 0)
	m.live.asked, m.stopping = true, true
	next, _ := m.Update(checkedMsg{gen: m.live.gen, res: app.CheckResult{Known: true, Err: "closed"}})
	if got := next.(Model); got.flash != "" || got.live.state == checkBad {
		t.Errorf("said %q, state %d", got.flash, got.live.state)
	}
}

// The setting takes effect on the session that is up.
func TestCheckFollowsItsSetting(t *testing.T) {
	quickChecks(t)
	m, _, _ := checkedModel(t, 0)
	m.live.out, m.live.state = false, checkOK
	off := reloadedMsg{servers: m.servers, subs: m.subs, profiles: m.profiles, config: noTest, at: goldenNow}
	next, _ := m.Update(off)
	quiet := next.(Model)
	if next, cmd := quiet.Update(checkTickMsg{gen: quiet.live.gen}); next.(Model).live.out || len(drain(cmd)) != 0 {
		t.Error("asked after it was switched off")
	}
	on := off
	on.config = m.config
	if next, _ = quiet.Update(on); !next.(Model).live.out {
		t.Error("switched on, and nothing was asked")
	}
	if next, _ = next.Update(on); next.(Model).live.gen != quiet.live.gen+1 {
		t.Error("asked again by every reload")
	}
}
