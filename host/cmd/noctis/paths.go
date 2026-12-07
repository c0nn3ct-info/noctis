package main

import (
	"flag"
	"fmt"
	"text/tabwriter"
)

func runPaths(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	p := a.Paths()
	if e.json {
		return emit(e.out, p)
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, r := range p.Roots {
		fmt.Fprintf(tw, "%s\t%s\n", r.Name, r.Path)
	}
	_ = tw.Flush()
	if p.Note != "" {
		fmt.Fprintf(e.out, "\n%s\n", p.Note)
	}
	return nil
}
