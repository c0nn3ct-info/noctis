package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/present"
)

// stdin is a seam: the tests feed `noctis add -` without a terminal.
var stdin io.Reader = os.Stdin

func runAdd(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	uris, text, err := collectLinks(rest)
	if err != nil {
		return err
	}
	if len(uris) == 0 && strings.TrimSpace(text) == "" {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.add.needURI"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	var result app.AddResult
	if len(uris) > 0 {
		result, err = a.AddServers(uris)
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(text) != "" {
		imported, err := a.ImportText(text)
		if err != nil {
			return err
		}
		result.Entries = append(result.Entries, imported.Entries...)
		result.Revision = max(result.Revision, imported.Revision)
	}
	if e.json {
		if err := emit(e.out, result); err != nil {
			return err
		}
	} else {
		writeAddResult(e, result)
	}
	if result.Added() == 0 && result.Failed() {
		return errSilent
	}
	return nil
}

// collectLinks splits the arguments into share links and, for a `-`, the whole
// of stdin as one text. The text goes through the payload reader, so
// `pbpaste | noctis add -` takes a URI list, a base64 blob, a sing-box or xray
// config, a SIP008 document or a Clash YAML alike.
func collectLinks(args []string) (uris []string, text string, err error) {
	for _, a := range args {
		if a != "-" {
			uris = append(uris, a)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(stdin, maxStdin+1))
		if err != nil {
			return nil, "", err
		}
		if int64(len(data)) > maxStdin {
			return nil, "", fmt.Errorf("stdin is larger than %d bytes", maxStdin)
		}
		text += string(data) + "\n"
	}
	return uris, text, nil
}

// maxStdin bounds a piped import the same way a fetched body is bounded.
const maxStdin int64 = 10 << 20

func writeAddResult(e *env, r app.AddResult) {
	for _, entry := range r.Entries {
		switch entry.Outcome {
		case app.AddedNew:
			fmt.Fprintf(e.out, "%s %s\n", e.cat.T("add.added"), present.Line(entry.Name))
		case app.AddedDuplicate:
			fmt.Fprintf(e.out, "%s %s\n", e.cat.T("add.duplicate"), present.Line(entry.Name))
		case app.AddedSentinel:
			fmt.Fprintf(e.out, "%s %s\n", e.cat.T("add.placeholder"), present.Line(entry.Name))
			fmt.Fprintf(e.out, "  %s\n", e.cat.T("server.sentinel."+entry.Hint))
		case app.AddedFailed:
			fmt.Fprintf(e.errw, "noctis: %s\n", present.Line(entry.Error))
		}
	}
}

func runList(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	servers, err := a.ListServers()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, servers)
	}
	if len(servers) == 0 {
		fmt.Fprintln(e.out, e.cat.T("list.empty"))
		return nil
	}
	// With subscriptions in the library the list is grouped: each
	// subscription's servers under its heading, the manual ones last. Without
	// any, a heading would only take a line from a short list.
	groups := groupServers(servers)
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, g := range groups {
		if len(groups) > 1 || g.subscription != "" {
			if g.subscription != "" {
				fmt.Fprintf(tw, "%s\n", e.cat.T("list.group.subscription", "name", present.Line(g.subscription), "n", len(g.servers)))
			} else {
				fmt.Fprintf(tw, "%s\n", e.cat.T("list.group.manual", "n", len(g.servers)))
			}
		}
		for _, s := range g.servers {
			// The marker column is one glyph wide so the names still line
			// up; the short id is what `rm` and `use` take.
			marker := " "
			if s.Selected {
				marker = "*"
			}
			note := s.Protocol
			if len(s.Unsupported) > 0 {
				note += " · " + e.cat.T("list.unsupported")
			}
			fmt.Fprintf(tw, "%s %s\t%s\t%s\t%s\n", marker, s.ID[:8], present.Line(s.Name), note,
				present.Line(domain.JoinHostPort(s.Host, s.Port)))
		}
	}
	return tw.Flush()
}

// serverGroup is one heading's worth of the list.
type serverGroup struct {
	subscription string
	servers      []app.ServerSummary
}

// groupServers orders the list by subscription, in first-seen order, with the
// manual servers last. One group with no heading when there is no
// subscription at all.
func groupServers(servers []app.ServerSummary) []serverGroup {
	var groups []serverGroup
	index := map[string]int{}
	var manual []app.ServerSummary
	for _, s := range servers {
		if s.SubscriptionID == "" {
			manual = append(manual, s)
			continue
		}
		i, ok := index[s.SubscriptionID]
		if !ok {
			i = len(groups)
			index[s.SubscriptionID] = i
			groups = append(groups, serverGroup{subscription: s.Subscription})
		}
		groups[i].servers = append(groups[i].servers, s)
	}
	if len(manual) > 0 || len(groups) == 0 {
		groups = append(groups, serverGroup{servers: manual})
	}
	return groups
}

func runRemove(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.rm.needRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	result, err := a.RemoveServers(rest)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, result)
	}
	for _, name := range result.Removed {
		fmt.Fprintf(e.out, "%s %s\n", e.cat.T("rm.removed"), present.Line(name))
	}
	return nil
}

func runUse(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.use.needRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	picked, err := a.SelectServer(rest[0])
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, app.Summarize(picked, false))
	}
	fmt.Fprintf(e.out, "%s %s\n", e.cat.T("use.selected"), present.Line(picked.Name))
	return nil
}

func runShow(e *env, fs *flag.FlagSet, args []string) error {
	secrets := fs.Bool("include-secrets", false, e.cat.T("cli.opt.includeSecrets"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.show.needRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	s, err := a.ResolveServer(rest[0])
	if err != nil {
		return err
	}
	summary := app.Summarize(s, *secrets)
	if e.json {
		return emit(e.out, summary)
	}
	writeSummary(e, summary)
	return nil
}
