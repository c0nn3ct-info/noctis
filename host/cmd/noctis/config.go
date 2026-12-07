package main

import (
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"

	"noctis/internal/app"
)

// noctis config <get|set|effective>: the durable preferences, read and written
// by name. Bare `config` prints the effective table. Every value the store
// keeps is here, so the TUI's settings screen and this command cannot drift.
//
// Each verb re-parses with its own flag set, so `config get --json theme` and
// `config --json get theme` both work, the way the rest of the CLI does.
func runConfig(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || rest[0] == "effective" {
		return configEffective(e, e.flagSet("noctis config effective"), afterVerb(rest))
	}
	switch rest[0] {
	case "get":
		return configGet(e, e.flagSet("noctis config get"), rest[1:])
	case "set":
		return configSet(e, e.flagSet("noctis config set"), rest[1:])
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.config.unknownVerb", "name", rest[0]))}
	}
}

// afterVerb drops a leading "effective" so its own flag set sees only options.
func afterVerb(rest []string) []string {
	if len(rest) > 0 && rest[0] == "effective" {
		return rest[1:]
	}
	return rest
}

func configEffective(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	entries, err := a.EffectiveConfig()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, entries)
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, en := range entries {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", en.Name, en.Value, en.Help); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func configGet(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.config.getNeedName"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	v, err := a.GetConfig(rest[0])
	if err != nil {
		return configError(err)
	}
	if e.json {
		return emit(e.out, map[string]string{"name": rest[0], "value": v})
	}
	_, err = fmt.Fprintln(e.out, v)
	return err
}

func configSet(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 2)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.config.setNeedPair"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	v, err := a.SetConfig(rest[0], rest[1])
	if err != nil {
		return configError(err)
	}
	if e.json {
		return emit(e.out, map[string]string{"name": rest[0], "value": v})
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("config.set", "name", rest[0], "value", v))
	return err
}

// configError maps a user's mistake — an unknown name, a value a setting will
// not take, a malformed device id — onto a usage exit, so a typo is a 2 and
// not a 1. A store failure keeps its own code.
func configError(err error) error {
	if errors.Is(err, app.ErrUnknownSetting) || errors.Is(err, app.ErrBadValue) || errors.Is(err, app.ErrBadHWID) {
		return usageError{err}
	}
	return err
}
