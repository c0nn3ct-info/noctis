package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"noctis/internal/app"
)

// stringList is a repeatable string flag: each occurrence appends, so
// `--add-proxy a --add-proxy b` collects both.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// noctis profiles edit <ref>: rename a profile, set its final action and rule
// order, and add or remove rules. A rule value is a domain, or `geosite:<name>`
// or `geoip:<name>` for a category. Nothing is written unless a change is asked
// for, and a bad value writes nothing at all.
func profilesEdit(e *env, fs *flag.FlagSet, args []string) error {
	name := fs.String("name", "", e.cat.T("cli.opt.profileEditName"))
	final := fs.String("final", "", e.cat.T("cli.opt.profileFinal"))
	order := fs.String("order", "", e.cat.T("cli.opt.profileOrder"))
	var addProxy, rmProxy, addDirect, rmDirect, addBlock, rmBlock stringList
	fs.Var(&addProxy, "add-proxy", e.cat.T("cli.opt.profileAddProxy"))
	fs.Var(&rmProxy, "rm-proxy", e.cat.T("cli.opt.profileRmProxy"))
	fs.Var(&addDirect, "add-direct", e.cat.T("cli.opt.profileAddDirect"))
	fs.Var(&rmDirect, "rm-direct", e.cat.T("cli.opt.profileRmDirect"))
	fs.Var(&addBlock, "add-block", e.cat.T("cli.opt.profileAddBlock"))
	fs.Var(&rmBlock, "rm-block", e.cat.T("cli.opt.profileRmBlock"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.editNeedRef"))}
	}

	in := app.EditProfileInput{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "name":
			in.Name = name
		case "final":
			in.Final = final
		case "order":
			in.Order = order
		}
	})
	for bucket, adds := range map[string]stringList{"proxy": addProxy, "direct": addDirect, "block": addBlock} {
		for _, tok := range adds {
			in.Rules = append(in.Rules, ruleEdit(bucket, tok, false))
		}
	}
	for bucket, rms := range map[string]stringList{"proxy": rmProxy, "direct": rmDirect, "block": rmBlock} {
		for _, tok := range rms {
			in.Rules = append(in.Rules, ruleEdit(bucket, tok, true))
		}
	}

	a, err := e.open()
	if err != nil {
		return err
	}
	d, err := a.EditProfile(rest[0], in)
	if err != nil {
		return profilesEditError(err)
	}
	if e.json {
		return emit(e.out, d)
	}
	return writeProfileDetail(e, d)
}

// ruleEdit reads a rule token: a bare domain, or `geosite:<name>` / `geoip:<name>`.
func ruleEdit(bucket, tok string, remove bool) app.RuleEdit {
	kind := "domain"
	if v, ok := strings.CutPrefix(tok, "geosite:"); ok {
		kind, tok = "geosite", v
	} else if v, ok := strings.CutPrefix(tok, "geoip:"); ok {
		kind, tok = "geoip", v
	}
	return app.RuleEdit{Bucket: bucket, Kind: kind, Value: strings.TrimSpace(tok), Remove: remove}
}

// profilesEditError maps a bad edit — a value a field will not take, an empty
// change, a name already used — onto a usage exit; a missing profile keeps
// exit 1, as elsewhere.
func profilesEditError(err error) error {
	for _, bad := range []error{
		app.ErrBadBucket, app.ErrBadKind, app.ErrBadFinal, app.ErrBadOrder,
		app.ErrEmptyRule, app.ErrNothingToDo,
	} {
		if errors.Is(err, bad) {
			return usageError{err}
		}
	}
	return profilesError(err)
}
