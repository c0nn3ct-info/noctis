package present

import "testing"

func ttyEnv() CapEnv { return CapEnv{Term: "xterm-256color", IsTTY: true} }

func TestResolvePlainPaths(t *testing.T) {
	for _, env := range []CapEnv{
		{Term: "dumb", IsTTY: true},
		{Term: "xterm", IsTTY: false},
	} {
		p := Resolve(env, CapConfig{}, CapFlags{})
		if !p.Plain || p.Color != ColorNone || p.Glyphs != GlyphASCII || p.Mouse || p.Motion {
			t.Errorf("env %+v did not force plain: %+v", env, p)
		}
	}
	// The --plain flag forces it on a capable terminal too.
	p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Plain: true})
	if !p.Plain || p.Color != ColorNone {
		t.Errorf("plain flag: %+v", p)
	}
}

func TestResolveNoColorFixedException(t *testing.T) {
	// Any non-empty NO_COLOR disables colour, even with an explicit flag and
	// CLICOLOR_FORCE set.
	for _, v := range []string{"1", "0", "anything"} {
		env := ttyEnv()
		env.NoColor, env.NoColorSet, env.ClicolorForce = v, true, "1"
		p := Resolve(env, CapConfig{}, CapFlags{Color: "truecolor"})
		if p.Color != ColorNone || p.ColorSource != "no-color" {
			t.Errorf("NO_COLOR=%q did not disable colour: %+v", v, p)
		}
	}
	// An empty NO_COLOR does not disable.
	env := ttyEnv()
	env.NoColor, env.NoColorSet = "", true
	if p := Resolve(env, CapConfig{}, CapFlags{Color: "truecolor"}); p.Color != ColorTrue {
		t.Errorf("empty NO_COLOR disabled colour: %+v", p)
	}
}

func TestResolveColorFlagAndAuto(t *testing.T) {
	cases := map[string]ColorLevel{"never": ColorNone, "16": Color16, "256": Color256, "truecolor": ColorTrue}
	for flag, want := range cases {
		if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Color: flag}); p.Color != want {
			t.Errorf("--color %s = %v, want %v", flag, p.Color, want)
		}
	}
	// auto reads the environment.
	if p := Resolve(CapEnv{Term: "xterm-256color", IsTTY: true}, CapConfig{}, CapFlags{Color: "auto"}); p.Color != Color256 {
		t.Errorf("256color env = %v", p.Color)
	}
	if p := Resolve(CapEnv{Term: "xterm", Colorterm: "truecolor", IsTTY: true}, CapConfig{}, CapFlags{}); p.Color != ColorTrue {
		t.Errorf("truecolor env = %v", p.Color)
	}
	if p := Resolve(CapEnv{Term: "xterm", IsTTY: true}, CapConfig{}, CapFlags{}); p.Color != Color16 {
		t.Errorf("plain xterm = %v", p.Color)
	}
}

func TestResolveColorConfig(t *testing.T) {
	if p := Resolve(ttyEnv(), CapConfig{Color: "never"}, CapFlags{}); p.Color != ColorNone || p.ColorSource != "config" {
		t.Errorf("config never: %+v", p)
	}
	// always forces at least 16 even on a bare terminal.
	if p := Resolve(CapEnv{Term: "vt100", IsTTY: true}, CapConfig{Color: "always"}, CapFlags{}); p.Color != Color16 {
		t.Errorf("config always: %+v", p)
	}
	// always with a terminal that advertises no colour still gets 16.
	if p := Resolve(CapEnv{Term: "", IsTTY: true}, CapConfig{Color: "always"}, CapFlags{}); p.Color != Color16 {
		t.Errorf("config always on a blank TERM: %+v", p)
	}
}

func TestResolveGlyphs(t *testing.T) {
	if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Glyphs: "ascii"}); p.Glyphs != GlyphASCII {
		t.Errorf("flag ascii: %v", p.Glyphs)
	}
	if p := Resolve(ttyEnv(), CapConfig{Glyphs: "ascii"}, CapFlags{}); p.Glyphs != GlyphASCII {
		t.Errorf("config ascii: %v", p.Glyphs)
	}
	if p := Resolve(ttyEnv(), CapConfig{Glyphs: "ascii"}, CapFlags{Glyphs: "unicode"}); p.Glyphs != GlyphUnicode {
		t.Errorf("flag overrides config: %v", p.Glyphs)
	}
}

func TestResolveTheme(t *testing.T) {
	if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{}); p.Theme != "dark" || p.ThemeSource != "default" {
		t.Errorf("default theme: %+v", p)
	}
	if p := Resolve(ttyEnv(), CapConfig{Theme: "light"}, CapFlags{}); p.Theme != "light" || p.ThemeSource != "config" {
		t.Errorf("config theme: %+v", p)
	}
	if p := Resolve(ttyEnv(), CapConfig{Theme: "light"}, CapFlags{Theme: "high-contrast"}); p.Theme != "high-contrast" || p.ThemeSource != "flag" {
		t.Errorf("flag theme: %+v", p)
	}
}

func TestResolveMouseMotion(t *testing.T) {
	if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Mouse: "on"}); !p.Mouse {
		t.Error("mouse on")
	}
	if p := Resolve(ttyEnv(), CapConfig{Mouse: true}, CapFlags{Mouse: "off"}); p.Mouse {
		t.Error("mouse off overrides config")
	}
	if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Mouse: "auto"}); !p.Mouse {
		t.Error("mouse auto on a tty")
	}
	if p := Resolve(ttyEnv(), CapConfig{Mouse: true}, CapFlags{}); !p.Mouse {
		t.Error("mouse from config")
	}
	if p := Resolve(ttyEnv(), CapConfig{Motion: true}, CapFlags{Motion: "off"}); p.Motion {
		t.Error("motion off")
	}
	if p := Resolve(ttyEnv(), CapConfig{}, CapFlags{Motion: "on"}); !p.Motion {
		t.Error("motion on")
	}
}

func TestColorLevelString(t *testing.T) {
	cases := map[ColorLevel]string{ColorNone: "none", Color16: "16", Color256: "256", ColorTrue: "truecolor"}
	for c, want := range cases {
		if c.String() != want {
			t.Errorf("%d = %q, want %q", c, c.String(), want)
		}
	}
	if GlyphASCII.String() != "ascii" || GlyphUnicode.String() != "unicode" {
		t.Error("glyph strings")
	}
}
