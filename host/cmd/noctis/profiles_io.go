package main

import (
	"errors"
	"flag"
	"fmt"

	"noctis/internal/app"
)

// noctis profiles export <ref> [--out FILE] [--force]: write one profile as a
// single-profile file the browser extension and `profiles import` both read. A
// routing profile carries no credentials, so `--out -` needs no secrets flag.
func profilesExport(e *env, fs *flag.FlagSet, args []string) error {
	out := fs.String("out", "", e.cat.T("cli.opt.profileOut"))
	force := fs.Bool("force", false, e.cat.T("cli.opt.backupForce"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.exportNeedRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	if *out == "-" {
		data, _, err := a.ExportProfile(rest[0])
		if err != nil {
			return profilesError(err)
		}
		_, err = e.out.Write(data)
		return err
	}
	path, err := a.WriteProfile(rest[0], *out, *force)
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, map[string]string{"path": path})
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("backup.export.written", "path", path))
	return err
}

// noctis profiles import <file> [--preview]: read a single-profile file and
// merge it. `-` reads it from stdin. A full backup is refused here.
func profilesImport(e *env, fs *flag.FlagSet, args []string) error {
	preview := fs.Bool("preview", false, e.cat.T("cli.opt.backupPreview"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.importNeedFile"))}
	}
	data, err := readInput(rest[0])
	if err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	result, err := a.ImportProfile(data, *preview)
	if err != nil {
		return importProfileError(err)
	}
	if e.json {
		return emit(e.out, result)
	}
	writeImport(e, result)
	return nil
}

// importProfileError maps a file that is not a routing profile onto a usage
// exit, since it is the wrong input for this command.
func importProfileError(err error) error {
	if errors.Is(err, app.ErrNotAProfileFile) {
		return usageError{err}
	}
	return err
}
