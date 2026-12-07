package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"noctis/internal/app"
	"noctis/internal/control"
	"noctis/internal/observe"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

// noctis stop [--session ID]: ask a live session's owner to stop. The owner
// acts; this command waits and reports. Exit 7 when the outcome is unknown.
func runStop(e *env, fs *flag.FlagSet, args []string) error {
	session := fs.String("session", "", e.cat.T("cli.opt.envSession"))
	timeout := fs.Duration("timeout", control.DefaultDeadline, e.cat.T("cli.opt.stopTimeout"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	out, err := a.StopSession(ctx, *session, *timeout)
	switch {
	case errors.Is(err, control.ErrOutcomeUnknown):
		return codedError{code: exitUnknown, err: err}
	case errors.Is(err, control.ErrRejected):
		return codedError{code: exitOperation, err: err}
	case errors.Is(err, app.ErrNoLiveSession), errors.Is(err, app.ErrManySessions), errors.Is(err, app.ErrNoMatch):
		return err
	case err != nil:
		return codedError{code: exitOperation, err: err}
	}
	if e.json {
		return emit(e.out, out)
	}
	fmt.Fprintln(e.out, e.cat.T("stop."+out.Outcome, "id", out.SessionID[:8], "pid", out.OwnerPID))
	if out.Outcome != "stopped" {
		return codedError{code: exitUnknown}
	}
	return nil
}

var _ = time.Second

// statusTUNWait bounds how long `status` waits on the broker for the capture's
// phase; statusTUNState is the read. Seams for tests.
var (
	statusTUNWait  = 2 * time.Second
	statusTUNState = func(a *app.App) (privileged.TUNInfo, error) { return a.TUNState() }
)

// capturePhase is a mode-3 record's capture as the broker has it: captured,
// blocked, reconnecting or ended. A broker that cannot be read, or not in
// time, is "captured?": the record alone says a capture was raised, never that
// it is still up, so status does not say "captured" without the broker's word.
func (e *env) capturePhase(a *app.App) string {
	type answer struct {
		info privileged.TUNInfo
		err  error
	}
	got := make(chan answer, 1)
	read := statusTUNState
	go func() {
		// Left behind when the broker does not answer in time; the command
		// is about to exit, and the read gives up on its own soon after.
		info, err := read(a)
		got <- answer{info, err}
	}()
	t := time.NewTimer(statusTUNWait)
	defer t.Stop()
	select {
	case ans := <-got:
		if ans.err == nil {
			switch ans.info.Phase {
			case privileged.PhaseActive:
				if w := present.Line(ans.info.Warning); w != "" {
					return e.cat.T("status.capturedWarn", "warning", w)
				}
				return e.cat.T("status.captured")
			case privileged.PhaseBlocked:
				return e.cat.T("status.blocked")
			case privileged.PhaseRecovering:
				return e.cat.T("status.reconnecting")
			case privileged.PhaseOff:
				return e.cat.T("status.ended")
			}
		}
	case <-t.C:
	}
	return e.cat.T("status.capturedUnknown")
}

// noctis status: the sessions the registry knows about. A reader: it changes
// nothing and removes nothing, a stale record included.
func runStatus(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	listing, err := a.Status()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, listing)
	}
	if len(listing.Entries) == 0 && len(listing.Problems) == 0 {
		fmt.Fprintln(e.out, e.cat.T("status.empty"))
		return nil
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	captured := ""
	for _, en := range listing.Entries {
		rec := en.Record
		state := rec.Lifecycle
		if !en.Alive {
			state = e.cat.T("status.stale")
		}
		// A mode-3 record keeps the capture's upstream for the registry's
		// bookkeeping; it is not a proxy to point an app at. What it shows is
		// the capture as the broker has it, asked once.
		var urls []string
		switch {
		case rec.Mode == 3 && !en.Alive:
			// The broker's capture is the live session's, not this dead
			// owner's: its phase would read as this record's.
			urls = []string{"-"}
		case rec.Mode == 3:
			if captured == "" {
				captured = e.capturePhase(a)
			}
			urls = []string{captured}
		default:
			for _, ep := range rec.Endpoints {
				urls = append(urls, endpointURLs(ep)...)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s %s\t%s\t%s\n", rec.SessionID[:8], present.Line(rec.Surface), present.Line(rec.Server), present.Line(rec.Core.ID), present.Line(rec.Core.Version), present.Line(strings.Join(urls, " ")), state)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, p := range listing.Problems {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.T("status.problem", "path", present.Line(p.Path), "reason", present.Line(p.Reason)))
	}
	if listing.Truncated {
		fmt.Fprintf(e.errw, "noctis: %s\n", e.cat.N("status.truncated", observe.MaxRecords))
	}
	return nil
}
