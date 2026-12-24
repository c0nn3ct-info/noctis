package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
)

// measuring is a list of n servers that measures by itself, on a window of ten
// rows or so.
func measuring(t *testing.T, n int) (Model, *fakeService) {
	t.Helper()
	was := measureDelay
	measureDelay = time.Millisecond
	t.Cleanup(func() { measureDelay = was })
	svc := &fakeService{results: map[string]app.PingResult{}}
	servers := manyServers(n)
	for i, s := range servers {
		svc.results[s.ID] = app.PingResult{ID: s.ID, Name: s.Name, OK: true, LatencyMs: int64(100 + i)}
	}
	return base(plainASCII, 80, 24).WithService(svc).WithServers(servers).WithAutoLatency(true), svc
}

// settle runs what an update gave back, the runs' later messages too, until
// nothing about latency is left.
func settle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	pending := []tea.Cmd{cmd}
	for n := 0; len(pending) > 0 && n < 100; n++ {
		next := pending[0]
		pending = pending[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case tea.BatchMsg:
			pending = append(pending, msg...)
		case measureMsg, pingDoneMsg, raceMsg:
			got, cmd := m.Update(msg)
			m = got.(Model)
			pending = append(pending, cmd)
		}
	}
	return m
}

// The servers on the screen get their figures without a key, once; the ones that
// scroll into sight later get theirs then.
func TestVisibleServersAreMeasured(t *testing.T) {
	m, svc := measuring(t, 40)
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = settle(t, next.(Model), cmd)
	page := m.visibleRows()
	if len(svc.calls) != 1 || len(svc.calls[0]) != page || !strings.Contains(m.render(), "100 ms") {
		t.Fatalf("measured %v, %d rows are visible\n%s", svc.calls, page, m.render())
	}
	if m.busy() || m.busyNote() != "" {
		t.Error("a measurement nobody asked for says it is working")
	}
	next, cmd = m.Update(keyPress("down"))
	if m = settle(t, next.(Model), cmd); len(svc.calls) != 1 {
		t.Errorf("measured again: %v", svc.calls)
	}
	next, cmd = m.Update(keyPress("end"))
	if m = settle(t, next.(Model), cmd); len(svc.calls) != 2 || len(m.latency) != 2*page {
		t.Errorf("after scrolling: %d runs, %d figures", len(svc.calls), len(m.latency))
	}
	// Under an order by latency every row's place depends on the whole group.
	next, cmd = m.Update(keyPress("s"))
	if m = settle(t, next.(Model), cmd); len(m.latency) != 40 {
		t.Errorf("sorted by latency with %d figures of 40", len(m.latency))
	}
	if m.ranked != nil {
		t.Error("the order is still the one from before the check")
	}
}

func TestNothingIsMeasured(t *testing.T) {
	ready, _ := measuring(t, 3)
	if len(ready.unmeasured()) != 3 {
		t.Fatalf("to measure: %v", ready.unmeasured())
	}
	for name, change := range map[string]func(*Model){
		"in a test's frame":       func(m *Model) { m.measures = false },
		"behind another window":   func(m *Model) { m.focused = false },
		"on another screen":       func(m *Model) { m.screen = ScreenLog },
		"while connecting":        func(m *Model) { m.connecting = true },
		"through the tunnel":      func(m *Model) { m.conn, m.connMeta.Mode = newFakeConn("one"), 3 },
		"with the network closed": func(m *Model) { m.held = heldGrace },
		"with the column switched off": func(m *Model) {
			m.config = []app.ConfigEntry{{Name: "showLatency", Value: "false"}}
		},
		"what cannot be timed or run": func(m *Model) {
			m.servers = manyServers(2)
			m.servers[0].UDP, m.servers[1].Unsupported = true, []string{"kcp"}
		},
		"what is being checked": func(m *Model) {
			m.pinging = map[string]bool{"id0000": true, "id0001": true, "id0002": true}
		},
	} {
		m := ready
		change(&m)
		if got := m.unmeasured(); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
		if next, cmd := m.measure(); cmd != nil || next.(Model).measuring {
			t.Errorf("%s: a run was started", name)
		}
	}
}

// Failures alone say more about the network than about the servers.
func TestFailuresWaitForAnAnswer(t *testing.T) {
	m, svc := measuring(t, 3)
	good := svc.results
	svc.results = map[string]app.PingResult{}
	for id := range good {
		svc.results[id] = app.PingResult{ID: id, Error: "unreachable"}
	}
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = settle(t, next.(Model), cmd)
	if len(m.latency) != 0 || len(m.unheard) != 3 {
		t.Fatalf("with no network: %d figures, %d kept back", len(m.latency), len(m.unheard))
	}
	// Back at the window, with the network back too.
	svc.results = map[string]app.PingResult{"id0000": good["id0000"], "id0001": svc.results["id0001"], "id0002": good["id0002"]}
	next, _ = m.Update(tea.BlurMsg{})
	next, _ = next.Update(tea.FocusMsg{})
	next, cmd = next.(Model).measure()
	m = settle(t, next.(Model), cmd)
	if len(m.latency) != 3 || m.latency["id0001"].OK {
		t.Errorf("after the network came back: %+v", m.latency)
	}
	// A run the reader asked for is believed as it is.
	asked, svc := measuring(t, 1)
	svc.results["id0000"] = app.PingResult{ID: "id0000", Error: "timeout"}
	next, cmd = asked.Update(keyPress("p"))
	if asked = settle(t, next.(Model), cmd); asked.latency["id0000"].Error != "timeout" {
		t.Errorf("p: %+v", asked.latency)
	}
}

// raceService answers as the test tells it to.
type raceService struct {
	fakeService
	answers chan app.PingResult
	sent    chan struct{}
}

func (s *raceService) PingEach(_ context.Context, refs []string, result func(app.PingResult), sent func()) error {
	for range refs {
		select {
		case r, ok := <-s.answers:
			if !ok {
				return nil
			}
			result(r)
		case <-s.sent:
			sent()
			s.sent = nil
			if r, ok := <-s.answers; ok {
				result(r)
			}
		}
	}
	return nil
}

// f names the winner once every other server has had as long as it took, without
// waiting for the dead ones to time out.
func TestFastestDoesNotWaitForTheDead(t *testing.T) {
	quickChecks(t)
	svc := &raceService{answers: make(chan app.PingResult, 4), sent: make(chan struct{}, 1)}
	m := base(plainASCII, 80, 24).WithService(svc).WithServers(manyServers(4))
	next, cmd := m.Update(keyPress("f"))
	m = next.(Model)
	svc.answers <- app.PingResult{ID: "id0002", Name: "srv-02", OK: true, LatencyMs: 40}
	next, cmd = m.Update(runCmd(unbatch(cmd)))
	if m = next.(Model); m.race.run == nil || m.flash != "" {
		t.Fatalf("decided before every server was asked: %q", m.flash)
	}
	svc.sent <- struct{}{}
	next, cmd = m.Update(runCmd(unbatch(cmd)))
	m = next.(Model)
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("no timer to end the race: %T", cmd())
	}
	next, _ = m.Update(runCmd(batch[1]))
	if m = next.(Model); !strings.Contains(m.flash, "srv-02 is the fastest: 40 ms") || m.cursor != 2 {
		t.Errorf("said %q, cursor %d", m.flash, m.cursor)
	}
	if len(m.pinging) != 3 {
		t.Errorf("%d servers are still waited for, want 3", len(m.pinging))
	}
	// The rest come in and change no one's mind.
	m.flash = ""
	svc.answers <- app.PingResult{ID: "id0001", Name: "srv-01", OK: true, LatencyMs: 900}
	close(svc.answers)
	m = settle(t, m, batch[0])
	if m.flash != "" || len(m.pinging) != 0 || m.latency["id0001"].LatencyMs != 900 {
		t.Errorf("after the race: said %q, %d waited for, %+v", m.flash, len(m.pinging), m.latency)
	}
	if next, _ = m.Update(raceMsg{gen: m.race.gen}); next.(Model).flash != "" {
		t.Error("a timer of a finished race announced something")
	}
}

// unbatch is the first command of a batch that is not the spinner's.
func unbatch(cmd tea.Cmd) tea.Cmd {
	return func() tea.Msg {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			return batch[0]()
		}
		return msg
	}
}

// A second search takes the place of the first, whose end announces nothing.
func TestSecondRace(t *testing.T) {
	m, _ := measuring(t, 3)
	m.measures = false
	next, first := m.Update(keyPress("f"))
	next, second := next.Update(keyPress("f"))
	next, _ = next.Update(runCmd(unbatch(first)))
	if got := next.(Model).flash; got != "" {
		t.Errorf("the first search said %q", got)
	}
	next, _ = next.Update(runCmd(unbatch(second)))
	if got := next.(Model).flash; !strings.Contains(got, "is the fastest") {
		t.Errorf("the second search said %q", got)
	}
}

// While a check runs the order stays; it changes once, at the end.
func TestOrderHoldsDuringACheck(t *testing.T) {
	m, _ := measuring(t, 3)
	m.measures, m.sortLatency = false, true
	order := func(m Model) string {
		var ids []string
		for _, s := range m.subServers() {
			ids = append(ids, s.Name)
		}
		return strings.Join(ids, " ")
	}
	next, _ := m.Update(keyPress("P"))
	m = next.(Model)
	run := newPingRun([]string{"id0000", "id0001", "id0002"}, false, false)
	next, _ = m.Update(pingDoneMsg{run: run, part: true, refs: run.msg.refs, results: []app.PingResult{{ID: "id0002", OK: true, LatencyMs: 5}}})
	if got := order(next.(Model)); got != "srv-00 srv-01 srv-02" {
		t.Errorf("in the middle: %s", got)
	}
	next, _ = next.Update(pingDoneMsg{run: run, refs: run.msg.refs, results: []app.PingResult{{ID: "id0000", OK: true, LatencyMs: 9}, {ID: "id0001", OK: true, LatencyMs: 7}}})
	if got := order(next.(Model)); got != "srv-02 srv-01 srv-00" {
		t.Errorf("at the end: %s", got)
	}
}

// Through the tunnel a check times the tunnel: the keys say so.
func TestMeasuringThroughTheTunnel(t *testing.T) {
	m, svc := measuring(t, 3)
	m.conn, m.connMeta.Mode = newFakeConn("one"), 3
	for _, key := range []string{"p", "P", "f"} {
		next, _ := m.Update(keyPress(key))
		if got := next.(Model).flash; !strings.Contains(got, "cannot be timed") || len(svc.calls) != 0 {
			t.Errorf("%s said %q", key, got)
		}
	}
	if next, _ := m.Update(keyPress("s")); next.(Model).flashErr {
		t.Error("the figures there are can still be sorted by")
	}
}

// A run's answers come together when they come together.
func TestPingRunGathers(t *testing.T) {
	run := newPingRun([]string{"a", "b"}, false, false)
	for i := range 2 {
		run.events <- pingEvent{res: app.PingResult{ID: fmt.Sprint(i)}}
	}
	if msg := run.next().(pingDoneMsg); !msg.part || len(msg.results) != 2 {
		t.Errorf("first: %+v", msg)
	}
	run.events <- pingEvent{sent: true}
	close(run.events)
	if msg := run.next().(pingDoneMsg); msg.part || !msg.sent {
		t.Errorf("last: %+v", msg)
	}
	if msg := run.next().(pingDoneMsg); msg.part || msg.sent || slices.Contains(msg.refs, "c") {
		t.Errorf("after the end: %+v", msg)
	}
}
