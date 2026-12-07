// Package present is the representation boundary the plan requires (§5.12):
// every external string — a server name, a core log line, a browser label, an
// error — passes through here before it reaches a terminal. It turns untrusted
// bytes into plain, printable text and nothing else: no escape, no CSI/OSC/DCS/
// APC/PM/SOS sequence, no C0 or C1 control, no DEL, no bidi override. Sanitising
// a finished frame instead would strip the program's own cursor moves and
// styles, so the boundary sits on the data, before styling and layout.
//
// It is deliberately free of any terminal-UI dependency, so the CLI can fold a
// core's log line without pulling in the whole interface.
package present

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// maxUnfinished bounds an escape or rune carried across stream chunks. A
// sequence that never terminates cannot grow the buffer without limit; past
// this it is abandoned.
const maxUnfinished = 256

// scan folds src into dst as plain text and returns the index of the first
// trailing byte that begins an escape or a rune too short to decide yet. When
// final is true the whole of src is consumed: an unfinished escape is dropped
// and an unfinished rune becomes the replacement character. When final is
// false the caller carries src[return:] to prepend to the next chunk.
func scan(dst *strings.Builder, src []byte, allowLF, final bool) int {
	i := 0
	for i < len(src) {
		b := src[i]
		switch {
		case b == 0x1b: // ESC: the introducer of every sequence we strip
			end, complete := skipEscape(src, i)
			if !complete && !final {
				return i
			}
			i = end
		case b == '\n':
			if allowLF {
				dst.WriteByte('\n')
			}
			i++
		case b == '\r':
			i++ // drop; a CRLF becomes the LF handled above
		case b == '\t':
			dst.WriteByte(' ') // a tab is one space, never a cursor jump
			i++
		case b < 0x20 || b == 0x7f:
			i++ // other C0 controls and DEL
		case b < 0x80:
			dst.WriteByte(b)
			i++
		default: // a UTF-8 lead byte, or an invalid one
			if !final && !utf8.FullRune(src[i:]) {
				return i // an incomplete trailing rune, carried
			}
			r, size := utf8.DecodeRune(src[i:])
			if r == utf8.RuneError && size == 1 {
				dst.WriteRune(utf8.RuneError)
				i++
				continue
			}
			if !dropRune(r) {
				dst.WriteRune(r)
			}
			i += size
		}
	}
	return len(src)
}

// skipEscape reads an escape sequence starting at src[at] (which is ESC) and
// returns the index just past it and whether it was complete within src. An
// incomplete sequence returns len(src) so a final scan drops it whole.
func skipEscape(src []byte, at int) (end int, complete bool) {
	if at+1 >= len(src) {
		return len(src), false // a lone trailing ESC
	}
	switch src[at+1] {
	case '[': // CSI: params/intermediates then one final byte
		j := at + 2
		for j < len(src) && src[j] >= 0x20 && src[j] <= 0x3f {
			j++
		}
		if j >= len(src) {
			return len(src), false
		}
		if src[j] >= 0x40 && src[j] <= 0x7e {
			return j + 1, true
		}
		// A byte outside the CSI grammar aborts it; re-read that byte.
		return j, true
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: a string until ST
		osc := src[at+1] == ']'
		j := at + 2
		for j < len(src) {
			if osc && src[j] == 0x07 { // BEL ends an OSC
				return j + 1, true
			}
			if src[j] == 0x1b { // ESC \ (ST) ends any of them
				if j+1 >= len(src) {
					return len(src), false
				}
				if src[j+1] == '\\' {
					return j + 2, true
				}
			}
			j++
		}
		return len(src), false
	default: // a two-byte escape, e.g. ESC c
		return at + 2, true
	}
}

// dropRune reports whether a decoded rune must not reach the terminal: a C1
// control (valid UTF-8 can carry one) or a bidirectional override, which can
// reorder text to disguise it.
func dropRune(r rune) bool {
	switch {
	case r >= 0x80 && r <= 0x9f: // C1 controls
		return true
	case r == 0x200e || r == 0x200f || r == 0x061c: // LRM, RLM, ALM
		return true
	case r >= 0x202a && r <= 0x202e: // LRE, RLE, PDF, LRO, RLO
		return true
	case r >= 0x2066 && r <= 0x2069: // LRI, RLI, FSI, PDI
		return true
	}
	return false
}

// isEmojiStart reports whether r begins a pictographic emoji (or a flag's
// regional indicator) — a grapheme whose drawn width terminals disagree on. It
// spares arrows (U+2190–U+21FF, e.g. ⇄), dashes and other text symbols, which
// are one column everywhere. It is not for stripping — noctis keeps emoji, which
// carry meaning — but for reserving a little extra room so a terminal that draws
// them wide does not push a row past its column.
func isEmojiStart(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF: // supplementary symbols & pictographs (🎮), skin tones
		return true
	case r >= 0x1F1E6 && r <= 0x1F1FF: // regional indicators (flag halves)
		return true
	case r >= 0x2600 && r <= 0x27BF: // miscellaneous symbols and dingbats (⚡ ✅)
		return true
	case r >= 0x2B00 && r <= 0x2BFF: // stars and block emoji (⭐ ⬇ ⬛)
		return true
	}
	return false
}

// stableEmoji rewrites an emoji cluster into the form whose drawn width matches
// its measured one. Two rewrites, both found by asking a terminal what it draws
// (CSI 6n) rather than trusting a table:
//
//   - the zero-width joiner goes, and
//   - so does U+FE0F.
//
// The first is charmbracelet/bubbletea#1646. A composed sequence — 🏴\u200d☠\ufe0f,
// say — is one grapheme two columns wide by every width table, but a terminal
// without the composed glyph draws its parts one after another: asked, one
// answered five. Every cell after it on the row then sits where the layout did
// not put it. Unjoined, the parts are what noctis measures and what the terminal
// draws — the same terminal answers four, as the tables do.
//
// The second rule is broader than it first looks. ⭐️ is the obvious half: ⭐ is
// two columns on its own, the selector asks for nothing new, and a terminal that
// gives it a column of its own spends three where every table says two. But the
// selector is worth dropping even where it does carry the presentation (⬇️, ☠️),
// because a two-codepoint cluster is the shape terminals get wrong: one draws
// every one of them a column short of what it counts, so ⬇️ measured two and
// painted one. Reduced to its base the cluster is a single codepoint, which the
// same terminal draws at the width it reports. The picture is unchanged either
// way — the selector chooses a presentation, not a glyph.
//
// Only emoji clusters are rewritten. ZWJ joins letters in Indic and Arabic
// scripts, where dropping it would change the text.
func stableEmoji(s string) string {
	if !strings.Contains(s, "\u200d") && !strings.Contains(s, "\ufe0f") {
		return s
	}
	// Two passes, in this order: unjoining splits a composed sequence into the
	// clusters the terminal will actually draw, and only then can each be asked
	// whether its own base already carries emoji presentation. Judging the
	// composed cluster by its first rune would strip the selector off a part that
	// needs one — 🏴\u200d☠\ufe0f would lose the selector that makes ☠\ufe0f two
	// columns.
	return dropVariationSelector(splitEmojiZWJ(s))
}

// splitEmojiZWJ removes the joiners inside emoji clusters, leaving other scripts
// alone.
func splitEmojiZWJ(s string) string {
	if !strings.Contains(s, "\u200d") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		c, rs := g.Str(), g.Runes()
		if len(rs) > 0 && isEmojiStart(rs[0]) {
			c = strings.ReplaceAll(c, "\u200d", "")
		}
		b.WriteString(c)
	}
	return b.String()
}

// dropVariationSelector removes the emoji variation selector from emoji
// clusters, leaving it where it is not decoration but script (it appears in
// Mongolian and in some CJK sequences, which isEmojiStart excludes).
func dropVariationSelector(s string) string {
	if !strings.Contains(s, "\ufe0f") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		c, rs := g.Str(), g.Runes()
		if len(rs) > 0 && isEmojiStart(rs[0]) {
			c = strings.ReplaceAll(c, "\ufe0f", "")
		}
		b.WriteString(c)
	}
	return b.String()
}

// EmojiSlack is the extra columns to leave for the emoji in s: terminals draw
// pictographic emoji and flags wider than their reported two cells, so a name
// column that reserves this much cannot be overshot into the next column. It is
// zero for plain text.
func EmojiSlack(s string) int {
	if !anyHighRune(s) {
		return 0
	}
	n := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		if rs := g.Runes(); len(rs) > 0 && isEmojiStart(rs[0]) {
			n++
		}
	}
	return n
}

// anyHighRune reports whether s has a byte that could begin an emoji (all live
// at U+2600 and above, whose UTF-8 starts at 0xE2), a cheap skip for ASCII.
func anyHighRune(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0xE2 {
			return true
		}
	}
	return false
}

// Line turns one line of untrusted text into plain single-line text. Every
// escape and control is removed, tabs become spaces, CR and LF are dropped. It
// keeps printable content as-is — emoji included, which carry meaning in
// subscription names.
func Line(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	scan(&b, []byte(s), false, true)
	return stableEmoji(b.String())
}

// Block sanitises multi-line text, keeping LF between lines. It returns at most
// maxLines lines (0 means no limit) and how many were dropped, so a caller can
// show "+N more".
func Block(s string, maxLines int) (text string, dropped int) {
	var b strings.Builder
	b.Grow(len(s))
	scan(&b, []byte(s), true, true)
	out := stableEmoji(b.String())
	if maxLines <= 0 {
		return out, 0
	}
	lines := strings.Split(out, "\n")
	if len(lines) <= maxLines {
		return out, 0
	}
	return strings.Join(lines[:maxLines], "\n"), len(lines) - maxLines
}

// LogLine sanitises one log line and caps it at maxBytes of input (0 means no
// cap), reporting whether it was cut. The cut is on a rune boundary, before
// sanitising, so a truncated escape cannot slip through.
func LogLine(s string, maxBytes int) (text string, truncated bool) {
	if maxBytes > 0 && len(s) > maxBytes {
		s = cutBytes(s, maxBytes)
		truncated = true
	}
	return Line(s), truncated
}

// cutBytes returns the longest prefix of s that is at most n bytes and ends on
// a rune boundary. The caller only invokes it when n < len(s).
func cutBytes(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Stream folds a byte stream that arrives in chunks, carrying an unfinished
// escape or rune across a chunk boundary and bounding how far it may grow.
type Stream struct {
	carry   []byte
	allowLF bool
}

// NewStream is a single-line stream: LF is dropped, as for a name or a status.
func NewStream() *Stream { return &Stream{} }

// NewLogStream keeps LF, for a multi-line log region.
func NewLogStream() *Stream { return &Stream{allowLF: true} }

// Write folds a chunk and returns the text ready to show. Bytes that begin an
// unfinished escape or rune are held for the next call.
func (s *Stream) Write(chunk []byte) string {
	data := chunk
	if len(s.carry) > 0 {
		data = append(s.carry, chunk...)
	}
	var b strings.Builder
	b.Grow(len(data))
	start := scan(&b, data, s.allowLF, false)
	tail := data[start:]
	if len(tail) > maxUnfinished {
		tail = nil // a sequence that will not end: abandon it
	}
	s.carry = append([]byte(nil), tail...)
	return b.String()
}

// Flush finalises whatever is carried at end of stream.
func (s *Stream) Flush() string {
	if len(s.carry) == 0 {
		return ""
	}
	var b strings.Builder
	scan(&b, s.carry, s.allowLF, true)
	s.carry = nil
	return b.String()
}
