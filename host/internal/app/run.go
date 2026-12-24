package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/observe"
	"noctis/internal/proxyenv"
)

// Mode 1: a session that lives as long as one command (§4.2). The command is
// started with a copy of the environment that points every proxy-aware program
// at the session's listeners; when it exits, whatever it left behind in its
// process group is ended, then the core.

// RunInput is what `noctis run` takes.
type RunInput struct {
	UpInput
	// Command and its arguments, run directly: no shell in between.
	Command []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// RunResult is how it ended.
type RunResult struct {
	Session *Running
	// ExitCode is the command's; a signal death is 128 plus the signal, the
	// way a shell reports it.
	ExitCode int
	// CoreKilled: the core ignored the polite stop and was killed. It is
	// gone either way; this is for the line that says so.
	CoreKilled bool
	// StopEnded: a stop request ended the command at once instead of
	// interrupting it (Windows, where no interrupt reaches one process tree
	// alone). StopFrom is the process that asked.
	StopEnded bool
	StopFrom  int
}

// TUNEnded is the event Run hands onEvent when a mode-3 session's capture ends
// under the command, not by a restore of its own (Running.TUNEnded).
type TUNEnded struct{}

// ErrNoCommand: `run` with nothing to run.
var ErrNoCommand = errors.New("run needs a command after --")

// CleanupGrace is how long the command's leftovers get before they are
// killed, and how long the core's stop may take.
const CleanupGrace = 3 * time.Second

// SessionEndpoints renders a session's listeners for the environment: the
// first HTTP-capable and the first SOCKS-capable one.
func SessionEndpoints(eps []compile.Endpoint) proxyenv.Endpoints {
	var out proxyenv.Endpoints
	for _, ep := range eps {
		addr := domain.JoinHostPort(ep.Listen, ep.Port)
		switch ep.Kind {
		case compile.EndpointMixed:
			if out.HTTP == "" {
				out.HTTP = addr
			}
			if out.SOCKS == "" {
				out.SOCKS = addr
			}
		case compile.EndpointHTTP:
			if out.HTTP == "" {
				out.HTTP = addr
			}
		case compile.EndpointSOCKS:
			if out.SOCKS == "" {
				out.SOCKS = addr
			}
		}
	}
	return out
}

// Run starts a session, runs the command inside its environment and takes the
// session down when the command is done. onReady is told about the session
// once its listeners answer, before the command starts; onEvent gets the
// core's events while the command runs.
func (a *App) Run(ctx context.Context, in RunInput, onReady func(*Running), onEvent func(ev any)) (*RunResult, error) {
	if len(in.Command) == 0 {
		return nil, ErrNoCommand
	}
	in.AnyPort = true
	r, err := a.Up(ctx, in.UpInput)
	if err != nil {
		return nil, err
	}
	r.record.Surface = "run"
	if r.System != 3 {
		r.record.Mode = 1
	}
	r.record.Label = observe.Label{Text: commandLabel(in.Command), Source: "user"}
	_ = r.reg.Write(r.record)
	if onReady != nil {
		onReady(r)
	}
	res := &RunResult{Session: r}

	cmd := exec.Command(in.Command[0], in.Command[1:]...)
	// In mode 3 the capture already carries the command's traffic, and the
	// upstream wants credentials no proxy variable can give it: the command runs
	// with no proxy variables at all.
	if r.System == 3 {
		cmd.Env = proxyenv.Strip(os.Environ())
	} else {
		cmd.Env = proxyenv.Environ(os.Environ(), SessionEndpoints(r.Endpoints), runtime.GOOS)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in.Stdin, in.Stdout, in.Stderr
	groupChild(cmd)
	if err := cmd.Start(); err != nil {
		r.Stop(context.Background())
		return nil, fmt.Errorf("start %s: %w", in.Command[0], err)
	}
	job, release := adoptGroup(cmd)
	cmdDone := make(chan error, 1)
	go func() { cmdDone <- cmd.Wait() }()

	// The command owns the foreground until it exits. An interrupt is passed
	// on to it; a core that dies is reported and the command left to notice.
	var waitErr error
	consoleInterrupt, stopRequest := ctx.Done(), r.StopRequests
	var killTimer *time.Timer
	ended := r.TUNEnded()
wait:
	for {
		select {
		case waitErr = <-cmdDone:
			break wait
		case <-ended:
			// The capture ended under the command: its traffic now leaves
			// outside the tunnel. Said once; the command is left to run.
			ended = nil
			if onEvent != nil {
				onEvent(TUNEnded{})
			}
			continue
		case <-consoleInterrupt:
			_ = interruptGroup(cmd)
		case req := <-stopRequest:
			if interruptOnRequest(cmd, job) {
				res.StopEnded, res.StopFrom = true, req.From
			}
		case ev, ok := <-r.Events:
			if ok && onEvent != nil {
				onEvent(ev)
			}
			if !ok {
				r.Events = nil // stop selecting on a closed channel
			}
			continue
		}
		// Either source starts the same grace period, once.
		consoleInterrupt, stopRequest = nil, nil
		killTimer = time.AfterFunc(CleanupGrace, func() { _ = killGroup(cmd, job) })
	}
	if killTimer != nil {
		killTimer.Stop()
	}
	res.ExitCode = exitCode(waitErr)
	// Whatever the command left running in its group goes with it, then the
	// core. Processes that moved to a group of their own are not ours to end.
	_ = killGroup(cmd, job)
	release()
	stopCtx, cancel := context.WithTimeout(context.Background(), CleanupGrace)
	defer cancel()
	stop := r.Stop(stopCtx)
	res.CoreKilled = stop.Killed
	// The core's last words, the exit included, reach the caller too.
	if r.Events != nil && onEvent != nil {
		for ev := range r.Events {
			onEvent(ev)
		}
	}
	return res, nil
}

// A mailbox request arrives without a console event: on unix it is passed on
// as an interrupt, on Windows it ends the command's job (requestGroupInterrupt).
// True when the command was ended rather than interrupted.
var interruptOnRequest = requestGroupInterrupt

// exitCode reads a Wait error the way a shell would: the status, or 128 plus
// the signal that ended the process.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 1
	}
	if sig, ok := signalOf(exit); ok {
		return 128 + sig
	}
	if code := exit.ExitCode(); code >= 0 {
		return code
	}
	// Ended by a signal: 128 plus the signal, an unknown one reading as 128.
	return 128
}

// commandLabel is the free text a `run` session shows in status: the command's
// name, not its arguments, which may carry credentials.
func commandLabel(command []string) string {
	if len(command) == 0 {
		return ""
	}
	parts := strings.Split(strings.ReplaceAll(command[0], "\\", "/"), "/")
	return parts[len(parts)-1]
}

// LiveSession finds the one live session an `env` script can be written for:
// the one named, or the only one alive. The browser helper's record is not
// one: its core is the extension's, has no stop mailbox, and is no proxy for
// anything but the browser.
func (a *App) LiveSession(ref string) (*observe.Record, error) {
	listing, err := a.Status()
	if err != nil {
		return nil, err
	}
	var alive []observe.Record
	for _, e := range listing.Entries {
		if e.Alive && e.Record.Lifecycle == observe.Active && e.Record.Surface != observe.SurfaceBrowser {
			alive = append(alive, e.Record)
		}
	}
	if ref != "" {
		for _, rec := range alive {
			if rec.SessionID == ref || (len(ref) >= 4 && strings.HasPrefix(rec.SessionID, ref)) {
				return &rec, nil
			}
		}
		return nil, fmt.Errorf("%w: no live session is called %q", ErrNoMatch, ref)
	}
	switch len(alive) {
	case 0:
		return nil, ErrNoLiveSession
	case 1:
		return &alive[0], nil
	default:
		ids := make([]string, 0, len(alive))
		for _, rec := range alive {
			ids = append(ids, rec.SessionID[:8])
		}
		return nil, fmt.Errorf("%w: %s", ErrManySessions, strings.Join(ids, ", "))
	}
}

// Errors for env.
var (
	ErrNoLiveSession = errors.New("no live session; start one with `noctis up`")
	ErrManySessions  = errors.New("several sessions are live; pass --session")
)
