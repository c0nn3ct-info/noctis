package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"noctis/internal/present"
)

// theme maps the semantic tokens of §5.10 to lipgloss styles for the resolved
// profile. Colour only reinforces: the caret, the brackets and the text carry
// the meaning, so when colour is off — a plain profile, a no-colour terminal, a
// non-empty NO_COLOR — every style is the identity and the output is byte-for-
// byte the plain frame. Depth (16/256/truecolor) is downsampled by the program
// to the terminal at render time; here the intent is expressed in ANSI colours.
type theme struct {
	title     lipgloss.Style
	rule      lipgloss.Style
	muted     lipgloss.Style
	selection lipgloss.Style
	// ok and bad tint the one-shot flash by outcome. Colour only reinforces —
	// the words say which it is — so with colour off both are the identity.
	ok  lipgloss.Style
	bad lipgloss.Style
}

func ansi(n string) color.Color { return lipgloss.Color(n) }

// palette holds the design's colour roles — the Tokyo Night scheme aria2t uses,
// hex verbatim from its spec. The rich renderer (§ visual) draws with these; the
// flat path keeps the portable ANSI theme above.
type palette struct {
	accent    string // brand, selected markers, keys
	bg        string // badge foreground (text over the accent fill)
	fg        string // primary text
	fgBright  string // emphasised text, selected row
	fgDim     string // secondary text, labels, chips
	fgFaint   string // separators, empty track
	border    string // panel border
	borderDim string // inner rules
	sel       string // selected row background
	green     string
	red       string
	yellow    string
	cyan      string // download speed
	magenta   string // upload speed
	// The status colours as drawn on the selected row. The night scheme's read
	// there as they are; the day scheme's lose too much contrast against the
	// darker fill (3.8 to 4.4 to one) and are taken darker still.
	greenSel, redSel, yellowSel string
}

var tokyoNight = palette{
	accent: "#7aa2f7", bg: "#16161e", fg: "#c0caf5", fgBright: "#e6e9f2",
	fgDim: "#a9b1d6", fgFaint: "#7f849c", border: "#3b4261", borderDim: "#24283b",
	sel: "#2a2f45", green: "#9ece6a", red: "#f7768e", yellow: "#e0af68",
	cyan: "#7dcfee", magenta: "#bb9af7",
	greenSel: "#9ece6a", redSel: "#f7768e", yellowSel: "#e0af68",
}

var tokyoNightDay = palette{
	accent: "#1f5fbf", bg: "#e1e2e7", fg: "#343b58", fgBright: "#1a1f39",
	fgDim: "#4c536f", fgFaint: "#59617f", border: "#a8aecb", borderDim: "#c4c8da",
	sel: "#c4c8da", green: "#3f6423", red: "#b4234f", yellow: "#6f5128",
	cyan: "#005f7a", magenta: "#7137ad",
	greenSel: "#345420", redSel: "#9a1a40", yellowSel: "#5f4420",
}

// paletteFor maps a theme name to its palette; light is the day scheme, every
// other rich theme the night one.
func paletteFor(theme string) palette {
	if theme == "light" {
		return tokyoNightDay
	}
	return tokyoNight
}

// richStyles is the prebuilt style set for the rich renderer.
type richStyles struct {
	p        palette
	brand    lipgloss.Style // "noctis" wordmark
	title    lipgloss.Style // bright, bold
	text     lipgloss.Style
	dim      lipgloss.Style
	faint    lipgloss.Style
	key      lipgloss.Style // keybar key
	caret    lipgloss.Style // selected-row marker
	badge    lipgloss.Style // active tab / pill
	tabIdle  lipgloss.Style // idle tab chip
	panel    lipgloss.Style // rounded bordered panel
	divider  lipgloss.Style // inner vertical rule
	rowSel   lipgloss.Style // selected row background
	modal    lipgloss.Style // overlay window
	modalBad lipgloss.Style // overlay window for a consequential choice
	btnGreen lipgloss.Style // footer button: the safe or expected choice
	btnRed   lipgloss.Style // footer button: the consequential one
	btnQuiet lipgloss.Style // a button that does not ask to be pressed
	inputHot lipgloss.Style // focused field border
	green    lipgloss.Style
	red      lipgloss.Style
	yellow   lipgloss.Style
	cyan     lipgloss.Style
	magenta  lipgloss.Style
}

// newRichStyles builds the rich style set for a palette.
func newRichStyles(p palette) richStyles {
	col := func(h string) color.Color { return lipgloss.Color(h) }
	border := lipgloss.RoundedBorder()
	return richStyles{
		p:        p,
		brand:    lipgloss.NewStyle().Foreground(col(p.accent)).Bold(true),
		title:    lipgloss.NewStyle().Foreground(col(p.fgBright)).Bold(true),
		text:     lipgloss.NewStyle().Foreground(col(p.fg)),
		dim:      lipgloss.NewStyle().Foreground(col(p.fgDim)),
		faint:    lipgloss.NewStyle().Foreground(col(p.fgFaint)),
		key:      lipgloss.NewStyle().Foreground(col(p.accent)).Bold(true),
		caret:    lipgloss.NewStyle().Foreground(col(p.accent)).Bold(true),
		badge:    lipgloss.NewStyle().Background(col(p.accent)).Foreground(col(p.bg)).Bold(true),
		tabIdle:  lipgloss.NewStyle().Foreground(col(p.fgDim)),
		panel:    lipgloss.NewStyle().Border(border).BorderForeground(col(p.border)).Padding(0, 1),
		divider:  lipgloss.NewStyle().Foreground(col(p.border)),
		rowSel:   lipgloss.NewStyle().Background(col(p.sel)),
		modal:    lipgloss.NewStyle().Border(border).BorderForeground(col(p.accent)).Padding(1, 2),
		modalBad: lipgloss.NewStyle().Border(border).BorderForeground(col(p.red)).Padding(1, 2),
		// Filled buttons carry a background where the modal deliberately does
		// not: each is one short span that resets before its neighbour, so it
		// cannot band the way a multi-span card would.
		btnGreen: lipgloss.NewStyle().Background(col(p.green)).Foreground(col(p.bg)).Bold(true).Padding(0, 2),
		btnRed:   lipgloss.NewStyle().Background(col(p.red)).Foreground(col(p.bg)).Bold(true).Padding(0, 2),
		btnQuiet: lipgloss.NewStyle().Background(col(p.sel)).Foreground(col(p.fgBright)).Bold(true).Padding(0, 2),
		inputHot: lipgloss.NewStyle().Foreground(col(p.fg)),
		green:    lipgloss.NewStyle().Foreground(col(p.green)),
		red:      lipgloss.NewStyle().Foreground(col(p.red)),
		yellow:   lipgloss.NewStyle().Foreground(col(p.yellow)),
		cyan:     lipgloss.NewStyle().Foreground(col(p.cyan)),
		magenta:  lipgloss.NewStyle().Foreground(col(p.magenta)),
	}
}

// newTheme builds the styles for a profile.
func newTheme(p present.Profile) theme {
	plain := lipgloss.NewStyle()
	if p.Plain || p.Color == present.ColorNone {
		return theme{title: plain, rule: plain, muted: plain, selection: plain, ok: plain, bad: plain}
	}
	ok := lipgloss.NewStyle().Foreground(ansi("2"))
	bad := lipgloss.NewStyle().Foreground(ansi("1"))
	// A reversed cursor row reads in every palette and in mono, so it is the
	// selection everywhere; the rest varies by theme.
	sel := lipgloss.NewStyle().Reverse(true)
	switch p.Theme {
	case "mono":
		return theme{
			title:     lipgloss.NewStyle().Bold(true),
			rule:      plain,
			muted:     plain,
			selection: sel,
			// mono has no colour to spend: the flash reads as text.
			ok:  lipgloss.NewStyle().Bold(true),
			bad: lipgloss.NewStyle().Bold(true),
		}
	case "high-contrast":
		return theme{
			title:     lipgloss.NewStyle().Foreground(ansi("15")).Bold(true),
			rule:      lipgloss.NewStyle().Foreground(ansi("15")),
			muted:     lipgloss.NewStyle().Foreground(ansi("15")),
			selection: sel,
			// high-contrast keeps its own verified pairs rather than borrowing
			// 16-colour red and green, whose contrast it cannot vouch for; the
			// flash's words say which outcome it is.
			ok:  lipgloss.NewStyle().Foreground(ansi("15")).Bold(true),
			bad: lipgloss.NewStyle().Foreground(ansi("15")).Bold(true),
		}
	case "light":
		return theme{
			title:     lipgloss.NewStyle().Foreground(ansi("4")).Bold(true),
			rule:      lipgloss.NewStyle().Foreground(ansi("8")),
			muted:     lipgloss.NewStyle().Foreground(ansi("8")),
			selection: sel,
			ok:        ok,
			bad:       bad,
		}
	default: // dark
		return theme{
			title:     lipgloss.NewStyle().Foreground(ansi("6")).Bold(true),
			rule:      lipgloss.NewStyle().Foreground(ansi("8")),
			muted:     lipgloss.NewStyle().Foreground(ansi("8")),
			selection: sel,
			ok:        ok,
			bad:       bad,
		}
	}
}
