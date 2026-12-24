package ui

import (
	"strconv"
	"strings"
	"time"

	"noctis/internal/present"
)

// Numbers and the fixed marks that sit in aligned columns, written the way
// aria2t writes them. Two rules run through all of it.
//
// The first is width. A glyph in a table cell must be one column on every
// terminal, and several obvious choices are not: the em dash, the bullet and
// the status icons (● ⏸ ✓) are East-Asian-ambiguous or emoji, and a terminal in
// ambiguous-wide mode draws them two cells wide. One such glyph shifts every
// column to its right on that row and nowhere else, so the table frays a line
// at a time. The marks below are ASCII for that reason and no other.
//
// The second is precision. A size reads with one decimal below ten units and
// none above — 5.8 GiB, 628 MiB — because a decimal on a large number is noise
// and its absence on a small one is a loss. A rate keeps its decimal only from
// MiB/s up, where the difference is worth a column.

// dash is the "nothing here" mark for an aligned cell: one column everywhere.
const dash = "-"

// fmtBytes renders a byte count: integers under a kibibyte, one decimal below
// ten units, whole numbers above.
func fmtBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatInt(n, 10) + " B"
	}
	if v < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64) + " " + units[i]
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + units[i]
}

// fmtRate renders a transfer rate. Nothing moving is a dash rather than a zero:
// a rate of zero and no measurement at all are different things, and the column
// should not claim the first when it means the second.
func fmtRate(n int64) string {
	if n <= 0 {
		return dash
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i >= 2 {
		return strconv.FormatFloat(v, 'f', 1, 64) + " " + units[i] + "/s"
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + units[i] + "/s"
}

// rate is a transfer speed in the unit the reader chose: bytes, or the bits a
// provider sells it in, which count in thousands.
func (m Model) rate(n int64) string {
	if m.pref("speedUnit") != "bits" || n <= 0 {
		return fmtRate(n)
	}
	units := []string{"bit", "kbit", "Mbit", "Gbit", "Tbit"}
	v, i := float64(n)*8, 0
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	prec := 0
	if i >= 2 {
		prec = 1
	}
	return strconv.FormatFloat(v, 'f', prec, 64) + " " + units[i] + "/s"
}

// fmtDuration renders a span as "19s", "7m 12s", "1h 4m".
func fmtDuration(d time.Duration) string {
	s := int64(d.Seconds())
	switch {
	case s < 0:
		return dash
	case s < 60:
		return strconv.FormatInt(s, 10) + "s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + "m " + strconv.FormatInt(s%60, 10) + "s"
	default:
		return strconv.FormatInt(s/3600, 10) + "h " + strconv.FormatInt((s%3600)/60, 10) + "m"
	}
}

// fmtSpan renders a span as an axis label: whole minutes read as "3m" rather
// than "3m 0s", which is noise on a tick mark.
func fmtSpan(d time.Duration) string {
	if s := int64(d.Seconds()); s >= 60 && s%60 == 0 {
		return strconv.FormatInt(s/60, 10) + "m"
	}
	return fmtDuration(d)
}

// truncEllipsis shortens to w columns and marks the cut, so a clipped name
// reads as clipped rather than as a shorter name.
func truncEllipsis(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if present.Width(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	return present.TruncateWidth(s, w-1) + "…"
}

// capRows keeps at most n rows, folding the rest into a line that says how many
// were left out — a panel that silently stops listing is worse than one that
// admits it.
func (m Model) capRows(rows []string, n int) []string {
	if n < 1 {
		n = 1
	}
	if len(rows) <= n {
		return rows
	}
	out := append([]string(nil), rows[:n-1]...)
	return append(out, m.cat.N("tui.more", len(rows)-(n-1)))
}

// barGlyphs is the progress bar in two halves, so each can carry its own
// colour: the done part with a half-cell cap, then the track.
func barGlyphs(frac float64, width int) (filled, empty string) {
	if width <= 0 {
		return "", ""
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	cells := int(frac*float64(width) + 0.5)
	switch {
	case cells <= 0:
		return "", strings.Repeat("─", width)
	case cells >= width:
		return strings.Repeat("━", width), ""
	default:
		return strings.Repeat("━", cells-1) + "╸", strings.Repeat("─", width-cells)
	}
}

// sparkLevels are the eight block heights a sparkline is drawn from.
var sparkLevels = []rune("▁▂▃▄▅▆▇█")

// spark renders the trailing samples as a block sparkline scaled to peak. A
// non-zero sample never draws as the empty level: a trickle of traffic and none
// at all must not look the same.
func spark(samples []int64, peak int64, width int) string {
	if width <= 0 {
		return ""
	}
	if len(samples) > width {
		samples = samples[len(samples)-width:]
	}
	var b strings.Builder
	for i := 0; i < width-len(samples); i++ {
		b.WriteByte(' ')
	}
	for _, s := range samples {
		lvl := 0
		if peak > 0 && s > 0 {
			lvl = int(float64(s) / float64(peak) * float64(len(sparkLevels)-1))
			if lvl >= len(sparkLevels) {
				lvl = len(sparkLevels) - 1
			}
			if lvl == 0 {
				lvl = 1
			}
		}
		b.WriteRune(sparkLevels[lvl])
	}
	return b.String()
}

// ring is a fixed-size ring of speed samples, oldest first on read.
type ring struct {
	buf  []int64
	head int
	n    int
}

func newRing(size int) *ring { return &ring{buf: make([]int64, size)} }

func (r *ring) push(v int64) {
	if r == nil || len(r.buf) == 0 {
		return
	}
	r.buf[r.head] = v
	r.head = (r.head + 1) % len(r.buf)
	if r.n < len(r.buf) {
		r.n++
	}
}

func (r *ring) slice() []int64 {
	if r == nil || len(r.buf) == 0 {
		return nil
	}
	out := make([]int64, 0, r.n)
	start := (r.head - r.n + len(r.buf)) % len(r.buf)
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(start+i)%len(r.buf)])
	}
	return out
}

func (r *ring) max() int64 {
	var m int64
	for _, v := range r.slice() {
		if v > m {
			m = v
		}
	}
	return m
}
