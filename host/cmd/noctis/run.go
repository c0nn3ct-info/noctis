package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/present"
	"noctis/internal/proxyenv"
)

// runStdin is the command's stdin, a seam for tests.
var runStdin = os.Stdin

// noctis run [--server REF] -- cmd args: a mode-1 session for the life of one
// command. The command's stdout and stderr are its own; noctis says what it
// did on stderr and exits with the command's code.
func runRun(e *env, fs *flag.FlagSet, args []string) error {
	server := fs.String("server", "", e.cat.T("cli.opt.runServer"))
	core := fs.String("core", "", e.cat.T("cli.opt.compileCore"))
	port := fs.Int("port", 0, e.cat.T("cli.opt.runPort"))
	httpPort := fs.Int("http-port", 0, e.cat.T("cli.opt.runHTTPPort"))
	rest, err := e.parseThrough(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.run.needCommand"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	var running *app.Running
	res, err := a.Run(ctx, app.RunInput{
		UpInput: app.UpInput{Ref: *server, Core: domain.Core(*core), Port: *port, HTTPPort: *httpPort},
		Command: rest, Stdin: runStdin, Stdout: e.out, Stderr: e.errw,
	}, func(r *app.Running) {
		running = r
		writeRunHeader(e, r)
	}, func(ev any) { e.runEvent(ev, running) })
	if err != nil {
		return upError(err)
	}
	if res.StopEnded {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("run.stopEnded", "pid", res.StopFrom))
	}
	if res.CoreKilled {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("run.coreKilled"))
	}
	if res.ExitCode != 0 {
		return codedError{code: res.ExitCode}
	}
	return nil
}

// runEvent says, on stderr, what of the session's life is worth a line while
// the command runs: a mode-3 capture that ended under it, said once, since its
// traffic now leaves outside the tunnel; and the core going on its own. The
// stop after the command is not worth one.
func (e *env) runEvent(ev any, r *app.Running) {
	if _, ok := ev.(app.TUNEnded); ok {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("tui.tun.ended"))
		return
	}
	if x, ok := ev.(engine.Event); ok && x.Kind == engine.EventExit && !x.Wanted {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("up.coreExited", "core", r.Core, "error", present.Line(errString(x.Err))))
	}
}

// writeRunHeader says, on stderr, what the command is running inside: the
// listeners its proxy variables point at, or, in mode 3, that the machine is
// captured and the command gets none.
func writeRunHeader(e *env, r *app.Running) {
	if r.System == 3 {
		fmt.Fprintln(e.errw, e.cat.T("run.header3", "server", present.Line(r.Server), "core", r.Core))
		return
	}
	eps := app.SessionEndpoints(r.Endpoints)
	fmt.Fprintln(e.errw, e.cat.T("run.header", "server", present.Line(r.Server), "core", r.Core, "http", eps.HTTP, "socks", eps.SOCKS))
}

func defaultEnvShell(goos string) string {
	if goos == "windows" {
		return "powershell"
	}
	return "sh"
}

// noctis env [--session ID] [--shell sh|fish|powershell|cmd] [--unset]: the
// commands that point the current shell at a live session, printed for eval.
func runEnv(e *env, fs *flag.FlagSet, args []string) error {
	session := fs.String("session", "", e.cat.T("cli.opt.envSession"))
	shell := fs.String("shell", defaultEnvShell(runtime.GOOS), e.cat.T("cli.opt.envShell"))
	unset := fs.Bool("unset", false, e.cat.T("cli.opt.envUnset"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	if *unset {
		script, err := proxyenv.Script(*shell, proxyenv.Endpoints{}, true, runtime.GOOS)
		if err != nil {
			return usageError{err}
		}
		_, err = fmt.Fprint(e.out, script)
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	rec, err := a.LiveSession(*session)
	if err != nil {
		return err
	}
	// A mode-3 session captures the whole machine; its only listener is the
	// capture's credentialed upstream, which no app should be pointed at. The
	// shell gets the removals alone, so a stale export does not linger either.
	captured := rec.Mode == 3
	if captured {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("env.captured"))
	}
	script, err := proxyenv.Script(*shell, app.SessionEndpoints(rec.Endpoints), captured, runtime.GOOS)
	if err != nil {
		if !slices.Contains(proxyenv.Shells, *shell) {
			return usageError{err}
		}
		return err
	}
	_, err = fmt.Fprint(e.out, script)
	return err
}
