package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Commands are single letters, and a reader whose keyboard is in another layout
// presses the same key and sends another letter: `a` arrives as `ф`. Without this
// the interface looks dead to anyone who has just typed a message in Russian or
// Persian, and says nothing about why.
//
// The letter is therefore read by where it is on the keyboard. A terminal can say
// that itself (BaseCode, from the Windows console and the Kitty protocol); most
// do not, so the common layouts are tabled here. It applies to commands only —
// in a text field a letter is a letter.

// latinRow is the US layout, the keys the tables below are written against: the
// three letter rows, then the same with shift.
const latinRow = "qwertyuiop[]asdfghjkl;'zxcvbnm,./" + "QWERTYUIOP{}ASDFGHJKL:\"ZXCVBNM<>?"

// keyRows are the layouts, each the letters in the order of latinRow. A key that
// has no letter of its own on a layout is a space.
var keyRows = []string{
	// Russian.
	"йцукенгшщзхъфывапролджэячсмитьбю." + "ЙЦУКЕНГШЩЗХЪФЫВАПРОЛДЖЭЯЧСМИТЬБЮ,",
	// Ukrainian and Belarusian differ from Russian in a few places; only those
	// are written out.
	"           ї і        є          " + "           Ї І        Є          ",
	"        ў                        " + "        Ў                        ",
	// Persian. The shifted rows carry marks and ligatures that vary by system,
	// so only the letters are taken.
	"ضصثقفغعهخحجچشسیبلاتنمکگظطزرذدپو  " + "                                 ",
	// Arabic, where it differs from Persian.
	"ضصثقفغعهخحجدشسيبلاتنمكطئءؤر ىةوزظ" + "                                 ",
	// Hebrew.
	"  קראטוןםפ  שדגכעיחלךף זסבהנמצתץ " + "                                 ",
	// Greek.
	" ςερτυθιοπ  ασδφγηξκλ  ζχψωβνμ   " + "  ΕΡΤΥΘΙΟΠ  ΑΣΔΦΓΗΞΚΛ  ΖΧΨΩΒΝΜ   ",
}

// latinKeys is the tables folded into one lookup. An earlier layout wins where
// two disagree about a letter. They do in a handful of places — Ukrainian and
// Belarusian over `і`, Persian and Arabic along the edge of the bottom row — and
// there the later layout's key reads as its neighbour's; every key a command
// uses is still reachable on each of them.
var latinKeys = func() map[rune]rune {
	latin := []rune(latinRow)
	out := map[rune]rune{}
	for _, row := range keyRows {
		for i, r := range []rune(row) {
			if r == ' ' || i >= len(latin) {
				continue
			}
			if _, taken := out[r]; !taken && !strings.ContainsRune(latinRow, r) {
				out[r] = latin[i]
			}
		}
	}
	// The Persian and Arabic digits, and their question mark.
	for i := rune(0); i <= 9; i++ {
		out['۰'+i], out['٠'+i] = '0'+i, '0'+i
	}
	out['؟'] = '?'
	// The slash and the question mark sit on the Russian layout's full stop and
	// comma. Neither is a command anywhere, so reading them this way costs the
	// Latin layout nothing.
	out['.'], out[','] = '/', '?'
	return out
}()

// asCommand is the key as a command reads it: by its place on the keyboard when
// what it typed is not a Latin letter. Anything already Latin, and anything with
// ctrl or alt held, is returned as it came.
func asCommand(k tea.KeyPressMsg) tea.KeyPressMsg {
	const held = tea.ModCtrl | tea.ModAlt | tea.ModMeta | tea.ModSuper | tea.ModHyper
	rs := []rune(k.Text)
	if len(rs) != 1 || k.Mod&held != 0 {
		return k
	}
	to, ok := latinKeys[rs[0]]
	if !ok && rs[0] > 0x7f && k.BaseCode > 0x20 && k.BaseCode < 0x7f {
		to, ok = k.BaseCode, true
		if k.Mod&tea.ModShift != 0 {
			to = []rune(strings.ToUpper(string(to)))[0]
		}
	}
	if !ok {
		return k
	}
	return tea.KeyPressMsg{Code: to, Text: string(to)}
}
