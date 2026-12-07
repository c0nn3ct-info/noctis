package main

import (
	"flag"
	"fmt"
	"runtime"

	"noctis/internal/app"
)

func runVersion(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	if e.json {
		return emit(e.out, map[string]string{
			"version":  app.Version,
			"platform": fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH),
			"go":       runtime.Version(),
		})
	}
	fmt.Fprintf(e.out, "noctis %s (%s/%s)\n", app.Version, runtime.GOOS, runtime.GOARCH)
	return nil
}
