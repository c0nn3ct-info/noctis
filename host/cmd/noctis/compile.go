package main

import (
	"flag"
	"fmt"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/present"
)

// noctis compile REF: the config the session would hand the core, without
// starting it. Credentials are placeholders unless --include-secrets, so the
// output can go straight into a bug report.
func runCompile(e *env, fs *flag.FlagSet, args []string) error {
	core := fs.String("core", "", e.cat.T("cli.opt.compileCore"))
	legacy := fs.Bool("legacy", false, e.cat.T("cli.opt.compileLegacy"))
	mode := fs.String("mode", "", e.cat.T("cli.opt.compileMode"))
	profile := fs.String("profile", "", e.cat.T("cli.opt.compileProfile"))
	port := fs.Int("port", 0, e.cat.T("cli.opt.compilePort"))
	httpPort := fs.Int("http-port", 0, e.cat.T("cli.opt.compileHTTPPort"))
	bind := fs.String("bind", "", e.cat.T("cli.opt.compileBind"))
	secrets := fs.Bool("include-secrets", false, e.cat.T("cli.opt.compileSecrets"))
	rest, err := e.parse(fs, args, 1)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.compile.needRef"))}
	}
	switch *mode {
	case "", "global", "rules", "direct":
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.compile.badMode", "mode", *mode))}
	}
	switch *core {
	case "", "sing-box", "xray", "mihomo":
	default:
		return usageError{fmt.Errorf("%s", e.cat.T("cmd.compile.badCore", "core", *core))}
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	result, err := a.Compile(app.CompileInput{
		Ref: rest[0], Core: domain.Core(*core), Legacy: *legacy, Mode: domain.RoutingMode(*mode), Profile: *profile,
		Port: *port, HTTPPort: *httpPort, BindInterface: *bind, IncludeSecrets: *secrets,
	})
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, result)
	}
	// The config on stdout, everything about it on stderr, so the config can
	// be redirected into a file on its own.
	fmt.Fprintln(e.errw, e.cat.T("compile.header", "server", present.Line(result.Server), "core", result.Core, "variant", result.Variant, "mode", result.Mode))
	if result.Profile != "" {
		fmt.Fprintln(e.errw, e.cat.T("compile.profile", "name", present.Line(result.Profile)))
	}
	for _, ep := range result.Endpoints {
		fmt.Fprintf(e.errw, "  %s %s://%s\n", ep.Tag, ep.Kind, domain.JoinHostPort(ep.Listen, ep.Port))
	}
	for _, w := range result.Warnings {
		fmt.Fprintf(e.errw, "  %s %s\n", e.cat.T("compile.warning"), present.Line(w))
	}
	if result.Redacted {
		fmt.Fprintln(e.errw, e.cat.T("compile.redacted"))
	}
	_, err = fmt.Fprint(e.out, result.Config)
	return err
}
