package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"noctis/internal/app"
	"noctis/internal/present"
)

// noctis subs <add|ls|rm|refresh>: the remote lists the library keeps in step
// with. Each verb is a thin renderer over internal/app; the network work and
// the reconciliation live there, where the TUI will call the same code.

// subsVerbs is the dispatch table, sorted for the usage line.
var subsVerbs = []struct {
	name string
	run  func(e *env, fs *flag.FlagSet, args []string) error
}{
	{"add", runSubsAdd},
	{"ls", runSubsList},
	{"edit", runSubsEdit},
	{"refresh", runSubsRefresh},
	{"rm", runSubsRemove},
}

// signalContext is the context a network command runs under: Ctrl+C cancels
// the fetch and the command ends without writing. A seam so tests can hand in
// a context of their own.
var signalContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func runSubs(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.subs.needVerb"))}
	}
	for _, v := range subsVerbs {
		if v.name == rest[0] {
			return v.run(e, e.flagSet("noctis subs "+v.name), rest[1:])
		}
	}
	return usageError{fmt.Errorf("%s", e.cat.T("cmd.subs.unknownVerb", "name", rest[0]))}
}

func runSubsAdd(e *env, fs *flag.FlagSet, args []string) error {
	name := fs.String("name", "", e.cat.T("cli.opt.subName"))
	interval := fs.Duration("interval", app.DefaultInterval, e.cat.T("cli.opt.subInterval"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.subs.add.needURL"))}
	}
	intervalSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "interval" {
			intervalSet = true
		}
	})
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	result, err := a.AddSubscription(ctx, app.AddSubscriptionInput{URL: rest[0], Name: *name, Interval: *interval, IntervalSet: intervalSet})
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, result)
	}
	writeRefresh(e, result)
	return nil
}

// runSubsEdit renames a subscription, re-points its URL or changes its refresh
// interval, without fetching. Only the flags the user passed are applied; the
// rest are left as they are.
func runSubsEdit(e *env, fs *flag.FlagSet, args []string) error {
	name := fs.String("name", "", e.cat.T("cli.opt.subName"))
	rawURL := fs.String("url", "", e.cat.T("cli.opt.subURL"))
	interval := fs.Duration("interval", app.DefaultInterval, e.cat.T("cli.opt.subInterval"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.subs.edit.needRef"))}
	}
	var in app.EditSubscriptionInput
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "name":
			in.Name = name
		case "url":
			in.URL = rawURL
		case "interval":
			in.Interval = interval
		}
	})
	a, err := e.open()
	if err != nil {
		return err
	}
	got, err := a.EditSubscription(rest[0], in)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, got)
	}
	fmt.Fprintln(e.out, e.cat.T("subs.edit.done", "name", present.Line(got.Name), "url", present.Line(got.URL)))
	return nil
}

// writeRefresh renders one refresh: a summary line, then a line per server
// that arrived, changed or left, then what else the fetch brought.
func writeRefresh(e *env, r *app.RefreshResult) {
	total := r.Added + r.Updated + r.Kept
	if r.Changed() {
		fmt.Fprintln(e.out, e.cat.T("subs.refresh.changes", "name", present.Line(r.Subscription),
			"added", r.Added, "updated", r.Updated, "removed", r.Removed, "servers", total))
	} else {
		fmt.Fprintln(e.out, e.cat.T("subs.refresh.noChanges", "name", present.Line(r.Subscription), "servers", total))
	}
	for _, n := range r.AddedNames {
		fmt.Fprintf(e.out, "  + %s\n", present.Line(n))
	}
	for _, n := range r.UpdatedNames {
		fmt.Fprintf(e.out, "  ~ %s\n", present.Line(n))
	}
	for _, n := range r.RemovedNames {
		fmt.Fprintf(e.out, "  - %s\n", present.Line(n))
	}
	for _, n := range r.DetachedNames {
		fmt.Fprintf(e.out, "  = %s %s\n", e.cat.T("subs.refresh.detached"), present.Line(n))
	}
	if r.RoutingProfile != "" {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("subs.refresh.profile"), present.Line(r.RoutingProfile))
	}
	if r.Sentinels > 0 {
		fmt.Fprintf(e.out, "  %s\n", e.cat.N("subs.refresh.placeholders", r.Sentinels))
	}
	for _, reason := range r.Skipped {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("subs.refresh.skipped"), present.Line(reason))
	}
}

func runSubsList(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	list, err := a.ListSubscriptions()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(e.out, e.cat.T("subs.list.empty"))
		return nil
	}
	now := time.Now()
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, s := range list {
		status := e.cat.T("subs.list.updated", "age", age(e, now, s.LastSucceededAt))
		if s.LastError != nil {
			status = e.cat.T("subs.list.failed", "age", age(e, now, s.LastAttemptAt), "error", present.Line(s.LastError.Message))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.ID[:8], present.Line(s.Name), e.cat.N("subs.list.servers", s.Servers), status)
	}
	return tw.Flush()
}

// age renders how long ago a unix second was, coarsely: the list is read by a
// person, and "2h ago" is what they want to know.
func age(e *env, now time.Time, unix int64) string {
	if unix == 0 {
		return e.cat.T("age.never")
	}
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return e.cat.T("age.now")
	case d < time.Hour:
		return e.cat.T("age.minutes", "n", int(d/time.Minute))
	case d < 48*time.Hour:
		return e.cat.T("age.hours", "n", int(d/time.Hour))
	default:
		return e.cat.T("age.days", "n", int(d/(24*time.Hour)))
	}
}

func runSubsRefresh(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()

	// No reference means every subscription, each reported on its own; one
	// panel being down is that subscription's outcome, not the command's.
	if len(rest) == 0 {
		outcomes, err := a.RefreshAll(ctx)
		if err != nil {
			return err
		}
		if e.json {
			return emit(e.out, outcomes)
		}
		if len(outcomes) == 0 {
			fmt.Fprintln(e.out, e.cat.T("subs.list.empty"))
			return nil
		}
		failed := false
		for _, o := range outcomes {
			if o.Result != nil {
				writeRefresh(e, o.Result)
				continue
			}
			failed = true
			fmt.Fprintf(e.errw, "noctis: %s: %s\n", present.Line(o.Subscription), present.Line(o.Error))
		}
		if failed {
			return errSilent
		}
		return nil
	}

	var results []*app.RefreshResult
	var firstErr error
	for _, ref := range rest {
		r, err := a.RefreshSubscription(ctx, ref)
		if err != nil {
			fmt.Fprintf(e.errw, "noctis: %s: %s\n", present.Line(ref), present.Line(err.Error()))
			if firstErr == nil {
				firstErr = errSilent
			}
			continue
		}
		results = append(results, r)
	}
	if e.json {
		if err := emit(e.out, results); err != nil {
			return err
		}
	} else {
		for _, r := range results {
			writeRefresh(e, r)
		}
	}
	return firstErr
}

func runSubsRemove(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.subs.rm.needRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	result, err := a.RemoveSubscriptions(rest)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, result)
	}
	fmt.Fprintln(e.out, e.cat.T("subs.rm.removed", "names", present.Line(strings.Join(result.Removed, ", ")),
		"servers", result.Servers, "profiles", result.Profiles))
	return nil
}
