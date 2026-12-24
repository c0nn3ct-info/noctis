package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	xterm "github.com/charmbracelet/x/term"

	"noctis/internal/app"
	"noctis/internal/present"
	"noctis/internal/ui"
)

// runProgram runs a Bubble Tea program and hands back the model it ended on. A
// seam so tests drive the model without a terminal; the default needs a real
// one.
var runProgram = func(m tea.Model, hangup <-chan os.Signal) (tea.Model, error) {
	// The window's title is the shell's, or whatever set it before. A terminal
	// that keeps a stack of them gets it back at the end; one that does not is
	// left with none, and names the window itself again.
	fmt.Fprint(os.Stdout, pushTitle)
	defer fmt.Fprint(os.Stdout, popTitle)
	p := tea.NewProgram(m)
	go func() {
		if _, ok := <-hangup; ok {
			p.Send(ui.LeaveMsg{})
		}
	}()
	return p.Run()
}

// The terminal's title stack (XTWINOPS 22 and 23, the title alone).
const (
	pushTitle = "\x1b[22;2t"
	popTitle  = "\x1b[23;2t"
)

// tunReleased is what the last mode-3 session's end came to; a seam so a test
// can say without raising a capture.
var tunReleased = func(a *app.App) (bool, error) { return a.TUNReleased() }

// stdoutIsTTY reports whether output is a terminal. A seam for tests.
var stdoutIsTTY = func() bool { return xterm.IsTerminal(os.Stdout.Fd()) }

// noctis ui: open the terminal interface — the same app service the CLI drives,
// rendered as screens. Presentation flags (§5.10) resolve the same way the CLI
// output does; a non-terminal stdout falls back to a plain, non-interactive
// error rather than drawing controls into a pipe.
func runUI(e *env, fs *flag.FlagSet, args []string) error {
	color := fs.String("color", "", e.cat.T("cli.opt.uiColor"))
	glyphs := fs.String("glyphs", "", e.cat.T("cli.opt.uiGlyphs"))
	theme := fs.String("theme", "", e.cat.T("cli.opt.uiTheme"))
	mouse := fs.String("mouse", "", e.cat.T("cli.opt.uiMouse"))
	motion := fs.String("motion", "", e.cat.T("cli.opt.uiMotion"))
	plain := fs.Bool("plain", false, e.cat.T("cli.opt.uiPlain"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	if !stdoutIsTTY() {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.ui.needTTY"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	// --plain is not the interface drawn without colour; it is the linear
	// manager (§5.13), a different program over the same service. A terminal
	// that cannot hold a frame is not a terminal to draw a thinner frame on.
	if *plain {
		if !stdinIsTTY() {
			// Nothing here may wait for an answer nobody will give.
			return usageError{fmt.Errorf("%s", e.cat.T("cmd.ui.needStdin"))}
		}
		return runPlain(e, a)
	}
	// Heal a previous run's crash before drawing: put back a proxy a killed
	// owner left stranded, and kill a core orphaned the same way (§3.4). Both
	// act only on dead-owner sessions and only ever restore, so they are safe
	// to run unattended; the real-time guardian is the open gate.
	_, _ = a.Recover(context.Background(), "", false)
	_, _ = a.ReapStale(false)
	// Ask the terminal what a flag costs before anything measures one (§7).
	resolveFlagWidth()
	profile := resolveProfile(a, uiFlags{color: *color, glyphs: *glyphs, theme: *theme, mouse: *mouse, motion: *motion, plain: *plain})
	m := ui.New(e.cat, profile).WithService(appService{a}).WithClock(time.Now()).
		WithThemeFallback(themeFallback(os.Getenv("COLORFGBG"))).WithAutoLatency(true)
	tunOK, tunWhy := appService{a}.TUNSupported()
	if st, err := a.Store.Read(); err == nil {
		// WithTUN precedes WithMode so a default of mode 3 is honoured only where
		// TUN can run, and falls back to a listener where it cannot.
		m = m.WithTUN(tunOK, tunWhy).WithMode(st.Preferences.DefaultMode).WithRouting(string(st.Routing.Mode)).
			WithClipboard(st.Preferences.Clipboard).
			WithFirstConnection(st.Selection.SelectedServerID == "" && st.Preferences.DefaultMode == 0)
	}
	if subs, err := a.ListSubscriptions(); err == nil {
		m = m.WithSubscriptions(subs)
	}
	if servers, err := a.ListServers(); err == nil {
		m = m.WithServers(servers)
	}
	if profiles, err := a.ListProfiles(); err == nil {
		m = m.WithProfiles(profiles)
	}
	if cfg, err := a.EffectiveConfig(); err == nil {
		m = m.WithConfig(cfg)
	}
	if listing, err := a.Status(); err == nil && listing != nil {
		sessions := make([]ui.Session, 0, len(listing.Entries))
		for _, en := range listing.Entries {
			sessions = append(sessions, ui.Session{
				ID: en.Record.SessionID, Server: en.Record.Server, Surface: en.Record.Surface,
				Core: string(en.Record.Core.ID), Mode: en.Record.Mode,
				Lifecycle: en.Record.Lifecycle, Alive: en.Alive,
			})
		}
		m = m.WithSessions(sessions)
	}
	// Closing the terminal window is a way of leaving, and the likeliest to happen
	// with a session up. Unhandled it would kill this process and leave the core
	// running, with the system proxy pointed at it. The signal is held until the
	// session is down: a second one must not cut that short.
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	defer signal.Stop(hangup)
	final, err := runProgram(m, hangup)
	// The interface stops its session before it leaves; one asked to end from
	// outside, or that failed, has not.
	if fm, ok := final.(interface{ StopSession() }); ok {
		fm.StopSession()
	}
	// A blocked capture restored on the way out changed the machine after the
	// interface stopped drawing it; the terminal it gives back says so.
	if fm, ok := final.(interface{ RestoredOnQuit() bool }); ok && fm.RestoredOnQuit() {
		fmt.Fprintln(e.out, e.cat.T("tui.tun.restored"))
	}
	// A quit forced while blocked restored through the session's end, not a
	// restore of the interface's: whether the network came back is the
	// release's to say, and it is said either way.
	if fm, ok := final.(interface{ ForcedRestoreOnQuit() bool }); ok && fm.ForcedRestoreOnQuit() {
		if done, rerr := tunReleased(a); done && rerr == nil {
			fmt.Fprintln(e.out, e.cat.T("tui.tun.restored"))
		} else {
			fmt.Fprintln(e.out, e.cat.T("tui.tun.restoreFailed"))
		}
	}
	return err
}

// themeFallback reads the background out of COLORFGBG ("15;0": the foreground and
// the background as palette numbers), which rxvt, Konsole and iTerm2 set and a
// multiplexer passes on. It is what `auto` falls back to when the terminal does
// not answer; "" is no hint.
func themeFallback(colorfgbg string) string {
	at := strings.LastIndexByte(colorfgbg, ';')
	if at < 0 {
		return ""
	}
	switch colorfgbg[at+1:] {
	case "7", "15":
		return "light"
	}
	return "dark"
}

type uiFlags struct {
	color, glyphs, theme, mouse, motion string
	plain                               bool
}

// resolveProfile builds the presentation profile from the environment, the
// stored preferences and the flags, in that order of precedence (§5.10).
func resolveProfile(a *app.App, f uiFlags) present.Profile {
	env := present.CapEnv{
		Term:      os.Getenv("TERM"),
		Colorterm: os.Getenv("COLORTERM"),
		IsTTY:     stdoutIsTTY(),
	}
	if v, ok := os.LookupEnv("NO_COLOR"); ok {
		env.NoColor, env.NoColorSet = v, true
	}
	env.ClicolorForce = os.Getenv("CLICOLOR_FORCE")
	cfg := present.CapConfig{}
	if st, err := a.Store.Read(); err == nil {
		p := st.Preferences
		cfg = present.CapConfig{Color: p.Color, Glyphs: p.Glyphs, Theme: p.Theme, Mouse: p.Mouse, Motion: p.Motion}
	}
	return present.Resolve(env, cfg, present.CapFlags{
		Color: f.color, Glyphs: f.glyphs, Theme: f.theme, Mouse: f.mouse, Motion: f.motion, Plain: f.plain,
	})
}
