//go:build ignore

// Command tundrive is the bench's stand-in for the interface's mode-3 buttons.
// `noctis up` has no Retry, and the TUI that has one cannot be driven from a
// script, so this runs the same app calls the TUI makes: Up with system mode 3,
// RetryTUN on SIGUSR1, RestoreTUN on SIGUSR2, and Stop on SIGINT/SIGTERM. It
// prints one line per event, flushed, for validate-tun-darwin.sh to read.
//
// It is test tooling outside the host's build and coverage gate (the ignore tag
// keeps `go build ./...` and the Windows cross-build away from it); build it
// with `go build -o /tmp/noctis-bench/bin/tundrive scripts/bench/tundrive/main.go`.
//
//	tundrive SERVER
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/engine"
)

func say(f string, a ...any) { fmt.Fprintf(os.Stdout, f+"\n", a...) }

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: tundrive SERVER")
		os.Exit(2)
	}
	a, err := app.Open(app.Options{})
	if err != nil {
		say("ERROR open: %v", err)
		os.Exit(1)
	}
	r, err := a.Up(context.Background(), app.UpInput{Ref: os.Args[1], Core: domain.CoreSingBox, SystemMode: 3, Mode: domain.RoutingMode("global")})
	if err != nil {
		say("ERROR up: %v", err)
		os.Exit(1)
	}
	say("READY session=%s system=%d", r.ID[:8], r.System)
	if info, err := a.TUNState(); err == nil {
		say("INITIAL phase=%s gen=%d", info.Phase, info.Gen)
	}
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGINT, syscall.SIGTERM)
	last := ""
	tick := time.NewTicker(500 * time.Millisecond)
	ended := r.TUNEnded()
	for {
		select {
		case <-ended:
			ended = nil
			say("CAPTURE-ENDED")
		case s := <-sig:
			switch s {
			case syscall.SIGUSR1:
				say("RETRY -> %v", a.RetryTUN())
			case syscall.SIGUSR2:
				err := a.RestoreTUN()
				say("RESTORE -> %v", err)
				if err == nil {
					say("STOPPED restore")
					return
				}
			default:
				res := r.Stop(context.Background())
				say("STOPPED signal killed=%v", res.Killed)
				return
			}
		case ev, ok := <-r.Events:
			if !ok {
				say("EVENTS-CLOSED")
				return
			}
			if ev.Kind == engine.EventExit {
				say("CORE-EXIT %v", ev.Err)
				r.Withdraw()
				return
			}
		case <-tick.C:
			if w, ok := a.TUNWatched(); ok {
				cur := fmt.Sprintf("phase=%s gen=%d err=%v", w.Info.Phase, w.Info.Gen, w.Err)
				if cur != last {
					say("PHASE %s", cur)
					last = cur
				}
			}
		}
	}
}
