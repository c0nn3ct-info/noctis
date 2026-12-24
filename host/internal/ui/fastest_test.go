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

func speedServers() []app.ServerSummary {
	return []app.ServerSummary{
		{ID: "1", Name: "far", Protocol: "vless", Subscription: "A", SubscriptionID: "a"},
		{ID: "2", Name: "near", Protocol: "vless", Subscription: "A", SubscriptionID: "a"},
		{ID: "3", Name: "dead", Protocol: "vless", Subscription: "A", SubscriptionID: "a"},
		{ID: "4", Name: "quic", Protocol: "hysteria2", UDP: true, Subscription: "A", SubscriptionID: "a"},
		{ID: "5", Name: "norun", Protocol: "vless", Unsupported: []string{"x"}, Subscription: "A", SubscriptionID: "a"},
		{ID: "6", Name: "elsewhere", Protocol: "wireguard", UDP: true, Source: "manual"},
	}
}

func speedModel(svc Service) Model {
	return New(i18n.Default, plainASCII).WithSize(100, 24).WithService(svc).WithServers(speedServers())
}

// f checks what can be compared and leaves the cursor on the quickest. It never
// connects: the first to answer may be in the wrong country.
func TestFastestMovesTheCursor(t *testing.T) {
	svc := &fakeService{results: map[string]app.PingResult{
		"1": {ID: "1", Name: "far", OK: true, LatencyMs: 240},
		"2": {ID: "2", Name: "near", OK: true, LatencyMs: 31},
		"3": {ID: "3", Name: "dead", Error: "timeout"},
	}}
	m, cmd := tea.Model(speedModel(svc)).Update(keyPress("f"))
	if !strings.Contains(m.(Model).render(), "Checking 3 servers") {
		t.Errorf("no word that a check is out:\n%s", m.(Model).render())
	}
	m, next := m.Update(runCmd(cmd))
	got := m.(Model)
	// The server over UDP and the one no core runs are not raced.
	if len(svc.calls) != 1 || strings.Join(svc.calls[0], "") != "123" {
		t.Errorf("raced %v", svc.calls)
	}
	if s, _ := got.focusedServer(); s.ID != "2" {
		t.Errorf("cursor on %q, want near", s.Name)
	}
	if !strings.Contains(got.flash, "near") || !strings.Contains(got.flash, "31 ms") {
		t.Errorf("message: %q", got.flash)
	}
	if got.connecting || got.conn != nil || next != nil || svc.connectedRef != "" {
		t.Error("finding the fastest connected to it")
	}
}

func TestFastestWithoutAnAnswer(t *testing.T) {
	svc := &fakeService{results: map[string]app.PingResult{
		"1": {ID: "1", Error: "timeout"}, "2": {ID: "2", Error: "timeout"}, "3": {ID: "3", Error: "timeout"},
	}}
	m, cmd := tea.Model(speedModel(svc)).Update(keyPress("f"))
	m, _ = m.Update(runCmd(cmd))
	if got := m.(Model); !got.flashErr || got.cursor != 0 {
		t.Errorf("none answered: message %q, cursor %d", got.flash, got.cursor)
	}
	// A check that could not run at all says why, and leaves nothing "checking".
	broken := speedModel(svc)
	broken.pinging = map[string]bool{"1": true}
	after, _ := broken.Update(pingDoneMsg{refs: []string{"1"}, err: errors.New("no network"), race: true})
	if got := after.(Model); !strings.Contains(got.flash, "no network") || len(got.pinging) != 0 {
		t.Errorf("a failed check: message %q, pinging %v", got.flash, got.pinging)
	}
}

// A group with nothing a TCP check measures says so instead of racing nobody; so
// does checking it.
func TestFastestAndCheckOverUDP(t *testing.T) {
	m := speedModel(&fakeService{})
	m.focusServer("6")
	for _, k := range []string{"f", "p", "P"} {
		if k == "P" { // P is the whole library, so here all of it is over UDP
			m = m.WithServers(speedServers()[5:])
		}
		got, cmd := tea.Model(m).Update(keyPress(k))
		if cmd != nil || got.(Model).flash == "" {
			t.Errorf("%s on a group over UDP: command %v, message %q", k, cmd != nil, got.(Model).flash)
		}
	}
	empty := speedModel(&fakeService{})
	empty.filter = "zzzz"
	if got, cmd := tea.Model(empty).Update(keyPress("P")); cmd != nil || got.(Model).flash == "" {
		t.Error("checking an empty list said nothing")
	}
}

// The reader may have moved on while the check ran: they are told, not taken back.
func TestFastestElsewhere(t *testing.T) {
	results := []app.PingResult{{ID: "2", Name: "near", OK: true, LatencyMs: 31}}
	m := speedModel(&fakeService{})
	m.focusServer("6")
	got, _ := m.Update(pingDoneMsg{refs: []string{"2"}, results: results, race: true})
	if s, _ := got.(Model).focusedServer(); s.ID != "6" || !strings.Contains(got.(Model).flash, "near") {
		t.Errorf("cursor on %q, message %q", s.ID, got.(Model).flash)
	}
	// Already on it.
	on := speedModel(&fakeService{})
	on.conn, on.connMeta = newFakeConn("near"), ConnMeta{ServerID: "2", Server: "near"}
	got, _ = on.Update(pingDoneMsg{refs: []string{"2"}, results: results, race: true})
	if got.(Model).cursor != 0 || !strings.Contains(got.(Model).flash, "near") {
		t.Errorf("already on the fastest: cursor %d, message %q", got.(Model).cursor, got.(Model).flash)
	}
}

// s orders by latency and back; the cursor stays on its server through both, and
// so does a figure that arrives later.
func TestSortKeepsTheCursorOnItsServer(t *testing.T) {
	m := tea.Model(speedModel(&fakeService{}))
	m, _ = m.Update(keyPress("s"))
	if got := m.(Model); !got.sortLatency || got.flash != i18n.Default.T("tui.flash.sort.unmeasured") {
		t.Errorf("sorting with nothing measured: %q", got.flash)
	}
	m, _ = m.Update(pingDoneMsg{refs: []string{"1", "2", "3"}, results: []app.PingResult{
		{ID: "1", OK: true, LatencyMs: 240}, {ID: "2", OK: true, LatencyMs: 31}, {ID: "3", Error: "timeout"},
	}})
	order := func(m tea.Model) string {
		out := ""
		for _, s := range m.(Model).subServers() {
			out += s.ID
		}
		return out
	}
	// Quickest, slower, not measurable or not checked, then the one that failed.
	if got := order(m); got != "21453" {
		t.Errorf("order %s, want 21453", got)
	}
	if s, _ := m.(Model).focusedServer(); s.ID != "1" {
		t.Errorf("the cursor moved to %q", s.Name)
	}
	m, _ = m.Update(keyPress("s"))
	if got := order(m); got != "12345" || m.(Model).cursor != 0 {
		t.Errorf("back to the original order: %s, cursor %d", got, m.(Model).cursor)
	}
	m, _ = m.Update(keyPress("s"))
	if m.(Model).flash != i18n.Default.T("tui.flash.sort.on") {
		t.Errorf("message: %q", m.(Model).flash)
	}
	if cols := m.(Model); !strings.Contains(cols.render(), "by latency") {
		t.Errorf("the order is not said:\n%s", cols.render())
	}
}

// The library changes under a reader on another screen; coming back, the cursor
// is on the server it was left on.
func TestReloadKeepsTheServerWhileAway(t *testing.T) {
	m := tea.Model(speedModel(&fakeService{}))
	m, _ = m.Update(keyPress("down"))
	m, _ = m.Update(keyPress("4"))
	list := append([]app.ServerSummary{{ID: "0", Name: "new", Protocol: "vless", Subscription: "A", SubscriptionID: "a"}}, speedServers()...)
	m, _ = m.Update(reloadedMsg{servers: list})
	m, _ = m.Update(keyPress("1"))
	if s, _ := m.(Model).focusedServer(); s.ID != "2" {
		t.Errorf("came back to %q, want near", s.Name)
	}
	// A model built without New has no saved cursors to keep.
	bare := Model{}
	bare.saveCursorFor(ScreenServers, 3)
	if bare.screenCursor[ScreenServers] != 3 {
		t.Error("the cursor was not saved")
	}
	if bare.focusServer("nope") {
		t.Error("a server that is not there was focused")
	}
}

// With the latency column off, the keys that only fill it say so.
func TestLatencyColumnCanBeOff(t *testing.T) {
	m := speedModel(&fakeService{}).WithConfig([]app.ConfigEntry{{Group: "library", Name: "showLatency", Value: "false"}})
	if strings.Contains(m.render(), "LATENCY") {
		t.Errorf("the column is still there:\n%s", m.render())
	}
	for _, k := range []string{"p", "P", "s"} {
		got, cmd := tea.Model(m).Update(keyPress(k))
		if cmd != nil || got.(Model).flash != i18n.Default.T("tui.off.latency") {
			t.Errorf("%s with the column off: %q", k, got.(Model).flash)
		}
	}
}

func TestLatencyTones(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true}).WithServers(speedServers())
	m.latency = map[string]app.PingResult{
		"1": {ID: "1", OK: true, LatencyMs: 40}, "2": {ID: "2", OK: true, LatencyMs: latencyWarn},
		"3": {ID: "3", OK: true, LatencyMs: latencyBad},
	}
	for id, want := range map[string]tone{"1": toneDim, "2": toneWarn, "3": toneBad} {
		for _, s := range speedServers() {
			if s.ID == id {
				if _, got := m.latencyCell(s); got != want && !(id == "1" && got == toneText) {
					t.Errorf("latency of %s: tone %d, want %d", id, got, want)
				}
			}
		}
	}
}
