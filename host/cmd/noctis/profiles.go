package main

import (
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/present"
)

// noctis profiles <list|show|edit|select|create|fork|export|import|remove>:
// the routing profiles
// and which one is active. Selection and lifecycle live in internal/app, so the
// profile picked here is the one the TUI and a session run with.
func runProfiles(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || rest[0] == "list" {
		return profilesList(e, e.flagSet("noctis profiles list"), dropVerb(rest, "list"))
	}
	switch rest[0] {
	case "show":
		return profilesShow(e, e.flagSet("noctis profiles show"), rest[1:])
	case "edit":
		return profilesEdit(e, e.flagSet("noctis profiles edit"), rest[1:])
	case "select":
		return profilesSelect(e, e.flagSet("noctis profiles select"), rest[1:])
	case "create":
		return profilesCreate(e, e.flagSet("noctis profiles create"), rest[1:])
	case "fork":
		return profilesFork(e, e.flagSet("noctis profiles fork"), rest[1:])
	case "export":
		return profilesExport(e, e.flagSet("noctis profiles export"), rest[1:])
	case "import":
		return profilesImport(e, e.flagSet("noctis profiles import"), rest[1:])
	case "remove":
		return profilesRemove(e, e.flagSet("noctis profiles remove"), rest[1:])
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.unknownVerb", "name", rest[0]))}
	}
}

// dropVerb removes a leading verb so its own flag set sees only options.
func dropVerb(rest []string, verb string) []string {
	if len(rest) > 0 && rest[0] == verb {
		return rest[1:]
	}
	return rest
}

func profilesList(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	list, err := a.ListProfiles()
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, list)
	}
	if len(list) == 0 {
		_, err := fmt.Fprintln(e.out, e.cat.T("profiles.empty"))
		return err
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, p := range list {
		mark := " "
		if p.Active {
			mark = "*"
		}
		if _, err := fmt.Fprintf(tw, "%s %s\t%s\t%s\t%s\n", mark, short(p.ID), present.Line(p.Name), present.Line(p.Source), e.cat.N("profiles.rules", p.Rules)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func profilesShow(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.showNeedRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	d, err := a.ShowProfile(rest[0])
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, d)
	}
	return writeProfileDetail(e, d)
}

func writeProfileDetail(e *env, d app.ProfileDetail) error {
	active := ""
	if d.Active {
		active = " " + e.cat.T("profiles.active")
	}
	lines := []string{e.cat.T("profiles.header", "name", present.Line(d.Name), "id", short(d.ID), "source", present.Line(d.Source)) + active}
	if d.ForkedFrom != "" {
		lines = append(lines, "  "+e.cat.T("profiles.forkedFrom", "id", short(d.ForkedFrom)))
	}
	if d.Subscription != "" {
		lines = append(lines, "  "+e.cat.T("profiles.fromSub", "name", present.Line(d.Subscription)))
	}
	buckets := []struct {
		key   string
		items []string
	}{
		{"profiles.bucket.proxyDomains", d.ProxyDomains},
		{"profiles.bucket.directDomains", d.DirectDomains},
		{"profiles.bucket.blockDomains", d.BlockDomains},
		{"profiles.bucket.proxyGeosite", d.ProxyGeosite},
		{"profiles.bucket.directGeosite", d.DirectGeosite},
		{"profiles.bucket.blockGeosite", d.BlockGeosite},
		{"profiles.bucket.proxyGeoip", d.ProxyGeoIP},
		{"profiles.bucket.directGeoip", d.DirectGeoIP},
		{"profiles.bucket.blockGeoip", d.BlockGeoIP},
	}
	any := false
	for _, b := range buckets {
		if len(b.items) == 0 {
			continue
		}
		any = true
		lines = append(lines, fmt.Sprintf("  %s: %s", e.cat.T(b.key), present.Line(joinList(b.items))))
	}
	if !any {
		lines = append(lines, "  "+e.cat.T("profiles.noRules"))
	}
	if d.Final != "" {
		lines = append(lines, "  "+e.cat.T("profiles.final", "final", present.Line(d.Final)))
	}
	if d.RuleOrder != "" {
		lines = append(lines, "  "+e.cat.T("profiles.order", "order", d.RuleOrder))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(e.out, line); err != nil {
			return err
		}
	}
	return nil
}

func profilesSelect(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.selectNeedRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	// `select none` clears the active profile and returns to the earlier mode.
	if rest[0] == "none" {
		if err := a.ClearProfile(); err != nil {
			return err
		}
		if e.json {
			return emit(e.out, map[string]any{"active": nil})
		}
		_, err := fmt.Fprintln(e.out, e.cat.T("profiles.cleared"))
		return err
	}
	p, err := a.SelectProfile(rest[0])
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, p)
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("profiles.selected", "name", present.Line(p.Name)))
	return err
}

func profilesCreate(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.createNeedName"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	p, err := a.CreateProfile(rest[0])
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, p)
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("profiles.created", "name", present.Line(p.Name), "id", short(p.ID)))
	return err
}

func profilesFork(e *env, fs *flag.FlagSet, args []string) error {
	name := fs.String("name", "", e.cat.T("cli.opt.profileForkName"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.forkNeedRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	p, err := a.ForkProfile(rest[0], *name)
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, p)
	}
	_, err = fmt.Fprintln(e.out, e.cat.T("profiles.forked", "name", present.Line(p.Name), "id", short(p.ID)))
	return err
}

func profilesRemove(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parse(fs, args, len(args))
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.profiles.removeNeedRef"))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	removed, err := a.RemoveProfiles(rest)
	if err != nil {
		return profilesError(err)
	}
	if e.json {
		return emit(e.out, removed)
	}
	for _, p := range removed {
		if _, err := fmt.Fprintln(e.out, e.cat.T("profiles.removed", "name", present.Line(p.Name))); err != nil {
			return err
		}
	}
	return nil
}

// profilesError maps a user's mistake — a name already taken, an empty name —
// onto a usage exit. A ref that matches nothing or several keeps exit 1, the
// way a server ref does.
func profilesError(err error) error {
	if errors.Is(err, app.ErrDuplicateName) || errors.Is(err, app.ErrEmptyName) {
		return usageError{err}
	}
	return err
}
