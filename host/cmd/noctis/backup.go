package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"noctis/internal/app"
	"noctis/internal/backup"
	"noctis/internal/present"
)

// noctis backup <export|import>: the file exchange with the browser extension.
//
// Export writes a private file and never over an existing one by default; the
// file holds every credential in the library, so stdout is opt-in. Import
// previews on request and otherwise merges, printing the same summary either
// way.

var backupVerbs = []struct {
	name string
	run  func(e *env, fs *flag.FlagSet, args []string) error
}{
	{"export", runBackupExport},
	{"import", runBackupImport},
}

func runBackup(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.backup.needVerb"))}
	}
	for _, v := range backupVerbs {
		if v.name == rest[0] {
			return v.run(e, e.flagSet("noctis backup "+v.name), rest[1:])
		}
	}
	return usageError{fmt.Errorf("%s", e.cat.T("cmd.backup.unknownVerb", "name", rest[0]))}
}

func runBackupExport(e *env, fs *flag.FlagSet, args []string) error {
	out := fs.String("out", "", e.cat.T("cli.opt.backupOut"))
	force := fs.Bool("force", false, e.cat.T("cli.opt.backupForce"))
	secrets := fs.Bool("include-secrets", false, e.cat.T("cli.opt.backupSecrets"))
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	if *out == "-" {
		// The whole library, credentials included, onto a stream that may
		// be a terminal, a pipe or a log. Only when said in so many words.
		if !*secrets {
			return usageError{fmt.Errorf("%s", e.cat.T("cmd.backup.export.stdoutNeedsFlag"))}
		}
		data, err := a.ExportBackup()
		if err != nil {
			return err
		}
		_, err = e.out.Write(data)
		return err
	}
	path, err := a.WriteBackup(*out, *force)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, map[string]string{"path": path})
	}
	fmt.Fprintln(e.out, e.cat.T("backup.export.written", "path", path))
	return nil
}

func runBackupImport(e *env, fs *flag.FlagSet, args []string) error {
	preview := fs.Bool("preview", false, e.cat.T("cli.opt.backupPreview"))
	settings := fs.Bool("include-settings", false, e.cat.T("cli.opt.backupSettings"))
	adopt := fs.Bool("adopt-identity", false, e.cat.T("cli.opt.backupAdopt"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.backup.import.needFile"))}
	}
	data, err := readInput(rest[0])
	if err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	result, err := a.ImportBackup(data, app.ImportOptions{
		Preview: *preview,
		Options: backup.Options{IncludeSettings: *settings, AdoptIdentity: *adopt},
	})
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, result)
	}
	writeImport(e, result)
	return nil
}

// readInput reads a file argument, or stdin for `-`, within the same bound a
// fetched body has.
func readInput(arg string) ([]byte, error) {
	var r io.Reader
	if arg == "-" {
		r = stdin
	} else {
		f, err := os.Open(arg)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxStdin+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxStdin {
		return nil, fmt.Errorf("the file is larger than %d bytes", maxStdin)
	}
	return data, nil
}

// writeImport renders a preview or an applied import: three collection lines,
// then identity, settings and what could not be carried.
func writeImport(e *env, r *app.ImportResult) {
	if r.Applied {
		fmt.Fprintln(e.out, e.cat.T("backup.import.applied"))
	} else {
		fmt.Fprintln(e.out, e.cat.T("backup.import.preview"))
	}
	if r.Empty && !r.Changes() {
		fmt.Fprintf(e.out, "  %s\n", e.cat.T("backup.import.empty"))
	}
	line := func(key string, c backup.Counts, names []string) {
		if c == (backup.Counts{}) {
			return
		}
		fmt.Fprintf(e.out, "  %s\n", e.cat.T(key, "added", c.Added, "unchanged", c.Unchanged, "remapped", c.Remapped, "invalid", c.Invalid))
		for _, n := range names {
			fmt.Fprintf(e.out, "    + %s\n", present.Line(n))
		}
	}
	line("backup.import.servers", r.Servers, r.AddedServers)
	line("backup.import.subscriptions", r.Subscriptions, r.AddedSubscriptions)
	line("backup.import.profiles", r.Profiles, r.AddedProfiles)
	if r.Identity != backup.IdentityAbsent {
		fmt.Fprintf(e.out, "  %s\n", e.cat.T("backup.import.identity."+r.Identity))
	}
	if r.Selection != "" {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("backup.import.selection"), present.Line(r.Selection))
	}
	for _, s := range r.Settings {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("backup.import.setting"), present.Line(s))
	}
	if len(r.Metadata) > 0 {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("backup.import.metadata"), present.Line(strings.Join(r.Metadata, ", ")))
	}
	for _, s := range r.Lossy {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("backup.import.lossy"), present.Line(s))
	}
	for _, s := range r.Invalid {
		fmt.Fprintf(e.out, "  %s %s\n", e.cat.T("backup.import.invalid"), present.Line(s))
	}
}
