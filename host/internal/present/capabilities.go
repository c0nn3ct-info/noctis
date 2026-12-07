package present

import "strings"

// The effective presentation profile: how much colour, which glyphs, which
// theme, whether the mouse and motion are on, and whether output must be plain.
// It is computed once from four ordered inputs — built-in defaults, the user's
// config, the supported environment, then an explicit flag — with two fixed
// exceptions that no flag can lift: plain and non-TTY output carry no terminal
// controls, and a non-empty NO_COLOR always turns colour off (§5.10).
//
// It is pure: a terminal background probe refines the theme at runtime, but the
// decision here does not block on it.

// ColorLevel is how much colour the output may use.
type ColorLevel int

const (
	ColorNone ColorLevel = iota // monochrome
	Color16
	Color256
	ColorTrue // truecolor / 24-bit
)

func (c ColorLevel) String() string {
	switch c {
	case Color16:
		return "16"
	case Color256:
		return "256"
	case ColorTrue:
		return "truecolor"
	}
	return "none"
}

// GlyphMode is whether decorative Unicode may be used.
type GlyphMode int

const (
	GlyphUnicode GlyphMode = iota
	GlyphASCII
)

func (g GlyphMode) String() string {
	if g == GlyphASCII {
		return "ascii"
	}
	return "unicode"
}

// CapEnv is the part of the environment that decides capabilities.
type CapEnv struct {
	NoColor       string // raw NO_COLOR
	NoColorSet    bool
	ClicolorForce string
	Term          string
	Colorterm     string
	IsTTY         bool // stdout is a terminal
}

// CapFlags are the explicit choices, empty meaning "not given".
type CapFlags struct {
	Color  string // auto|never|16|256|truecolor
	Glyphs string // auto|unicode|ascii
	Theme  string // auto|dark|light|high-contrast
	Mouse  string // auto|on|off
	Motion string // on|off
	Plain  bool
}

// CapConfig is the durable preferences that bear on presentation.
type CapConfig struct {
	Color  string // auto|always|never
	Glyphs string // unicode|ascii
	Theme  string // auto|dark|light|mono|high-contrast
	Mouse  bool
	Motion bool
}

// Profile is the resolved decision, with the source of each field so `doctor`
// can say why a value is what it is.
type Profile struct {
	Plain  bool
	Color  ColorLevel
	Glyphs GlyphMode
	Theme  string
	Mouse  bool
	Motion bool

	ColorSource string // default|config|env|flag|no-color|plain
	ThemeSource string
}

// Resolve computes the profile. Precedence is defaults → config → environment →
// flag, with the two fixed exceptions applied last so nothing overrides them.
func Resolve(env CapEnv, cfg CapConfig, flags CapFlags) Profile {
	p := Profile{Theme: "dark", Motion: true, ThemeSource: "default", ColorSource: "default"}

	// Plain: an explicit flag, a dumb terminal, or output that is not a
	// terminal at all. Plain is line output with no controls.
	plain := flags.Plain || env.Term == "dumb" || !env.IsTTY

	// Colour, from the ordered inputs.
	p.Color, p.ColorSource = resolveColor(env, cfg, flags)

	// Glyphs.
	p.Glyphs = resolveGlyphs(cfg, flags, plain)

	// Theme.
	p.Theme, p.ThemeSource = resolveTheme(cfg, flags)

	// Mouse and motion.
	p.Mouse = resolveMouse(env, cfg, flags, plain)
	p.Motion = resolveMotion(cfg, flags, plain)

	if plain {
		p.Plain = true
		p.Color = ColorNone
		p.ColorSource = "plain"
		p.Glyphs = GlyphASCII
		p.Mouse = false
		p.Motion = false
	}
	return p
}

func resolveColor(env CapEnv, cfg CapConfig, flags CapFlags) (ColorLevel, string) {
	// Fixed exception: a non-empty NO_COLOR turns colour off, whatever a flag
	// or CLICOLOR_FORCE says. An empty NO_COLOR does not.
	if env.NoColorSet && env.NoColor != "" {
		return ColorNone, "no-color"
	}
	// Explicit flag.
	switch flags.Color {
	case "never":
		return ColorNone, "flag"
	case "16":
		return Color16, "flag"
	case "256":
		return Color256, "flag"
	case "truecolor":
		return ColorTrue, "flag"
	case "auto":
		return detectColor(env), "env"
	}
	// Config.
	switch cfg.Color {
	case "never":
		return ColorNone, "config"
	case "always":
		return detectColorForced(env), "config"
	}
	// Environment.
	return detectColor(env), "env"
}

// detectColor reads the terminal's advertised colour depth.
func detectColor(env CapEnv) ColorLevel {
	if strings.Contains(strings.ToLower(env.Colorterm), "truecolor") || strings.Contains(strings.ToLower(env.Colorterm), "24bit") {
		return ColorTrue
	}
	if strings.Contains(env.Term, "256color") {
		return Color256
	}
	if env.Term == "" || env.Term == "dumb" {
		return ColorNone
	}
	return Color16
}

// detectColorForced is detectColor but never returns none, for `color: always`.
func detectColorForced(env CapEnv) ColorLevel {
	if c := detectColor(env); c != ColorNone {
		return c
	}
	return Color16
}

func resolveGlyphs(cfg CapConfig, flags CapFlags, plain bool) GlyphMode {
	if plain {
		return GlyphASCII
	}
	switch flags.Glyphs {
	case "ascii":
		return GlyphASCII
	case "unicode":
		return GlyphUnicode
	}
	if cfg.Glyphs == "ascii" {
		return GlyphASCII
	}
	return GlyphUnicode
}

// resolveTheme picks the theme. `auto` is a real answer, not a missing one: it
// asks the interface to read the terminal's background instead of assuming, so
// it is carried through as the resolved value (§5.10).
func resolveTheme(cfg CapConfig, flags CapFlags) (string, string) {
	switch flags.Theme {
	case "auto", "dark", "light", "high-contrast", "mono":
		return flags.Theme, "flag"
	}
	switch cfg.Theme {
	case "auto", "dark", "light", "high-contrast", "mono":
		return cfg.Theme, "config"
	}
	return "dark", "default"
}

func resolveMouse(env CapEnv, cfg CapConfig, flags CapFlags, plain bool) bool {
	if plain {
		return false
	}
	switch flags.Mouse {
	case "on":
		return true
	case "off":
		return false
	case "auto":
		return env.IsTTY
	}
	return cfg.Mouse
}

func resolveMotion(cfg CapConfig, flags CapFlags, plain bool) bool {
	if plain {
		return false
	}
	switch flags.Motion {
	case "on":
		return true
	case "off":
		return false
	}
	return cfg.Motion
}
