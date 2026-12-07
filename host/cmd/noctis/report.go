package main

import (
	"flag"
	"fmt"
	"strings"

	"noctis/internal/app"
)

// noctis report: a local, redacted problem report to paste into a bug. It
// carries versions, platform, cores, policy and counts, and no share links,
// device id or credentials. Nothing is sent; the user reads it and decides.
// Redirect stdout to save it.
func runReport(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	rep, err := a.Report(ctx)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, rep)
	}
	_, err = e.out.Write([]byte(renderReport(e, rep)))
	return err
}

// renderReport lays the bundle out as a readable block.
func renderReport(e *env, r *app.Report) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	line(e.cat.T("report.header", "version", r.Version, "platform", r.Platform))
	line(e.cat.T("report.schemas", "store", r.Schemas.Store, "backup", r.Schemas.Backup, "journal", r.Schemas.Journal, "registry", r.Schemas.Registry))
	line(e.cat.T("report.cores"))
	if len(r.Cores) == 0 {
		line("  " + e.cat.T("report.noCores"))
	}
	for _, c := range r.Cores {
		if c.Available {
			line(fmt.Sprintf("  %s %s", c.ID, c.Version))
		} else {
			line("  " + e.cat.T("report.coreMissing", "id", c.ID, "error", c.Error))
		}
	}
	line(e.cat.T("report.preferred", "core", r.Preferred))
	if r.SystemProxy.Supported {
		line(e.cat.T("report.proxyOK", "backend", r.SystemProxy.Backend, "scope", r.SystemProxy.Scope))
	} else {
		line(e.cat.T("report.proxyNo", "reason", r.SystemProxy.Reason))
	}
	active := ""
	if r.Policy.ActiveProfile {
		active = " " + e.cat.T("report.activeProfile")
	}
	line(e.cat.T("report.policy", "mode", r.Policy.Mode, "default", r.Policy.DefaultMode, "bind", r.Policy.BindInterface, "fetch", r.Policy.FetchRoute) + active)
	line(e.cat.T("report.identity", "source", r.Identity.Source, "present", presentWord(e, r.Identity.Present)))
	line(e.cat.T("report.counts", "servers", r.Counts.Servers, "unsupported", r.Counts.Unsupported, "subs", r.Counts.Subscriptions, "profiles", r.Counts.Profiles))
	if len(r.Sessions) == 0 {
		line(e.cat.T("report.noSessions"))
	} else {
		line(e.cat.T("report.sessions", "n", len(r.Sessions)))
		for _, s := range r.Sessions {
			stale := ""
			if s.Stale {
				stale = " " + e.cat.T("report.stale")
			}
			line(fmt.Sprintf("  %s · %s · mode %d · %s%s", short(s.SessionID), s.Surface, s.Mode, s.Lifecycle, stale))
		}
	}
	if r.SessionProblems > 0 {
		line(e.cat.N("report.sessionProblems", r.SessionProblems))
	}
	return b.String()
}

func presentWord(e *env, present bool) string {
	if present {
		return e.cat.T("report.present")
	}
	return e.cat.T("report.absent")
}
