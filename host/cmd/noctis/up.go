package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"runtime"

	"noctis/internal/app"
	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/privileged"
	"noctis/internal/service"
	"noctis/internal/systemproxy"
)

// noctis up [REF]: a mode-0 session in the foreground. The listeners are
// printed as soon as they answer; the core's log follows on stderr; Ctrl+C
// stops the core and ends the command.
func runUp(e *env, fs *flag.FlagSet, args []string) error {
	core := fs.String("core", "", e.cat.T("cli.opt.compileCore"))
	port := fs.Int("port", 0, e.cat.T("cli.opt.upPort"))
	httpPort := fs.Int("http-port", 0, e.cat.T("cli.opt.upHTTPPort"))
	mode := fs.String("mode", "", e.cat.T("cli.opt.compileMode"))
	profile := fs.String("profile", "", e.cat.T("cli.opt.compileProfile"))
	system := fs.Int("system", 0, e.cat.T("cli.opt.upSystem"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	switch *mode {
	case "", "global", "rules", "direct":
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.compile.badMode", "mode", *mode))}
	}
	if *system != 0 && *system != 2 && *system != 3 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.up.badSystem", "system", *system))}
	}
	ref := ""
	if len(rest) == 1 {
		ref = rest[0]
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	asked := false
	fs.Visit(func(f *flag.Flag) { asked = asked || f.Name == "system" })
	if !asked {
		st, err := a.Store.Read()
		if err != nil {
			return upError(err)
		}
		*system = st.Preferences.DefaultMode
	}
	ctx, cancel := signalContext()
	defer cancel()
	r, err := a.Up(ctx, app.UpInput{Ref: ref, Core: domain.Core(*core), Port: *port, HTTPPort: *httpPort, Mode: domain.RoutingMode(*mode), Profile: *profile, SystemMode: *system})
	if err != nil {
		if !asked && *system != 0 && (errors.Is(err, app.ErrTUNUnavailable) || errors.Is(err, systemproxy.ErrUnsupported)) {
			// The command named no mode, so the refusal says where it came from.
			err = fmt.Errorf("%w\n%s", err, e.cat.T("up.modeFromSetting", "mode", *system))
		}
		return upError(err)
	}
	if e.json {
		if err := emitLine(e.out, map[string]any{"event": "ready", "session": r}); err != nil {
			r.Stop(context.Background())
			return err
		}
	} else {
		writeUpHeader(e, r)
	}
	return e.follow(ctx, a, r)
}

// follow streams the session until the owner is interrupted or the core goes.
// A mode-3 capture that ends under it — not by a restore — is said once: the
// core still runs, but traffic now leaves outside the tunnel, and nothing on
// the screen would otherwise say so.
//
// A capture that blocks is said too, once per block, and so is one that comes
// back from a block: blocked, the machine has no network at all, and on the
// command line nothing else would show why.
func (e *env) follow(ctx context.Context, a *app.App, r *app.Running) error {
	ended := r.TUNEnded()
	st, changed := r.TUNChanges()
	blocked := st.Info.Phase == privileged.PhaseBlocked
	for {
		select {
		case <-changed:
			st, changed = r.TUNChanges()
			switch st.Info.Phase {
			case privileged.PhaseBlocked:
				if !blocked {
					blocked = true
					e.sayTUN("captureBlocked", "up.tunBlocked")
				}
			case privileged.PhaseActive:
				if blocked {
					blocked = false
					e.sayTUN("captureResumed", "up.tunResumed")
				}
			}
		case <-ended:
			ended = nil
			if e.json {
				_ = emitLine(e.out, map[string]any{"event": "captureEnded"})
			} else {
				fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("tui.tun.ended"))
			}
		case <-ctx.Done():
			res := r.Stop(context.Background())
			stopped := map[string]any{"event": "stopped", "killed": res.Killed}
			e.sayRestore(a, r, stopped)
			if e.json {
				_ = emitLine(e.out, stopped)
			} else {
				fmt.Fprintln(e.errw, e.cat.T("up.stopped"))
			}
			return codedError{code: exitCancelled}
		case req := <-r.StopRequests:
			// Another process asked through the mailbox: the ordinary end,
			// with exit 0, and a line saying who.
			res := r.Stop(context.Background())
			stopped := map[string]any{"event": "stopped", "killed": res.Killed, "requestedBy": req.From}
			e.sayRestore(a, r, stopped)
			if e.json {
				_ = emitLine(e.out, stopped)
			} else {
				fmt.Fprintln(e.errw, e.cat.T("up.stoppedByRequest", "pid", req.From))
			}
			return nil
		case ev, ok := <-r.Events:
			if !ok {
				// The stream ended without an exit event, which the engine
				// never does; treated as the core being gone.
				r.Withdraw()
				return codedError{code: exitOperation, err: errors.New(e.cat.T("up.coreExited", "core", r.Core, "error", "stream ended"))}
			}
			if ev.Kind == engine.EventLog {
				if e.json {
					_ = emitLine(e.out, map[string]any{"event": "log", "stream": ev.Stream, "line": present.Line(ev.Line)})
				} else {
					fmt.Fprintf(e.errw, "[%s] %s\n", r.Core, present.Line(ev.Line))
				}
				continue
			}
			if ev.Kind != engine.EventExit {
				continue
			}
			// A wanted exit only follows a Stop, and the only Stop here is
			// the one above, which returns; so this exit is the core's own.
			r.Withdraw()
			msg := e.cat.T("up.coreExited", "core", r.Core, "error", errString(ev.Err))
			if e.json {
				_ = emitLine(e.out, map[string]any{"event": "exit", "error": errString(ev.Err)})
			}
			return codedError{code: exitOperation, err: errors.New(msg)}
		}
	}
}

// sayRestore reports a mode-3 session's end that did not hand the network back:
// the stop returns after its wait either way, and a filter still loaded leaves
// the machine offline, so the outcome is said rather than left to "stopped.".
// Under --json it adds the error to the stopped event; otherwise it prints.
func (e *env) sayRestore(a *app.App, r *app.Running, stopped map[string]any) {
	if r.System != 3 {
		return
	}
	done, rerr := tunReleased(a)
	if !done || rerr == nil {
		return
	}
	if e.json {
		stopped["tunRestoreError"] = rerr.Error()
		return
	}
	fmt.Fprintf(e.errw, "noctis: %s\n", restoreFailedLine(e.cat, runtime.GOOS, rerr.Error()))
}

// restoreFailedLine is the warning for a mode-3 end that did not hand the
// network back, with goos's way out by hand: on Windows that is run from an
// administrator prompt, not through sudo.
func restoreFailedLine(cat *i18n.Catalog, goos, reason string) string {
	if goos == "windows" {
		return cat.T("up.tunRestoreFailedWindows", "error", present.Line(reason), "command", service.UnblockCommandFor(goos))
	}
	return cat.T("up.tunRestoreFailed", "error", present.Line(reason), "command", service.UnblockCommandFor(goos))
}

// sayTUN is one change of the capture's phase: an event under --json, a line
// on stderr otherwise.
func (e *env) sayTUN(event, key string) {
	if e.json {
		_ = emitLine(e.out, map[string]any{"event": event})
		return
	}
	fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T(key))
}

func errString(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

func writeUpHeader(e *env, r *app.Running) {
	fmt.Fprintln(e.out, e.cat.T("up.header", "server", present.Line(r.Server), "core", r.Core, "version", r.Version, "id", r.ID[:8]))
	// A mode-3 session's listener is the capture's credentialed upstream, not a
	// proxy for apps, so it is not offered as one.
	captured := r.System == 3
	if !captured {
		for _, ep := range r.Endpoints {
			for _, u := range endpointURLs(ep) {
				fmt.Fprintf(e.out, "  %s\n", present.Line(u))
			}
		}
		if r.BusyPort != 0 {
			fmt.Fprintln(e.out, e.cat.T("up.portBusy", "port", r.BusyPort))
		}
	}
	if r.Profile != "" {
		fmt.Fprintln(e.out, e.cat.T("up.routing", "mode", r.Mode, "profile", present.Line(r.Profile)))
	} else {
		fmt.Fprintln(e.out, e.cat.T("up.mode", "mode", r.Mode))
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("compile.warning"), present.Line(w))
	}
	switch {
	case captured:
		fmt.Fprintln(e.out, e.cat.T("up.system3"))
		fmt.Fprintln(e.out, e.cat.T("up.hint3"))
	case r.SystemProxied():
		fmt.Fprintln(e.out, e.cat.T("up.system2"))
		fmt.Fprintln(e.out, e.cat.T("up.hint2"))
	default:
		fmt.Fprintln(e.out, e.cat.T("up.hint"))
	}
}

// endpointURLs renders what a program can be pointed at: a mixed listener is
// both a SOCKS5 and an HTTP proxy on one port (§4.1).
func endpointURLs(ep compile.Endpoint) []string {
	addr := domain.JoinHostPort(ep.Listen, ep.Port)
	switch ep.Kind {
	case compile.EndpointMixed:
		return []string{"socks5://" + addr, "http://" + addr}
	case compile.EndpointSOCKS:
		return []string{"socks5://" + addr}
	case compile.EndpointHTTP:
		return []string{"http://" + addr}
	}
	return []string{string(ep.Kind) + "://" + addr}
}

// upError maps a start failure onto the exit code the plan names (§5.13):
// 3 for a server no available core can run, 5 for an operation that failed.
func upError(err error) error {
	switch {
	case errors.Is(err, app.ErrNoCore), errors.Is(err, app.ErrNoInstalledCore), errors.Is(err, compile.ErrUnsupported), errors.Is(err, compile.ErrEndpoint):
		return codedError{code: exitUnsupported, err: err}
	case errors.Is(err, app.ErrNoMatch), errors.Is(err, app.ErrAmbiguous), errors.Is(err, app.ErrNoServer):
		return err
	case errors.Is(err, context.Canceled):
		return codedError{code: exitCancelled, err: err}
	}
	return codedError{code: exitOperation, err: err}
}
