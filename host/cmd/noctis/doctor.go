package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"noctis/internal/app"
	"noctis/internal/broker/tun"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/privileged"
	"noctis/internal/service"
)

// noctis doctor: what this machine can run. Read-only.
func runDoctor(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.open()
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	d, err := a.Doctor(ctx)
	if err != nil {
		return err
	}
	if e.json {
		return emit(e.out, d)
	}
	fmt.Fprintf(e.out, "noctis %s · %s\n\n", d.Version, d.Platform)
	fmt.Fprintln(e.out, e.cat.T("doctor.cores"))
	for _, c := range d.Cores {
		switch {
		case !c.Available:
			fmt.Fprintf(e.out, "  %s\n", e.cat.T("doctor.core.missing", "id", c.ID, "error", present.Line(c.Error)))
		case c.Version == "":
			fmt.Fprintf(e.out, "  %s\n", e.cat.T("doctor.core.noVer", "id", c.ID, "error", present.Line(c.Error), "path", present.Line(c.Path)))
		default:
			fmt.Fprintf(e.out, "  %s\n", e.cat.T("doctor.core.found", "id", c.ID, "version", present.Line(c.Version), "path", present.Line(c.Path)))
		}
	}
	fmt.Fprintf(e.out, "  %s\n\n", e.cat.T("doctor.preferred", "core", d.Preferred))

	// The privileged component gates mode 3, so its state is said plainly here
	// rather than being learned from a refused connect.
	fmt.Fprintln(e.out, e.cat.T("doctor.privileged"))
	fmt.Fprintf(e.out, "  %s\n", privilegedLine(e.cat, strings.SplitN(d.Platform, "-", 2)[0], d.Privileged))
	if d.Privileged.StrandedCapture && d.Privileged.UnsupportedOS == "" {
		fmt.Fprintf(e.out, "  %s\n", strandedHint(e.cat, d.Platform))
	}
	if l := bootNoticeLine(e.cat, d.Privileged); l != "" {
		fmt.Fprintf(e.out, "  %s\n", l)
	}
	fmt.Fprintln(e.out)
	if d.Linux != nil {
		for _, l := range linuxBlock(e.cat, d.Linux) {
			fmt.Fprintln(e.out, l)
		}
		fmt.Fprintln(e.out)
	}
	if d.Windows != nil {
		for _, l := range windowsBlock(e.cat, d.Windows) {
			fmt.Fprintln(e.out, l)
		}
		fmt.Fprintln(e.out)
	}

	fmt.Fprintln(e.out, e.cat.T("doctor.roots"))
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	for _, r := range d.Roots {
		fmt.Fprintf(tw, "  %s\t%s\n", present.Line(r.Name), present.Line(r.Path))
	}
	return tw.Flush()
}

// privilegedLine is what the diagnostic says about the component. Rendering is
// separated from writing because the installed case cannot be produced on a
// machine that has no component installed — it is proved here instead.
func privilegedLine(cat *i18n.Catalog, goos string, p app.PrivilegedStatus) string {
	if p.UnsupportedOS != "" {
		return cat.T("doctor.privileged.unsupported", "os", p.UnsupportedOS)
	}
	if p.Endpoint != "" {
		// A running service too old to name its build reads as before.
		if key, ok := serviceStateKeys[p.Service.State]; ok && (p.Service.State != app.ServiceRunning || p.Service.Build != "") {
			s := p.Service
			if s.State == app.ServiceDisabled {
				switch goos {
				case "linux":
					key = "service.state.disabledLinux"
				case "windows":
					key = "service.state.disabledWindows"
				}
			}
			return cat.T(key, "endpoint", p.Endpoint, "version", present.Line(s.Version),
				"build", present.Line(s.Build), "reason", present.Line(s.Reason))
		}
	}
	switch {
	case p.Installed:
		return cat.T("doctor.privileged.ok", "endpoint", p.Endpoint)
	case p.Endpoint == "":
		return cat.T("doctor.privileged.noPlace")
	}
	return cat.T("doctor.privileged.absent", "reason", p.Reason)
}

// strandedHint is the way out by hand for the platform; the platform is
// "<goos>-<arch>".
func strandedHint(cat *i18n.Catalog, platform string) string {
	switch {
	case strings.HasPrefix(platform, "linux-"):
		return cat.T("doctor.privileged.strandedLinux", "command", service.UnblockCommandFor("linux"))
	case strings.HasPrefix(platform, "windows-"):
		return cat.T("doctor.privileged.strandedWindows", "command", service.UnblockCommandFor("windows"))
	}
	return cat.T("doctor.privileged.stranded")
}

// windowsBlock is the lines about what mode 3 on Windows depends on.
func windowsBlock(cat *i18n.Catalog, f *app.WindowsFacts) []string {
	out := []string{cat.T("doctor.windows")}
	if f.BFE == "running" {
		out = append(out, "  "+cat.T("doctor.windows.bfe"))
	} else {
		out = append(out, "  "+cat.T("doctor.windows.bfeDown", "state", present.Line(f.BFE)))
	}
	out = append(out, "  "+cat.T("doctor.windows.service", "state", present.Line(f.Service)))
	switch {
	case f.Filters != nil && *f.Filters == 0:
		out = append(out, "  "+cat.T("doctor.windows.filtersNone"))
	case f.Filters != nil:
		out = append(out, "  "+cat.T("doctor.windows.filters", "count", strconv.Itoa(*f.Filters)))
	case f.FiltersDenied:
		out = append(out, "  "+cat.T("doctor.windows.filtersDenied"))
	default:
		out = append(out, "  "+cat.T("doctor.windows.filtersError", "error", present.Line(f.FiltersError)))
	}
	if f.Adapter {
		out = append(out, "  "+cat.T("doctor.windows.adapter", "name", tun.CaptureIface))
	} else {
		out = append(out, "  "+cat.T("doctor.windows.adapterNone", "name", tun.CaptureIface))
	}
	if f.IPv6Off {
		out = append(out, "  "+cat.T("doctor.windows.ipv6Off"))
	}
	return out
}

// linuxBlock is the lines about what mode 3 on linux depends on.
func linuxBlock(cat *i18n.Catalog, f *app.LinuxFacts) []string {
	out := []string{cat.T("doctor.linux")}
	if f.NFT != "" {
		out = append(out, "  "+cat.T("doctor.linux.nft", "path", present.Line(f.NFT)))
	} else {
		out = append(out, "  "+cat.T("doctor.linux.nftMissing"))
	}
	if f.Systemd {
		out = append(out, "  "+cat.T("doctor.linux.systemd"))
	} else {
		out = append(out, "  "+cat.T("doctor.linux.systemdMissing"))
	}
	if len(f.ForeignRules) == 0 {
		out = append(out, "  "+cat.T("doctor.linux.rulesNone"))
	} else {
		tables := make([]string, len(f.ForeignRules))
		for i, t := range f.ForeignRules {
			tables[i] = present.Line(t)
		}
		out = append(out, "  "+cat.T("doctor.linux.rulesForeign", "tables", strings.Join(tables, ", ")))
	}
	switch f.Networkd {
	case "kept":
		out = append(out, "  "+cat.T("doctor.linux.networkdKept", "path", privileged.NetworkdDropIn))
	case "missing":
		out = append(out, "  "+cat.T("doctor.linux.networkdMissing"))
	}
	if f.Docker {
		out = append(out, "  "+cat.T("doctor.linux.docker"))
	}
	return out
}

var _ = app.Version

// serviceStateKeys is the line for each state of the installed service.
var serviceStateKeys = map[app.ServiceState]string{
	app.ServiceRunning:  "service.state.running",
	app.ServiceAbsent:   "service.state.absent",
	app.ServiceStopped:  "service.state.stopped",
	app.ServiceDisabled: "service.state.disabled",
	app.ServiceOutdated: "service.state.outdated",
	app.ServiceNotOwner: "service.state.notOwner",
}

// bootNoticeLine is the service's word that the network was up before its
// filter at the last boot, or "" when it said nothing.
func bootNoticeLine(cat *i18n.Catalog, p app.PrivilegedStatus) string {
	if p.Service.BootNotice == "" {
		return ""
	}
	return cat.T("doctor.bootNotice", "notice", present.Line(p.Service.BootNotice))
}
