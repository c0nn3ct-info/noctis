package systemproxy

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// The Linux backend drives GNOME's GSettings proxy keys
// (org.gnome.system.proxy). Unlike macOS, GNOME's proxy is a single
// session-wide setting, not one per network service, so the baseline is a single
// service — the user's GNOME session — and it needs no elevation (§4.3). KDE's
// KConfig is a separate qualification; a desktop without the GSettings schema
// reads as unsupported rather than being driven blind.

// defaultGSettings runs gsettings. A test points NOCTIS_GSETTINGS at a fake, so
// `up --system 2` mutates a table, not the session.
var defaultGSettings Runner = func(ctx context.Context, args ...string) ([]byte, error) {
	bin := os.Getenv("NOCTIS_GSETTINGS")
	if bin == "" {
		bin = "gsettings"
	}
	return exec.CommandContext(ctx, bin, args...).CombinedOutput()
}

type linuxBackend struct {
	run Runner
	// dconf reports whether GSettings writes to dconf here (hasDconf); nil
	// skips the check, for tests that fake the whole session.
	dconf func() bool
}

// hasDconf reports whether GSettings on this machine writes to dconf, the store
// a desktop session's programs read the proxy from. Without dconf's GIO module
// GLib falls back to a keyfile (or memory) that no other program reads: a
// server with the schema package installed but no desktop, Fedora Server's
// default. GSETTINGS_BACKEND names the backend outright.
func hasDconf(getenv func(string) string, glob func(string) ([]string, error)) bool {
	if b := getenv("GSETTINGS_BACKEND"); b != "" && b != "dconf" {
		return false
	}
	var dirs []string
	// Linux paths, read on linux only: slash-joined and colon-separated as GIO
	// reads them, whatever this binary was built for.
	for _, v := range []string{getenv("GIO_MODULE_DIR"), getenv("GIO_EXTRA_MODULES")} {
		dirs = append(dirs, strings.Split(v, ":")...)
	}
	dirs = append(dirs, "/usr/lib64/gio/modules", "/usr/lib/gio/modules", "/usr/lib/*/gio/modules",
		"/usr/local/lib*/gio/modules", "/usr/local/lib/*/gio/modules", "/run/current-system/sw/lib/gio/modules")
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if m, _ := glob(path.Join(d, "libdconfsettings.so")); len(m) > 0 {
			return true
		}
	}
	return false
}

// gnomeService is the one service a GNOME baseline carries: the session's own
// proxy settings, machine-user-wide.
const gnomeService = "GNOME"

const (
	proxySchema = "org.gnome.system.proxy"
	httpSchema  = "org.gnome.system.proxy.http"
	httpsSchema = "org.gnome.system.proxy.https"
	socksSchema = "org.gnome.system.proxy.socks"
)

func (l *linuxBackend) Capabilities(ctx context.Context) Capabilities {
	caps := Capabilities{Backend: "gsettings", Scope: "GNOME session (this user)", PerUser: true}
	// Reading the mode proves gsettings runs and the schema is installed; it
	// changes nothing. A desktop without the schema (KDE, a bare WM) fails here.
	if _, err := l.run(ctx, "get", proxySchema, "mode"); err != nil {
		caps.Reason = "gsettings has no " + proxySchema + " schema; this desktop is not supported (use mode 0 or `noctis run`)"
		return caps
	}
	if l.dconf != nil && !l.dconf() {
		caps.Reason = "GSettings here keeps its settings in a file no program reads (no dconf: a machine without a desktop session); use mode 0 or `noctis run`"
		return caps
	}
	caps.Supported = true
	return caps
}

// get reads one key, trimmed of the trailing newline gsettings prints.
func (l *linuxBackend) get(ctx context.Context, schema, key string) (string, error) {
	out, err := l.run(ctx, "get", schema, key)
	if err != nil {
		return "", fmt.Errorf("gsettings get %s %s: %w", schema, key, cmdError(err, out))
	}
	return strings.TrimSpace(string(out)), nil
}

// ReadBaseline reads the one GNOME service.
func (l *linuxBackend) ReadBaseline(ctx context.Context) (*Baseline, error) {
	svc, err := l.ReadService(ctx, gnomeService)
	if err != nil {
		return nil, err
	}
	return &Baseline{Services: []Service{svc}}, nil
}

// ReadService reads the whole GNOME proxy state into one Service. The mode key
// governs which proxies are live, so per-proxy Enabled is derived from it.
func (l *linuxBackend) ReadService(ctx context.Context, _ string) (Service, error) {
	svc := Service{Name: gnomeService, ID: "gnome"}
	modeRaw, err := l.get(ctx, proxySchema, "mode")
	if err != nil {
		return svc, err
	}
	mode := gsUnquote(modeRaw)
	manual := mode == "manual"
	if svc.Web, err = l.readProxy(ctx, httpSchema, manual); err != nil {
		return svc, err
	}
	if svc.SecureWeb, err = l.readProxy(ctx, httpsSchema, manual); err != nil {
		return svc, err
	}
	if svc.SOCKS, err = l.readProxy(ctx, socksSchema, manual); err != nil {
		return svc, err
	}
	url, err := l.get(ctx, proxySchema, "autoconfig-url")
	if err != nil {
		return svc, err
	}
	svc.PACURL = gsUnquote(url)
	svc.PACEnabled = mode == "auto" && svc.PACURL != ""
	// An "auto" mode with no PAC URL is WPAD auto-discovery.
	svc.AutoDiscovery = mode == "auto" && svc.PACURL == ""
	ign, err := l.get(ctx, proxySchema, "ignore-hosts")
	if err != nil {
		return svc, err
	}
	svc.Bypass = gsParseArray(ign)
	return svc, nil
}

// readProxy reads one proxy schema's host and port. A proxy is enabled when the
// session is in manual mode and it has a host.
func (l *linuxBackend) readProxy(ctx context.Context, schema string, manual bool) (Proxy, error) {
	host, err := l.get(ctx, schema, "host")
	if err != nil {
		return Proxy{}, err
	}
	host = gsUnquote(host)
	portStr, err := l.get(ctx, schema, "port")
	if err != nil {
		return Proxy{}, err
	}
	port, _ := strconv.Atoi(strings.TrimSpace(portStr))
	return Proxy{Server: host, Port: port, Enabled: manual && host != ""}, nil
}

// Desired points web and secure web at the HTTP listener and turns the session
// to manual; SOCKS is left as it was, PAC and auto-discovery go off while a
// manual proxy is set, and loopback plus any extra bypass are merged in.
func (l *linuxBackend) Desired(baseline *Baseline, intent Intent) []Service {
	var base Service
	if baseline != nil && len(baseline.Services) > 0 {
		base = baseline.Services[0]
	}
	next := base
	next.Name, next.ID = gnomeService, "gnome"
	proxy := Proxy{Server: intent.HTTPHost, Port: intent.HTTPPort, Enabled: true}
	next.Web, next.SecureWeb = proxy, proxy
	next.PACEnabled, next.AutoDiscovery, next.PACURL = false, false, ""
	next.Bypass = mergeBypass(base.Bypass, append([]string{"localhost", loopbackBypass, "::1"}, intent.ExtraBypass...))
	return []Service{next}
}

// ApplyService writes the session to want (manual proxy) and reads it back.
func (l *linuxBackend) ApplyService(ctx context.Context, want Service) (Service, error) {
	return l.write(ctx, want, true)
}

// RestoreService writes the session back to a baseline, mode and all.
func (l *linuxBackend) RestoreService(ctx context.Context, want Service) (Service, error) {
	return l.write(ctx, want, false)
}

// write sets the mode and keys for want and reads back. applying is true for a
// mode-2 apply (manual, PAC off, SOCKS left alone) and false for a restore
// (every key put back, including SOCKS and the PAC URL).
func (l *linuxBackend) write(ctx context.Context, want Service, applying bool) (Service, error) {
	steps := [][]string{
		{"set", proxySchema, "mode", modeOf(want)},
		{"set", httpSchema, "host", gsQuote(want.Web.Server)},
		{"set", httpSchema, "port", strconv.Itoa(want.Web.Port)},
		{"set", httpsSchema, "host", gsQuote(want.SecureWeb.Server)},
		{"set", httpsSchema, "port", strconv.Itoa(want.SecureWeb.Port)},
	}
	if !applying {
		steps = append(steps,
			[]string{"set", socksSchema, "host", gsQuote(want.SOCKS.Server)},
			[]string{"set", socksSchema, "port", strconv.Itoa(want.SOCKS.Port)},
			[]string{"set", proxySchema, "autoconfig-url", gsQuote(want.PACURL)},
		)
	}
	steps = append(steps, []string{"set", proxySchema, "ignore-hosts", gsArrayLiteral(want.Bypass)})
	for _, args := range steps {
		if out, err := l.run(ctx, args...); err != nil {
			return Service{}, fmt.Errorf("gsettings %s %s: %w", args[1], args[2], cmdError(err, out))
		}
	}
	return l.ReadService(ctx, want.Name)
}

// modeOf is the GNOME proxy mode a service wants: manual when any proxy is on,
// auto when a PAC or auto-discovery is set, none otherwise.
func modeOf(s Service) string {
	switch {
	case s.Web.Enabled || s.SecureWeb.Enabled || s.SOCKS.Enabled:
		return "manual"
	case s.PACEnabled || s.AutoDiscovery:
		return "auto"
	}
	return "none"
}

// gsUnquote strips the single quotes GSettings prints around a string value; a
// non-string value (an int, "false") is returned unchanged.
func gsUnquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}

// gsQuote writes a string value in GVariant form for gsettings set.
func gsQuote(s string) string { return "'" + s + "'" }

// gsParseArray parses GSettings' array-of-string form, "['a', 'b']" or "@as []".
func gsParseArray(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@as ")
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(inner, ",") {
		if v := gsUnquote(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// gsArrayLiteral writes []string in GVariant form for gsettings set.
func gsArrayLiteral(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = gsQuote(it)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
