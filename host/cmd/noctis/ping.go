package main

import (
	"flag"
	"fmt"
	"text/tabwriter"

	"noctis/internal/app"
)

// noctis ping [ref...]: measure the TCP connect latency to each server, or to
// all of them. It needs no core, so it answers before anything is started; a
// reachable port is not proof the tunnel works, but an unreachable one is proof
// it does not. Ctrl+C ends the in-flight dials.
func runPing(e *env, fs *flag.FlagSet, args []string) error {
	timeout := fs.Duration("timeout", app.PingTimeout, e.cat.T("cli.opt.pingTimeout"))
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
	results, err := a.Ping(ctx, rest, *timeout)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, results)
	}
	if len(results) == 0 {
		_, err := fmt.Fprintln(e.out, e.cat.T("ping.empty"))
		return err
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, r := range results {
		var status string
		if r.OK {
			status = e.cat.T("ping.ok", "ms", r.LatencyMs)
		} else {
			status = e.cat.T("ping.fail", "reason", r.Error)
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, r.Endpoint, status); err != nil {
			return err
		}
	}
	return tw.Flush()
}
