package ui

import (
	"strings"
	"testing"
	"time"

	"noctis/internal/present"
)

func TestPerSecond(t *testing.T) {
	cases := []struct {
		delta   int64
		seconds float64
		want    int64
	}{
		{2048, 2, 1024}, // plain rate
		{-5, 1, 0},      // counter reset reads as zero, not a huge negative
		{1000, 0, 0},    // no elapsed time
		{1000, -1, 0},   // guard against a clock that went backwards
		{0, 1, 0},       // idle
	}
	for _, c := range cases {
		if got := perSecond(c.delta, c.seconds); got != c.want {
			t.Errorf("perSecond(%d, %v) = %d, want %d", c.delta, c.seconds, got, c.want)
		}
	}
}

func TestApplyStatsFirstSampleHasNoSpeed(t *testing.T) {
	m := plainModel()
	m.applyStats(statsMsg{up: 100, down: 200, ok: true})
	if !m.trafOK {
		t.Fatal("first sample did not mark trafOK")
	}
	if m.trafUp != 100 || m.trafDown != 200 {
		t.Errorf("totals not folded: up=%d down=%d", m.trafUp, m.trafDown)
	}
	if m.trafUpSpeed != 0 || m.trafDownSpeed != 0 {
		t.Errorf("first sample invented a speed: up=%d down=%d", m.trafUpSpeed, m.trafDownSpeed)
	}
}

func TestApplyStatsSecondSampleComputesSpeed(t *testing.T) {
	m := plainModel()
	// Seed a first sample one second in the past so the elapsed time is real.
	m.trafUp, m.trafDown = 1000, 2000
	m.trafAt, m.trafOK = time.Now().Add(-time.Second), true
	m.applyStats(statsMsg{up: 3000, down: 6000, ok: true})
	// ~2000 up and ~4000 down over ~1s. Allow slack for the elapsed measurement.
	if m.trafUpSpeed < 1500 || m.trafUpSpeed > 2500 {
		t.Errorf("up speed %d out of range", m.trafUpSpeed)
	}
	if m.trafDownSpeed < 3000 || m.trafDownSpeed > 5000 {
		t.Errorf("down speed %d out of range", m.trafDownSpeed)
	}
	if m.trafUp != 3000 || m.trafDown != 6000 {
		t.Errorf("totals not updated: up=%d down=%d", m.trafUp, m.trafDown)
	}
}

func TestApplyStatsNotOKClearsFlag(t *testing.T) {
	m := plainModel()
	m.trafOK = true
	m.applyStats(statsMsg{ok: false})
	if m.trafOK {
		t.Error("a failed sample left trafOK set")
	}
}

func TestResetTrafficClears(t *testing.T) {
	m := plainModel()
	m.trafUp, m.trafDown, m.trafUpSpeed, m.trafDownSpeed = 1, 2, 3, 4
	m.trafAt, m.trafOK = time.Now(), true
	m.resetTraffic()
	if m.trafUp != 0 || m.trafDown != 0 || m.trafUpSpeed != 0 || m.trafDownSpeed != 0 || m.trafOK || !m.trafAt.IsZero() {
		t.Errorf("resetTraffic left state: %+v", m)
	}
}

func TestFmtBytes(t *testing.T) {
	// One decimal below ten units, whole numbers above — aria2t's rule, and the
	// reason a size column does not carry a pointless ".0" on a big number.
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{10 * 1024, "10 KiB"},
		{1048576, "1.0 MiB"},
		{658 * 1024 * 1024, "658 MiB"},
		{1073741824, "1.0 GiB"},
		{1099511627776, "1.0 TiB"},
		{-5, "0 B"},
	}
	for _, c := range cases {
		if got := fmtBytes(c.n); got != c.want {
			t.Errorf("fmtBytes(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestFmtRate(t *testing.T) {
	// Nothing moving is a dash, not a zero: a measured zero and no measurement
	// are different, and the dash is one column on every terminal.
	cases := []struct {
		n    int64
		want string
	}{
		{0, "-"},
		{-1, "-"},
		{1024, "1 KiB/s"},
		{720 * 1024, "720 KiB/s"},
		{13 * 1024 * 1024, "13.0 MiB/s"},
	}
	for _, c := range cases {
		if got := fmtRate(c.n); got != c.want {
			t.Errorf("fmtRate(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestTrafficBodyNoSession(t *testing.T) {
	m := plainModel()
	m.screen = ScreenTraffic
	if !strings.Contains(m.render(), "Nothing is connected") {
		t.Errorf("traffic screen without a session:\n%s", m.render())
	}
}

func TestTrafficBodyWaiting(t *testing.T) {
	m := plainModel()
	m.screen = ScreenTraffic
	m.conn = newFakeConn("one")
	m.connMeta = ConnMeta{Core: "sing-box"}
	if !strings.Contains(m.render(), "Waiting") {
		t.Errorf("traffic screen before first sample:\n%s", m.render())
	}
}

func TestTrafficBodyUnsupportedXray(t *testing.T) {
	m := plainModel()
	m.screen = ScreenTraffic
	m.conn = newFakeConn("one")
	m.connMeta = ConnMeta{Core: "xray"}
	if !strings.Contains(m.render(), "does not report traffic") {
		t.Errorf("xray traffic screen:\n%s", m.render())
	}
}

func TestTrafficBodyConnected(t *testing.T) {
	m := plainModel()
	m.screen = ScreenTraffic
	m.conn = newFakeConn("one")
	m.connMeta = ConnMeta{Core: "sing-box"}
	m.trafOK = true
	m.trafDown, m.trafDownSpeed = 2048, 1024
	m.trafUp, m.trafUpSpeed = 4096, 512
	out := m.render()
	if !strings.Contains(out, "download") || !strings.Contains(out, "2.0 KiB") || !strings.Contains(out, "1 KiB/s") {
		t.Errorf("download line missing:\n%s", out)
	}
	if !strings.Contains(out, "upload") || !strings.Contains(out, "4.0 KiB") {
		t.Errorf("upload line missing:\n%s", out)
	}
}

func TestStatsCmdNilWithoutConn(t *testing.T) {
	m := plainModel()
	if m.statsCmd() != nil {
		t.Error("statsCmd returned a command with no connection")
	}
}

func TestStatsCmdReadsConn(t *testing.T) {
	m := plainModel()
	c := newFakeConn("one")
	c.statsUp, c.statsDown, c.statsOK = 10, 20, true
	m.conn = c
	msg := runCmd(m.statsCmd())
	s, ok := msg.(statsMsg)
	if !ok {
		t.Fatalf("expected statsMsg, got %T", msg)
	}
	if s.up != 10 || s.down != 20 || !s.ok {
		t.Errorf("stats not read through: %+v", s)
	}
}

func TestTickSamplesTrafficWhenConnected(t *testing.T) {
	m := plainModel()
	c := newFakeConn("one")
	c.statsUp, c.statsDown, c.statsOK = 5, 7, true
	m.conn = c
	// The tick with a live session batches reload, the next tick, and a stats
	// read; exercising the branch is enough — the read itself is covered by
	// TestStatsCmdReadsConn.
	if _, cmd := m.Update(tickMsg{}); cmd == nil {
		t.Error("tick produced no command while connected")
	}
}

func TestApplyStatsThroughUpdate(t *testing.T) {
	m := plainModel()
	m.conn = newFakeConn("one")
	mm, _ := m.Update(statsMsg{up: 1, down: 2, ok: true})
	if !mm.(Model).trafOK {
		t.Error("statsMsg not applied through Update")
	}
}

// The formatting helpers, at the edges the screens do not routinely reach.
func TestFormatHelpers(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "-"},
		{19 * time.Second, "19s"},
		{7*time.Minute + 12*time.Second, "7m 12s"},
		{time.Hour + 4*time.Minute, "1h 4m"},
	} {
		if got := fmtDuration(c.d); got != c.want {
			t.Errorf("fmtDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
	// An axis label drops a bare zero-second tail.
	if got := fmtSpan(3 * time.Minute); got != "3m" {
		t.Errorf("fmtSpan = %q, want 3m", got)
	}
	if got := fmtSpan(90 * time.Second); got != "1m 30s" {
		t.Errorf("fmtSpan = %q", got)
	}
	// A clipped name reads as clipped.
	if got := truncEllipsis("abcdef", 4); got != "abc…" {
		t.Errorf("truncEllipsis = %q", got)
	}
	if got := truncEllipsis("abc", 9); got != "abc" {
		t.Errorf("a short name was touched: %q", got)
	}
	if got := truncEllipsis("abc", 1); got != "…" {
		t.Errorf("one column = %q", got)
	}
	if got := truncEllipsis("abc", 0); got != "" {
		t.Errorf("no columns = %q", got)
	}
}

// A panel that runs out of room says how many rows it left out.
func TestCapRows(t *testing.T) {
	m := plainModel()
	rows := []string{"a", "b", "c", "d"}
	if got := m.capRows(rows, 9); len(got) != 4 {
		t.Errorf("nothing to cap: %v", got)
	}
	got := m.capRows(rows, 3)
	if len(got) != 3 || got[2] != "and 2 more" {
		t.Errorf("capRows = %v", got)
	}
	if got := m.capRows(rows, 0); len(got) != 1 || !strings.Contains(got[0], "more") {
		t.Errorf("a capacity of nothing = %v", got)
	}
}

// The progress bar's halves add up to the width at every fraction.
func TestBarGlyphs(t *testing.T) {
	for _, frac := range []float64{-1, 0, 0.01, 0.5, 0.999, 1, 2} {
		f, e := barGlyphs(frac, 10)
		if w := present.Width(f) + present.Width(e); w != 10 {
			t.Errorf("bar(%v) is %d columns, want 10: %q|%q", frac, w, f, e)
		}
	}
	if f, e := barGlyphs(0.5, 0); f != "" || e != "" {
		t.Errorf("a bar with no width drew %q|%q", f, e)
	}
	if _, e := barGlyphs(0, 4); e != "────" {
		t.Errorf("an empty bar = %q", e)
	}
	if f, _ := barGlyphs(1, 4); f != "━━━━" {
		t.Errorf("a full bar = %q", f)
	}
}

// A sparkline fills its width, keeps the newest samples, and never draws a
// non-zero sample as an empty cell.
func TestSpark(t *testing.T) {
	if got := spark([]int64{1, 2, 3}, 3, 0); got != "" {
		t.Errorf("no width = %q", got)
	}
	got := spark([]int64{1, 2, 3}, 3, 6)
	if present.Width(got) != 6 {
		t.Errorf("spark %q is not 6 columns", got)
	}
	if !strings.HasPrefix(got, "   ") {
		t.Errorf("a short history is not right-aligned: %q", got)
	}
	// More samples than columns keeps the newest.
	if got := spark([]int64{9, 9, 9, 1}, 9, 2); present.Width(got) != 2 {
		t.Errorf("spark %q is not 2 columns", got)
	}
	// A trickle is visible.
	trickle := spark([]int64{1}, 1000, 1)
	if trickle == "▁" {
		t.Log("floor level")
	}
	if trickle == " " {
		t.Errorf("a non-zero sample drew as nothing")
	}
	// A sample at the peak is the top level.
	if got := spark([]int64{5}, 5, 1); got != "█" {
		t.Errorf("peak sample = %q", got)
	}
	// Zero peak means no scale: everything reads empty rather than dividing.
	if got := spark([]int64{0, 0}, 0, 2); got != "▁▁" {
		t.Errorf("no peak = %q", got)
	}
}

// The ring keeps the newest samples, oldest first, and tolerates a nil receiver.
func TestRing(t *testing.T) {
	r := newRing(3)
	for i := int64(1); i <= 5; i++ {
		r.push(i)
	}
	got := r.slice()
	if len(got) != 3 || got[0] != 3 || got[2] != 5 {
		t.Errorf("ring = %v", got)
	}
	if r.max() != 5 {
		t.Errorf("max = %d", r.max())
	}
	var nilRing *ring
	nilRing.push(1)
	if nilRing.slice() != nil || nilRing.max() != 0 {
		t.Error("a nil ring did not read as empty")
	}
	empty := newRing(0)
	empty.push(1)
	if len(empty.slice()) != 0 || empty.max() != 0 {
		t.Error("a zero-size ring stored something")
	}
}
