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

// noTest switches the connection test off, for a test about something else: a
// connect then gives back the stream's command alone.
var noTest = []app.ConfigEntry{{Name: "testConnection", Value: "false"}}

func connModel(svc Service) tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(80, 20).WithService(svc).WithConfig(noTest).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
		{ID: "2", Name: "two", Protocol: "vless"},
	}))
}

func TestConnectFlow(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	// Enter connects the focused server.
	m, cmd := m.Update(keyPress("enter"))
	if !m.(Model).connecting {
		t.Fatal("enter did not start connecting")
	}
	if !strings.Contains(m.(Model).render(), "Connecting to one") {
		t.Errorf("no connecting status:\n%s", m.(Model).render())
	}
	msg := runCmd(cmd)
	if _, ok := msg.(connectedMsg); !ok {
		t.Fatalf("expected connectedMsg, got %T", msg)
	}
	m, cmd = m.Update(msg) // conn set, waitEvent issued
	if svc.connectedRef != "1" {
		t.Errorf("connected ref %q", svc.connectedRef)
	}
	mm := m.(Model)
	if mm.conn == nil || mm.connMeta.ServerID != "1" {
		t.Errorf("conn/meta not set: %+v", mm.connMeta)
	}
	// The card names the server and the row says it is the one in use.
	out := mm.render()
	if !strings.Contains(out, "Connected to one") || !strings.Contains(out, "connected  ") {
		t.Errorf("connected frame:\n%s", out)
	}
	// A log line streams into the Log screen.
	svc.connOut.events <- ConnEvent{Log: "core says hello"}
	msg = runCmd(cmd) // waitEvent reads the line
	m, cmd = m.Update(msg)
	m2 := m.(Model)
	m2.screen = ScreenLog
	if !strings.Contains(m2.render(), "core says hello") {
		t.Errorf("log line not shown:\n%s", m2.render())
	}
	// Closing the stream clears the connection.
	svc.connOut.Stop()
	msg = runCmd(cmd)
	if _, ok := msg.(streamClosedMsg); !ok {
		t.Fatalf("expected streamClosedMsg, got %T", msg)
	}
	m, _ = m.Update(msg)
	if m.(Model).conn != nil {
		t.Error("conn not cleared after stream close")
	}
}

func TestConnectExitEvent(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, cmd = m.Update(runCmd(cmd)) // connectedMsg -> waitEvent
	svc.connOut.events <- ConnEvent{Exit: true, Err: "boom"}
	m, _ = m.Update(runCmd(cmd))
	if !strings.Contains(m.(Model).connErr, "boom") {
		t.Errorf("exit error not recorded: %q", m.(Model).connErr)
	}
}

func TestConnectFailed(t *testing.T) {
	svc := &fakeService{connErr: errors.New("no core")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	msg := runCmd(cmd)
	if _, ok := msg.(connectFailedMsg); !ok {
		t.Fatalf("expected connectFailedMsg, got %T", msg)
	}
	m, _ = m.Update(msg)
	mm := m.(Model)
	if mm.connecting || mm.conn != nil {
		t.Error("failed connect left connecting state")
	}
	if !strings.Contains(mm.render(), "no core") {
		t.Errorf("connect error not shown:\n%s", mm.render())
	}
}

func TestEnterOnActiveServerDisconnects(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected to the focused server
	// Enter on the active server toggles it off, rather than opening details.
	m, cmd = m.Update(keyPress("enter"))
	if m.(Model).showDetail {
		t.Error("enter on the active server opened details instead of disconnecting")
	}
	if cmd == nil {
		t.Error("enter on the active server issued no disconnect")
	}
	runCmd(cmd) // the disconnect stops the fake conn
	if !svc.connOut.stopped {
		t.Error("the session was not stopped")
	}
}

func TestEnterOnAnotherServerSwitches(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected to server 1
	// Move to server 2 and press Enter: it queues a switch and stops the current.
	m, _ = m.Update(keyPress("down"))
	m, cmd = m.Update(keyPress("enter"))
	if m.(Model).pendingConnect != "2" {
		t.Errorf("switch did not queue server 2: %q", m.(Model).pendingConnect)
	}
	if cmd == nil {
		t.Error("switch issued no disconnect of the current session")
	}
	// When the old stream closes, the queued server connects.
	m, cmd = m.Update(streamClosedMsg{})
	if !m.(Model).connecting || m.(Model).connectID != "2" {
		t.Errorf("after the stream closed, server 2 did not start: %+v", m.(Model).connectID)
	}
}

func TestDisconnect(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected
	// x disconnects.
	_, cmd = m.Update(keyPress("x"))
	if cmd == nil {
		t.Fatal("x issued no disconnect")
	}
	runCmd(cmd)
	if !svc.connOut.stopped {
		t.Error("disconnect did not stop the connection")
	}
}

func TestQuitStopsConnection(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := connModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected
	// Leaving with a live session is a question, whatever the session reaches.
	m, _ = m.Update(keyPress("q"))
	if m.(Model).quitting || m.(Model).confirm != confirmQuit {
		t.Fatal("q left a live session without asking")
	}
	next, cmd := m.Update(keyPress("y"))
	if !next.(Model).quitting || cmd == nil {
		t.Fatal("y did not quit with a cleanup command")
	}
	runQuitCmd(cmd)
	if !svc.connOut.stopped {
		t.Error("quitting left the core running")
	}
}

func TestConnectGuards(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	// Off the servers screen: Enter does nothing.
	m := connModel(svc)
	m, _ = m.Update(keyPress("2"))
	if _, cmd := m.Update(keyPress("enter")); cmd != nil {
		t.Error("enter on routes connected")
	}
	// No service: Enter is a no-op.
	ns := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 20).
		WithServers([]app.ServerSummary{{ID: "1", Name: "x"}}))
	if _, cmd := ns.Update(keyPress("enter")); cmd != nil {
		t.Error("enter with no service connected")
	}
}

func TestLogScreenEmpty(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20)
	m.screen = ScreenLog
	if !strings.Contains(m.render(), "Nothing is connected") {
		t.Errorf("empty log screen:\n%s", m.render())
	}
}

func TestAppendLogRingTrims(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true})
	for i := 0; i < maxLogLines+50; i++ {
		m.appendLog("line")
	}
	if len(m.connLog) != maxLogLines {
		t.Errorf("log ring = %d, want %d", len(m.connLog), maxLogLines)
	}
}

func TestLogScreenShowsErrorAndTail(t *testing.T) {
	// With no lines but an error, the error shows.
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 14)
	m.screen = ScreenLog
	m.connErr = "the core exited: boom"
	if !strings.Contains(m.render(), "boom") {
		t.Errorf("log error not shown:\n%s", m.render())
	}
	// A log longer than the window shows its tail.
	m.connErr = ""
	for i := 0; i < 100; i++ {
		m.appendLog("L" + itoaTest(i))
	}
	out := m.render()
	if !strings.Contains(out, "L99") || strings.Contains(out, "L00\n") {
		t.Errorf("log tail not followed:\n%s", out)
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
