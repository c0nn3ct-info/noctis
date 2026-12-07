package main

import (
	"flag"
	"fmt"

	"noctis/internal/app"
)

// noctis identity <show|adopt|generate>: the device id a panel keys its device
// slot on. Rotating it can cost a slot, so every change here is deliberate
// (§3.9): `show` reads, `adopt` takes an id from elsewhere, `generate` makes a
// fresh one on purpose.
func runIdentity(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || rest[0] == "show" {
		return identityShow(e, e.flagSet("noctis identity show"), afterShow(rest))
	}
	switch rest[0] {
	case "adopt":
		return identityAdopt(e, e.flagSet("noctis identity adopt"), rest[1:])
	case "generate":
		return identityGenerate(e, e.flagSet("noctis identity generate"), rest[1:])
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.identity.unknownVerb", "name", rest[0]))}
	}
}

// afterShow drops a leading "show" so its own flag set sees only options.
func afterShow(rest []string) []string {
	if len(rest) > 0 && rest[0] == "show" {
		return rest[1:]
	}
	return rest
}

func identityShow(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	info, err := a.Identity()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, info)
	}
	return writeIdentity(e, info)
}

func identityAdopt(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.identity.adoptNeedID"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	info, err := a.AdoptIdentity(rest[0])
	if err != nil {
		return configError(err)
	}
	if e.json {
		return emit(e.out, info)
	}
	return writeIdentity(e, info)
}

func identityGenerate(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	info, err := a.GenerateIdentity()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, info)
	}
	return writeIdentity(e, info)
}

func writeIdentity(e *env, info app.IdentityInfo) error {
	if info.ClientHWID == "" {
		_, err := fmt.Fprintln(e.out, e.cat.T("identity.none"))
		return err
	}
	_, err := fmt.Fprintln(e.out, e.cat.T("identity.line", "hwid", info.ClientHWID, "source", info.Source))
	return err
}
