package main

import (
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/present"
)

// runParse reads share links and says what they mean, without storing
// anything. It is the answer to "is this link what I think it is" — and to
// "why does this server not connect", since it names the feature no core
// implements instead of failing at start-up.
func runParse(e *env, fs *flag.FlagSet, args []string) error {
	secrets := fs.Bool("include-secrets", false, e.cat.T("cli.opt.includeSecrets"))
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.parse.needURI"))}
	}

	summaries := make([]app.ServerSummary, 0, len(rest))
	var failures []error
	for _, uri := range rest {
		s, err := domain.ParseURI(uri)
		if err != nil {
			// The link itself is not echoed back: a failing paste is exactly
			// the one most likely to end up in a bug report, credentials and
			// all. The reason names the field that is wrong.
			failures = append(failures, err)
			continue
		}
		summaries = append(summaries, app.Summarize(s, *secrets))
	}

	if e.json {
		if err := emit(e.out, summaries); err != nil {
			return err
		}
	} else {
		for i, s := range summaries {
			if i > 0 {
				fmt.Fprintln(e.out)
			}
			writeSummary(e, s)
		}
	}
	for _, err := range failures {
		fmt.Fprintf(e.errw, "noctis: %s\n", present.Line(err.Error()))
	}
	if len(summaries) == 0 && len(failures) > 0 {
		return errSilent
	}
	return nil
}

func writeSummary(e *env, s app.ServerSummary) {
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	row := func(key, value string) {
		if value != "" {
			fmt.Fprintf(tw, "%s\t%s\n", present.Line(key), present.Line(value))
		}
	}
	row(e.cat.T("server.name"), s.Name)
	row(e.cat.T("server.protocol"), s.Protocol)
	row(e.cat.T("server.endpoint"), domain.JoinHostPort(s.Host, s.Port))
	row(e.cat.T("server.transport"), s.Transport)
	row(e.cat.T("server.security"), s.Security)
	if len(s.Cores) > 0 {
		row(e.cat.T("server.cores"), strings.Join(s.Cores, ", "))
	}
	row(e.cat.T("server.fingerprint"), s.Fingerprint)
	if s.Raw != "" {
		row(e.cat.T("server.raw"), s.Raw)
	}
	for label, value := range s.Credentials {
		row(label, value)
	}
	_ = tw.Flush()
	if s.Sentinel != "" {
		fmt.Fprintf(e.out, "\n%s\n", e.cat.T("server.sentinel."+s.Sentinel))
	}
	for _, reason := range s.Unsupported {
		fmt.Fprintf(e.out, "\n%s %s\n", e.cat.T("server.unsupported"), present.Line(reason))
	}
}
