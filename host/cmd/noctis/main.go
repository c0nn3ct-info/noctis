// Command noctis is the system proxy and terminal manager.
//
// Today it answers a handful of read-only questions. It is laid out for what it
// becomes: every command is a thin renderer over internal/app, so the TUI that
// lands later runs the same code with the same errors and the same exit codes.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/runtimefs"
)

// Exit codes. Two is a usage error the way every POSIX tool spells it; one is
// everything the command tried and could not do.
//
// The rest follow §5.13: 3 when no available core can run the server, 5 when
// an operation failed, 130 when the owner was interrupted and cleanup ran.
const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitUnsupported = 3
	exitOperation   = 5
	// exitUnknown: the operation may or may not have happened (§5.13: 7).
	exitUnknown   = 7
	exitCancelled = 130
)

// codedError carries the exit code a failure maps to. A nil err is a silent
// exit with that code, for an interruption that already said what it did.
type codedError struct {
	code int
	err  error
}

func (e codedError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}
func (e codedError) Unwrap() error { return e.err }

// usageError marks a failure caused by how the command was invoked rather than
// by what it found, so main can pick the exit code without inspecting text.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// exit is a seam so the test can run main() itself; os.Exit inside a test
// binary takes the whole run down with it.
var exit = os.Exit

func main() { exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// osEnv is the machine the commands resolve paths against. A seam so a test can
// describe a Linux layout — and the fallback message that comes with it —
// without running on Linux.
var osEnv = runtimefs.OSEnv

// testBroker, when set, is the privileged component every command's app talks
// to instead of this machine's. A seam for tests alone: a Go value no user can
// reach, not an override of where the broker is.
var testBroker app.BrokerLink

// env is what a command is handed: parsed global options and the two streams.
// The app is opened lazily, because `noctis --help` must work on a machine
// where the data directory cannot be created.
type env struct {
	out, errw io.Writer
	cat       *i18n.Catalog
	json      bool
	locale    string
	open      func() (*app.App, error)
	// lastFS is the flag set made last: a verb's own when the command has
	// verbs. `--help` describes it, so `noctis service install --help` lists
	// the install options and not the service command's.
	lastFS *flag.FlagSet
	// helpOnly is `noctis help …`: the command and verb are found as usual,
	// and the first parse that would let one run answers with its help.
	helpOnly bool
}

type command struct {
	name string
	// summary is a catalog key, not a sentence: the help screen is translated.
	summary string
	run     func(e *env, fs *flag.FlagSet, args []string) error
}

func commands() []command {
	return []command{
		{name: "add", summary: "cmd.add.summary", run: runAdd},
		{name: "backup", summary: "cmd.backup.summary", run: runBackup},
		{name: "compile", summary: "cmd.compile.summary", run: runCompile},
		{name: "config", summary: "cmd.config.summary", run: runConfig},
		{name: "doctor", summary: "cmd.doctor.summary", run: runDoctor},
		{name: "env", summary: "cmd.env.summary", run: runEnv},
		{name: "identity", summary: "cmd.identity.summary", run: runIdentity},
		{name: "ls", summary: "cmd.ls.summary", run: runList},
		{name: "parse", summary: "cmd.parse.summary", run: runParse},
		{name: "paths", summary: "cmd.paths.summary", run: runPaths},
		{name: "ping", summary: "cmd.ping.summary", run: runPing},
		{name: "profiles", summary: "cmd.profiles.summary", run: runProfiles},
		{name: "proxy", summary: "cmd.proxy.summary", run: runProxy},
		{name: "recover", summary: "cmd.recover.summary", run: runRecover},
		{name: "rename", summary: "cmd.rename.summary", run: runRename},
		{name: "report", summary: "cmd.report.summary", run: runReport},
		{name: "rm", summary: "cmd.rm.summary", run: runRemove},
		{name: "run", summary: "cmd.run.summary", run: runRun},
		{name: "service", summary: "cmd.service.summary", run: runService},
		{name: "show", summary: "cmd.show.summary", run: runShow},
		{name: "status", summary: "cmd.status.summary", run: runStatus},
		{name: "stop", summary: "cmd.stop.summary", run: runStop},
		{name: "subs", summary: "cmd.subs.summary", run: runSubs},
		{name: "ui", summary: "cmd.ui.summary", run: runUI},
		{name: "up", summary: "cmd.up.summary", run: runUp},
		{name: "use", summary: "cmd.use.summary", run: runUse},
		{name: "version", summary: "cmd.version.summary", run: runVersion},
	}
}

func run(args []string, out, errw io.Writer) int {
	cat := i18n.Default
	e := &env{out: out, errw: errw, cat: cat}

	// Global options are accepted before the command name. Anything after it
	// belongs to the command, which registers the same global flags again so
	// `noctis paths --json` and `noctis --json paths` both work.
	rest, showHelp, showVersion, err := parseGlobals(args, e)
	if err != nil {
		return fail(e, usageError{err})
	}
	if showVersion {
		fmt.Fprintln(out, app.Version)
		return exitOK
	}
	if showHelp {
		writeUsage(out, cat)
		return exitOK
	}
	// The interface is the default: `noctis` with no command opens the TUI when
	// stdout is a terminal. Piped or redirected (a script, a `| less`), there is
	// nothing to draw, so the command list is the more useful answer.
	if len(rest) == 0 {
		if !stdoutIsTTY() {
			writeUsage(out, cat)
			return exitOK
		}
		rest = []string{"ui"}
	}

	name, rest := rest[0], rest[1:]
	// `noctis help <command> [verb]` is `noctis <command> [verb] --help`, the
	// form the top-level help points at; `noctis help` alone is the overview.
	if name == "help" {
		if len(rest) == 0 || rest[0] == "help" || strings.HasPrefix(rest[0], "-") {
			writeUsage(out, cat)
			return exitOK
		}
		if len(rest) > 2 {
			return fail(e, usageError{errors.New(cat.T("cli.err.extraArgs", "name", rest[2]))})
		}
		e.helpOnly = true
		name, rest = rest[0], rest[1:]
	}
	var cmd *command
	for _, c := range commands() {
		if c.name == name {
			cmd = &c
			break
		}
	}
	if cmd == nil {
		writeUsage(errw, cat)
		return fail(e, usageError{errors.New(cat.T("cli.err.unknownCmd", "name", name))})
	}

	fs := e.flagSet("noctis " + name)

	e.open = func() (*app.App, error) {
		a, err := app.Open(app.Options{Env: osEnv(), Cat: cat, Locale: e.locale})
		if err == nil && testBroker != nil {
			a.Broker = testBroker
		}
		return a, err
	}
	if err := cmd.run(e, fs, rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeCommandHelp(out, cat, *cmd, e.lastFS)
			return exitOK
		}
		return fail(e, err)
	}
	return exitOK
}

// flagSet is a command's flag set with the global options registered again, so
// `noctis paths --json` and `noctis --json paths` both work, and so do
// `noctis subs ls --json` and `noctis subs --json ls`.
func (e *env) flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are rendered by us, in the catalog's voice
	fs.BoolVar(&e.json, "json", e.json, e.cat.T("cli.opt.json"))
	fs.StringVar(&e.locale, "locale", e.locale, "")
	e.lastFS = fs
	return fs
}

// writeCommandHelp is a command's own help: what it does, how it is called and
// the options its flag set registered, in the catalog's words. Options with no
// description (--locale) are internal and stay off the screen.
func writeCommandHelp(w io.Writer, cat *i18n.Catalog, c command, fs *flag.FlagSet) {
	fmt.Fprintf(w, "%s — %s\n\n", fs.Name(), cat.T(c.summary))
	fmt.Fprintln(w, cat.T("cli.usage.usage"))
	fmt.Fprintf(w, "  %s [options] [arguments]\n", fs.Name())
	var opts []*flag.Flag
	fs.VisitAll(func(f *flag.Flag) {
		if f.Usage != "" {
			opts = append(opts, f)
		}
	})
	if len(opts) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, cat.T("cli.usage.options"))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, f := range opts {
		kind, usage := flag.UnquoteUsage(f)
		name := "--" + f.Name
		if kind != "" {
			name += " " + kind
		}
		if def := f.DefValue; def != "" && def != "false" && def != "0" && def != "[]" {
			usage += " " + cat.T("cli.usage.default", "value", def)
		}
		fmt.Fprintf(tw, "  %s\t%s\n", name, usage)
	}
	_ = tw.Flush()
}

// parseGlobals peels the options that precede the command name. It stops at the
// first argument that is not a flag, which is the command.
func parseGlobals(args []string, e *env) (rest []string, help, version bool, err error) {
	for len(args) > 0 {
		a := args[0]
		if a == "--" {
			return args[1:], false, false, nil
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return args, false, false, nil
		}
		flagName, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch flagName {
		case "h", "help":
			help = true
		case "version", "V":
			version = true
		case "json":
			e.json = true
		case "locale":
			if !hasValue {
				if len(args) < 2 {
					return nil, false, false, fmt.Errorf("--locale needs a value")
				}
				args = args[1:]
				value = args[0]
			}
			e.locale = value
		default:
			return nil, false, false, fmt.Errorf("unknown option %s", a)
		}
		args = args[1:]
	}
	return nil, help, version, nil
}

// errSilent ends a command with a failure exit code without printing another
// line: the command has already said what went wrong, in more detail than one
// summary sentence could.
var errSilent = errors.New("")

func fail(e *env, err error) int {
	var ce codedError
	if errors.As(err, &ce) {
		if ce.err != nil {
			fmt.Fprintf(e.errw, "noctis: %s\n", present.Line(ce.err.Error()))
		}
		return ce.code
	}
	if err != errSilent {
		fmt.Fprintf(e.errw, "noctis: %s\n", present.Line(err.Error()))
	}
	var ue usageError
	if errors.As(err, &ue) {
		return exitUsage
	}
	return exitError
}

func writeUsage(w io.Writer, cat *i18n.Catalog) {
	fmt.Fprintln(w, cat.T("cli.usage.header"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  noctis [options] <command> [arguments]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, cat.T("cli.usage.commands"))
	cmds := commands()
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].name < cmds[j].name })
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range cmds {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, cat.T(c.summary))
	}
	_ = tw.Flush()
	fmt.Fprintln(w)
	fmt.Fprintln(w, cat.T("cli.usage.options"))
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "  --json\t%s\n", cat.T("cli.opt.json"))
	fmt.Fprintf(tw, "  --help\t%s\n", cat.T("cli.opt.help"))
	fmt.Fprintf(tw, "  --version\t%s\n", cat.T("cli.opt.version"))
	_ = tw.Flush()
	fmt.Fprintln(w)
	fmt.Fprintln(w, cat.T("cli.usage.hint"))
}

// parse runs a command's flag set and rejects leftover arguments for the
// commands that take none. A help request is one wherever it stands among the
// arguments (`noctis up x --help`), unless a `--` before it made the rest
// arguments; under `noctis help` nothing runs at all.
func (e *env) parse(fs *flag.FlagSet, args []string, maxArgs int) ([]string, error) {
	if e.helpOnly {
		return nil, usageError{flag.ErrHelp}
	}
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	if askedForHelp(args, fs.Args()) {
		return nil, usageError{flag.ErrHelp}
	}
	if fs.NArg() > maxArgs {
		return nil, usageError{errors.New(e.cat.T("cli.err.extraArgs", "name", fs.Arg(maxArgs)))}
	}
	return fs.Args(), nil
}

// parseVerbs is parse for a command whose first argument is a verb: the rest
// belongs to the verb, whose own parse answers a help request, so its help is
// the verb's.
func (e *env) parseVerbs(fs *flag.FlagSet, args []string) ([]string, error) {
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	if e.helpOnly && fs.NArg() == 0 {
		return nil, usageError{flag.ErrHelp}
	}
	return fs.Args(), nil
}

// parseThrough is parse for `run`, whose arguments are another program's: a
// --help among them is that program's.
func (e *env) parseThrough(fs *flag.FlagSet, args []string) ([]string, error) {
	if e.helpOnly {
		return nil, usageError{flag.ErrHelp}
	}
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	return fs.Args(), nil
}

// askedForHelp reports a help flag among the positional arguments the flag set
// left (it stops at the first one), up to a `--`. When a `--` ended the flags
// themselves, everything after it is an argument.
func askedForHelp(args, rest []string) bool {
	if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
		return false
	}
	for _, a := range rest {
		switch a {
		case "--":
			return false
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// emitLine writes one NDJSON line: the shape a watcher of `up --json` reads.
func emitLine(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}

// emit writes a value as indented JSON. Every --json answer goes through here,
// so the shape on stdout is one encoder's output and not a per-command format.
func emit(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
