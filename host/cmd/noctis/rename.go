package main

import (
	"errors"
	"flag"
	"fmt"

	"noctis/internal/app"
	"noctis/internal/present"
)

// noctis rename <ref> <new name>: set a server's display name. The endpoint and
// credentials come from the share link and are not editable here — a credential
// on a command line would land in shell history — so the name is the one field
// this command touches. A subscription may reset the name on its next refresh.
func runRename(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 2)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.rename.needArgs"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	s, err := a.RenameServer(rest[0], rest[1])
	if err != nil {
		if errors.Is(err, app.ErrEmptyServerName) {
			return usageError{err}
		}
		return err
	}
	if e.json {
		return emit(e.out, s)
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("rename.done", "name", present.Line(s.Name), "id", short(s.ID)))
	return err
}
