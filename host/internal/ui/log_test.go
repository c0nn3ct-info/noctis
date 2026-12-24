package ui

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/i18n"
	"noctis/internal/present"
)

// logModel is the Log screen with a session and the given lines.
func logModel(lines ...string) Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24)
	m.screen = ScreenLog
	m.conn = newFakeConn("one")
	m.connMeta = ConnMeta{ServerID: "1", Server: "one"}
	for _, ln := range lines {
		m.appendLog(ln)
	}
	return m
}

// f holds the view still and lets it go again; the header says which it is.
func TestLogFollowToggle(t *testing.T) {
	m := tea.Model(logModel("INFO[0000] one", "INFO[0001] two"))
	if !strings.Contains(m.(Model).render(), "following") {
		t.Errorf("the log did not start following:\n%s", m.(Model).render())
	}
	m, _ = m.Update(keyPress("f"))
	if m.(Model).logFollow || !strings.Contains(m.(Model).render(), "held") {
		t.Errorf("f did not hold the view:\n%s", m.(Model).render())
	}
	m, _ = m.Update(keyPress("f"))
	if !m.(Model).logFollow {
		t.Error("f did not resume following")
	}
	// f is the Log screen's key; elsewhere it does nothing.
	other := logModel("INFO[0000] one")
	other.screen = ScreenServers
	if next, _ := tea.Model(other).Update(keyPress("f")); !next.(Model).logFollow {
		t.Error("f toggled the follow from another screen")
	}
}

// l cycles the level filter, and the header reports what the filter is hiding.
func TestLogLevelFilter(t *testing.T) {
	m := tea.Model(logModel(
		"DEBUG[0000] dialing", "INFO[0000] started",
		"WARN[0001] slow resolve", "ERROR[0002] refused", "plain line with no level",
	))
	// all -> info -> warnings -> errors -> all
	want := []struct {
		level int
		shown int
	}{{logLevelInfo, 4}, {logLevelWarn, 2}, {logLevelError, 1}, {logLevelAll, 5}}
	for _, w := range want {
		m, _ = m.Update(keyPress("l"))
		mm := m.(Model)
		if mm.logLevel != w.level {
			t.Fatalf("l gave level %d, want %d", mm.logLevel, w.level)
		}
		if got := len(mm.logLines()); got != w.shown {
			t.Errorf("level %d shows %d lines, want %d", w.level, got, w.shown)
		}
		if !strings.Contains(mm.render(), strconv.Itoa(w.shown)+"/5 lines") {
			t.Errorf("the header does not report the window:\n%s", mm.render())
		}
	}
	// A filter that hides everything says so rather than showing a blank page.
	quiet := logModel("INFO[0000] started")
	quiet.logLevel = logLevelError
	if !strings.Contains(quiet.render(), "No line at this level") {
		t.Errorf("an empty filter result said nothing:\n%s", quiet.render())
	}
	// An unlabelled line is ordinary output, so it reads as info.
	if got := lineLevel("just some text"); got != logLevelInfo {
		t.Errorf("unlabelled line level %d, want %d", got, logLevelInfo)
	}
	if got := logLevelName(logLevelCount); got != "all" {
		t.Errorf("unknown level name %q", got)
	}
}

// The ring drops the oldest past its caps, and says how many it dropped rather
// than quietly shortening the history (§5.12, §5.14).
func TestLogRingCountsWhatItDrops(t *testing.T) {
	m := logModel()
	for i := 0; i < maxLogLines+5; i++ {
		m.appendLog("INFO line " + strconv.Itoa(i))
	}
	if len(m.connLog) != maxLogLines {
		t.Fatalf("ring holds %d lines, want %d", len(m.connLog), maxLogLines)
	}
	if m.logDropped != 5 {
		t.Errorf("dropped count %d, want 5", m.logDropped)
	}
	if !strings.Contains(m.render(), "5 lines dropped") {
		t.Errorf("the dropped count is not visible:\n%s", m.render())
	}
	// The byte cap bites before the line cap for very long lines.
	big := logModel()
	long := strings.Repeat("x", 64*1024)
	for i := 0; i < 20; i++ {
		big.appendLog(long)
	}
	if big.logBytes > maxLogBytes || big.logDropped == 0 {
		t.Errorf("byte cap held %d bytes, dropped %d", big.logBytes, big.logDropped)
	}
}

// Scrolling releases the follow and holds the view; End takes it back to the
// tail (§5.14: follow until a manual scroll).
func TestLogScrollingReleasesTheFollow(t *testing.T) {
	lines := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		lines = append(lines, "INFO line "+strconv.Itoa(i))
	}
	m := tea.Model(logModel(lines...))
	tail := m.(Model).logStart()
	m, _ = m.Update(keyPress("k")) // up
	mm := m.(Model)
	if mm.logFollow || mm.logStart() != tail-1 {
		t.Errorf("up did not hold the view one line back: follow=%v start=%d tail=%d", mm.logFollow, mm.logStart(), tail)
	}
	m, _ = m.Update(keyPress("j"))
	if m.(Model).logStart() != tail {
		t.Errorf("down did not step forward: %d", m.(Model).logStart())
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.(Model).logStart() >= tail {
		t.Errorf("pgup did not page back: %d", m.(Model).logStart())
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	m, _ = m.Update(keyPress("g")) // home
	if m.(Model).logStart() != 0 {
		t.Errorf("g did not go to the start: %d", m.(Model).logStart())
	}
	m, _ = m.Update(keyPress("G")) // end
	if !m.(Model).logFollow || m.(Model).logStart() != tail {
		t.Errorf("G did not resume the tail: follow=%v start=%d", m.(Model).logFollow, m.(Model).logStart())
	}
	// A key that is not navigation leaves the view alone.
	m, _ = m.Update(keyPress("z"))
	if !m.(Model).logFollow {
		t.Error("an unrelated key released the follow")
	}
	// The wheel is the same accelerator.
	m, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.(Model).logFollow {
		t.Error("the wheel did not hold the view")
	}
	m, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.(Model).logStart() != tail {
		t.Errorf("the wheel did not scroll forward: %d", m.(Model).logStart())
	}
	if next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseLeft}); next.(Model).logStart() != tail {
		t.Error("a non-wheel button moved the log")
	}
}

// l is the Log screen's key; on the servers screen it is still the right arrow.
func TestLogLevelKeyLeavesOtherScreensAlone(t *testing.T) {
	m := logModel("INFO[0000] one")
	m.screen, m.pane = ScreenServers, paneSubs
	next, _ := tea.Model(m).Update(keyPress("l"))
	if next.(Model).logLevel != logLevelAll {
		t.Error("l changed the log level from another screen")
	}
	if next.(Model).pane != paneSubs {
		t.Error("l on the servers screen was not the right arrow")
	}
}

// A frame with no room for a single row still answers rather than dividing by a
// zero page.
func TestLogViewSurvivesAFrameWithNoRows(t *testing.T) {
	m := logModel("INFO[0000] one", "INFO[0001] two")
	m.height = minHeight - 10 // no work area at all
	if m.visibleRows() > 0 {
		t.Fatalf("expected no visible rows, got %d", m.visibleRows())
	}
	if got := m.logStart(); got != 1 {
		t.Errorf("logStart with no rows = %d, want 1", got)
	}
	next := m.navigateLog(keyPress("k"))
	if next.logFollow {
		t.Error("navigating a rowless frame did not hold the view")
	}
}

// A level change cannot leave the held view pointing past the end of the log.
func TestLogHeldViewIsClampedByTheFilter(t *testing.T) {
	lines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		lines = append(lines, "INFO line "+strconv.Itoa(i))
	}
	m := logModel(lines...)
	m.logFollow, m.logTop = false, 30
	m.logLevel = logLevelError // hides everything
	m.clampLogTop()
	if m.logTop != 0 || m.logStart() != 0 {
		t.Errorf("the held view was not clamped: top=%d start=%d", m.logTop, m.logStart())
	}
}

// s writes the log where the reader asks (§5.5: log.export). The lines travel
// with the command, so a log that grows during the write cannot change what was
// written.
func TestLogExport(t *testing.T) {
	svc := &fakeService{}
	m := logModel("INFO[0000] one", "WARN[0001] two").WithService(svc)
	mm := tea.Model(m)
	mm, _ = mm.Update(keyPress("s"))
	if !mm.(Model).renaming || mm.(Model).renameKind != renameLogPath {
		t.Fatalf("s did not open the export field: %+v", mm.(Model).renameKind)
	}
	if got := mm.(Model).renameInput.value; !strings.HasPrefix(got, "noctis-log-") || !strings.HasSuffix(got, ".txt") {
		t.Errorf("suggested path %q", got)
	}
	out := mm.(Model).render()
	if !strings.Contains(out, "Export the log") || !strings.Contains(out, "Export  Enter") {
		t.Errorf("export overlay:\n%s", out)
	}
	// Enter writes; the flash names the file.
	mm2, cmd := mm.Update(keyPress("enter"))
	if mm2.(Model).renaming {
		t.Error("enter left the export field open")
	}
	msg := runCmd(cmd)
	if svc.exportPath == "" || len(svc.exportLines) != 2 {
		t.Fatalf("export got path %q and %d lines", svc.exportPath, len(svc.exportLines))
	}
	done, _ := mm2.Update(msg)
	if !strings.Contains(done.(Model).flash, "Wrote the log to") || done.(Model).flashErr {
		t.Errorf("flash %q err=%v", done.(Model).flash, done.(Model).flashErr)
	}
	// A failed write says so and does not pretend otherwise.
	svc.exportErr = errors.New("permission denied")
	again, cmd := tea.Model(mm2.(Model)).Update(keyPress("s"))
	again, _ = again.Update(keyPress("enter"))
	bad, _ := again.Update(runCmd(cmd))
	_ = bad
	fail, _ := again.Update(exportedMsg{err: errors.New("permission denied")})
	if !fail.(Model).flashErr || !strings.Contains(fail.(Model).flash, "permission denied") {
		t.Errorf("failed export flash %q", fail.(Model).flash)
	}
	// Only the level-filtered lines are written, since those are what is shown.
	filtered := logModel("INFO[0000] one", "ERROR[0001] two").WithService(svc)
	filtered.logLevel = logLevelError
	svc.exportErr = nil
	runCmd(filtered.exportLogCmd("out.txt"))
	if len(svc.exportLines) != 1 {
		t.Errorf("filtered export wrote %d lines, want 1", len(svc.exportLines))
	}
	// Nothing to export says so rather than writing an empty file.
	bare := tea.Model(logModel().WithService(svc))
	bare, _ = bare.Update(keyPress("s"))
	if bare.(Model).renaming || !bare.(Model).flashErr {
		t.Errorf("empty export: renaming=%v flash=%q", bare.(Model).renaming, bare.(Model).flash)
	}
}
