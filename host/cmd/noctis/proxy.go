package main

import (
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/systemproxy"
)

// noctis proxy [--port P]: the machine's current proxy settings and whether
// mode 2 is supported here. Read-only; with --port it also previews what an
// apply at that port would change. Nothing is written either way.
func runProxy(e *env, fs *flag.FlagSet, args []string) error {
	port := fs.Int("port", 0, e.cat.T("cli.opt.proxyPreviewPort"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	var intent *systemproxy.Intent
	if *port != 0 {
		intent = &systemproxy.Intent{HTTPHost: "127.0.0.1", HTTPPort: *port}
	}
	st, err := a.ProxyStatus(ctx, intent)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, st)
	}
	if !st.Capabilities.Supported {
		_, err := fmt.Fprintln(e.out, e.cat.T("proxy.unsupported", "reason", present.Line(st.Capabilities.Reason)))
		return err
	}
	if _, err := fmt.Fprintln(e.out, e.cat.T("proxy.backend", "backend", st.Capabilities.Backend, "scope", st.Capabilities.Scope)); err != nil {
		return err
	}
	if err := proxyTable(e.out, st.Baseline.Services); err != nil {
		return err
	}
	if len(st.Preview) > 0 {
		if _, err := fmt.Fprintln(e.out, e.cat.T("proxy.preview", "port", *port)); err != nil {
			return err
		}
		if err := proxyTable(e.out, st.Preview); err != nil {
			return err
		}
	}
	return nil
}

// proxyTable renders a service list, returning the first write error.
func proxyTable(w io.Writer, services []systemproxy.Service) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, s := range services {
		fmt.Fprintf(tw, "  %s\t%s\n", present.Line(s.Name), proxyLine(s))
	}
	return tw.Flush()
}

// proxyLine renders one service's proxy state in a word or two.
func proxyLine(s systemproxy.Service) string {
	if s.Web.Enabled {
		return fmt.Sprintf("http %s:%d", present.Line(s.Web.Server), s.Web.Port)
	}
	if s.PACEnabled && s.PACURL != "" {
		return "pac " + present.Line(s.PACURL)
	}
	if s.AutoDiscovery {
		return "auto-discovery"
	}
	return "direct"
}

// noctis recover [--session ID] [--preview]: put back the proxy settings of
// mode-2 transactions whose owner is gone. A live owner's transaction is left
// to restore itself. Exit 6 when something could not be put back.
func runRecover(e *env, fs *flag.FlagSet, args []string) error {
	session := fs.String("session", "", e.cat.T("cli.opt.envSession"))
	preview := fs.Bool("preview", false, e.cat.T("cli.opt.recoverPreview"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	results, err := a.Recover(ctx, *session, *preview)
	if err != nil {
		return err
	}
	// Recover puts a stranded proxy back; reaping ends a core the same dead
	// owner left running. A whole-run recovery does both (a targeted one keeps
	// to the named session's proxy).
	var reaped []app.ReapResult
	if *session == "" {
		reaped, _ = a.ReapStale(*preview)
	}
	if e.json {
		return emit(e.out, map[string]any{"proxy": results, "cores": reaped})
	}
	if len(results) == 0 && len(reapedKilled(reaped)) == 0 {
		fmt.Fprintln(e.out, e.cat.T("recover.nothing"))
		return nil
	}
	for _, r := range reaped {
		if r.Outcome == "killed" || r.Outcome == "preview" {
			fmt.Fprintln(e.out, e.cat.T("recover.reaped", "id", short(r.SessionID)))
		}
	}
	failed := false
	for _, r := range results {
		l := renderRecover(e.cat, r)
		if l.failed {
			failed = true
		}
		switch {
		case l.text == "":
		case l.toErr:
			fmt.Fprintf(e.errw, "noctis: %s\n", present.Line(l.text))
		default:
			fmt.Fprintln(e.out, present.Line(l.text))
		}
	}
	if failed {
		return codedError{code: exitUnknown}
	}
	return nil
}

// recoverLine is how one recovery result reads: the text, whether it belongs on
// standard error, and whether it makes the command fail.
type recoverLine struct {
	text   string
	toErr  bool
	failed bool
}

// renderRecover turns one result into its line. Rendering is separated from
// writing on purpose: the privileged component's outcomes cannot be produced on
// a machine with no component installed, so they are proved here instead of
// through a command run.
//
// The component's recovery is not one session's, so it is not labelled with a
// session id; what it put back and what it left are the component's own words,
// read back over the protocol.
func renderRecover(cat *i18n.Catalog, r app.RecoverResult) recoverLine {
	if r.Component != "" {
		switch r.Outcome {
		case "restored":
			if len(r.Restored) == 0 {
				if r.Recovering {
					return recoverLine{text: cat.T("recover.component.grace")}
				}
				return recoverLine{text: cat.T("recover.component.nothing")}
			}
			return recoverLine{text: cat.T("recover.component.done", "services", len(r.Restored))}
		case "conflicted":
			return recoverLine{
				text:   cat.T("recover.component.conflicted", "conflicts", joinList(r.Conflicts), "reason", r.Reason),
				failed: true,
			}
		case "preview":
			return recoverLine{text: cat.T("recover.component.preview")}
		case "failed":
			return recoverLine{text: cat.T("recover.failed", "reason", r.Reason), toErr: true, failed: true}
		}
		return recoverLine{}
	}
	switch r.Outcome {
	case "restored":
		return recoverLine{text: cat.T("recover.restored", "id", short(r.SessionID), "services", len(r.Restored))}
	case "conflicted":
		return recoverLine{text: cat.T("recover.conflicted", "id", short(r.SessionID), "conflicts", joinList(r.Conflicts)), failed: true}
	case "skipped":
		return recoverLine{text: cat.T("recover.skipped", "id", short(r.SessionID))}
	case "preview":
		return recoverLine{text: cat.T("recover.preview", "id", short(r.SessionID), "services", joinList(r.Restored))}
	case "failed":
		return recoverLine{text: cat.T("recover.failed", "reason", r.Reason), toErr: true, failed: true}
	}
	return recoverLine{}
}

func short(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return id
}

func joinList(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// reapedKilled is the reap results that actually did something.
func reapedKilled(rs []app.ReapResult) []app.ReapResult {
	var out []app.ReapResult
	for _, r := range rs {
		if r.Outcome == "killed" || r.Outcome == "preview" {
			out = append(out, r)
		}
	}
	return out
}
