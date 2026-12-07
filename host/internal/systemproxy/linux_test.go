package systemproxy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"runtime"
	"strings"
	"testing"
)

// fakeGSettings is an in-memory GNOME proxy: a table of key -> GVariant text
// that answers `get` and applies `set`, so the backend runs end to end without a
// session.
type fakeGSettings struct {
	values   map[string]string
	calls    [][]string
	noSchema bool
	failOn   func(args []string) ([]byte, error)
}

func newFakeGSettings() *fakeGSettings {
	return &fakeGSettings{values: map[string]string{
		"org.gnome.system.proxy mode":           "'none'",
		"org.gnome.system.proxy autoconfig-url": "''",
		"org.gnome.system.proxy ignore-hosts":   "['localhost', '127.0.0.0/8', '::1']",
		"org.gnome.system.proxy.http host":      "''",
		"org.gnome.system.proxy.http port":      "0",
		"org.gnome.system.proxy.https host":     "''",
		"org.gnome.system.proxy.https port":     "0",
		"org.gnome.system.proxy.socks host":     "''",
		"org.gnome.system.proxy.socks port":     "0",
	}}
}

func (f *fakeGSettings) run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if f.failOn != nil {
		if out, err := f.failOn(args); out != nil || err != nil {
			return out, err
		}
	}
	switch args[0] {
	case "get":
		if f.noSchema {
			return nil, errors.New("No such schema “org.gnome.system.proxy”")
		}
		key := args[1] + " " + args[2]
		v, ok := f.values[key]
		if !ok {
			return nil, fmt.Errorf("no such key %s", key)
		}
		return []byte(v + "\n"), nil
	case "set":
		f.values[args[1]+" "+args[2]] = args[3]
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected gsettings %v", args)
}

func (f *fakeGSettings) did(want ...string) bool {
	for _, c := range f.calls {
		if strings.Join(c, " ") == strings.Join(want, " ") {
			return true
		}
	}
	return false
}

func linuxWith(f *fakeGSettings) *linuxBackend { return &linuxBackend{run: f.run} }

func TestLinuxCapabilities(t *testing.T) {
	ctx := context.Background()
	if caps := linuxWith(newFakeGSettings()).Capabilities(ctx); !caps.Supported || caps.Backend != "gsettings" || caps.Scope == "" {
		t.Errorf("supported caps = %+v", caps)
	}
	f := newFakeGSettings()
	f.noSchema = true
	if caps := linuxWith(f).Capabilities(ctx); caps.Supported || !strings.Contains(caps.Reason, "not supported") {
		t.Errorf("unsupported caps = %+v", caps)
	}
}

func TestLinuxReadBaselineModes(t *testing.T) {
	ctx := context.Background()
	// none: everything off, bypass parsed.
	b, err := linuxWith(newFakeGSettings()).ReadBaseline(ctx)
	if err != nil || len(b.Services) != 1 {
		t.Fatalf("baseline = %+v (%v)", b, err)
	}
	svc := b.Services[0]
	if svc.Name != gnomeService || svc.Web.Enabled || svc.PACEnabled || svc.AutoDiscovery {
		t.Errorf("none service = %+v", svc)
	}
	if len(svc.Bypass) != 3 || svc.Bypass[0] != "localhost" {
		t.Errorf("bypass = %v", svc.Bypass)
	}
	// manual: http proxy live.
	f := newFakeGSettings()
	f.values["org.gnome.system.proxy mode"] = "'manual'"
	f.values["org.gnome.system.proxy.http host"] = "'proxy.example'"
	f.values["org.gnome.system.proxy.http port"] = "3128"
	svc, _ = linuxWith(f).ReadService(ctx, gnomeService)
	if !svc.Web.Enabled || svc.Web.Server != "proxy.example" || svc.Web.Port != 3128 {
		t.Errorf("manual web = %+v", svc.Web)
	}
	// auto with a URL is PAC; auto without is discovery.
	f = newFakeGSettings()
	f.values["org.gnome.system.proxy mode"] = "'auto'"
	f.values["org.gnome.system.proxy autoconfig-url"] = "'http://pac.example/proxy.pac'"
	svc, _ = linuxWith(f).ReadService(ctx, gnomeService)
	if !svc.PACEnabled || svc.PACURL != "http://pac.example/proxy.pac" || svc.AutoDiscovery {
		t.Errorf("pac service = %+v", svc)
	}
	f.values["org.gnome.system.proxy autoconfig-url"] = "''"
	svc, _ = linuxWith(f).ReadService(ctx, gnomeService)
	if !svc.AutoDiscovery || svc.PACEnabled {
		t.Errorf("discovery service = %+v", svc)
	}
}

func TestLinuxApplyReadbackAndRestore(t *testing.T) {
	ctx := context.Background()
	// Start from a real prior state: manual SOCKS and a PAC URL, so a restore has
	// something to put back.
	f := newFakeGSettings()
	f.values["org.gnome.system.proxy mode"] = "'manual'"
	f.values["org.gnome.system.proxy.socks host"] = "'socks.example'"
	f.values["org.gnome.system.proxy.socks port"] = "1080"
	f.values["org.gnome.system.proxy autoconfig-url"] = "'http://old.pac'"
	b := linuxWith(f)
	baseline, err := b.ReadBaseline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := baseline.Services[0]

	want := b.Desired(baseline, Intent{HTTPHost: "127.0.0.1", HTTPPort: 1081, ExtraBypass: []string{"*.local"}})
	got, err := b.ApplyService(ctx, want[0])
	if err != nil {
		t.Fatal(err)
	}
	if !got.Web.Enabled || got.Web.Server != "127.0.0.1" || got.Web.Port != 1081 || !got.SecureWeb.Enabled {
		t.Errorf("applied web/https = %+v / %+v", got.Web, got.SecureWeb)
	}
	if got.SOCKS.Server != "socks.example" {
		t.Errorf("apply disturbed socks: %+v", got.SOCKS)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "*.local"} {
		found := false
		for _, b := range got.Bypass {
			if b == host {
				found = true
			}
		}
		if !found {
			t.Errorf("bypass missing %q: %v", host, got.Bypass)
		}
	}
	if !f.did("set", "org.gnome.system.proxy", "mode", "manual") {
		t.Error("apply did not set manual mode")
	}

	// Restore puts the session back: SOCKS, the PAC URL and the original mode.
	restored, err := b.RestoreService(ctx, before)
	if err != nil {
		t.Fatal(err)
	}
	if restored.SOCKS.Server != "socks.example" || restored.PACURL != "http://old.pac" {
		t.Errorf("restore did not put keys back: %+v", restored)
	}
}

func TestLinuxDesiredNilBaseline(t *testing.T) {
	got := linuxWith(newFakeGSettings()).Desired(nil, Intent{HTTPHost: "127.0.0.1", HTTPPort: 1})
	if len(got) != 1 || got[0].Name != gnomeService || !got[0].Web.Enabled {
		t.Errorf("desired over nil = %+v", got)
	}
}

func TestLinuxReadError(t *testing.T) {
	f := newFakeGSettings()
	f.failOn = func(args []string) ([]byte, error) {
		if len(args) >= 3 && args[2] == "ignore-hosts" {
			return nil, errors.New("boom")
		}
		return nil, nil
	}
	if _, err := linuxWith(f).ReadService(context.Background(), gnomeService); err == nil {
		t.Error("a failing get did not surface")
	}
}

func TestLinuxHelpers(t *testing.T) {
	if modeOf(Service{Web: Proxy{Enabled: true}}) != "manual" {
		t.Error("web on -> manual")
	}
	if modeOf(Service{PACEnabled: true}) != "auto" || modeOf(Service{AutoDiscovery: true}) != "auto" {
		t.Error("pac/discovery -> auto")
	}
	if modeOf(Service{}) != "none" {
		t.Error("nothing -> none")
	}
	if gsUnquote("'x'") != "x" || gsUnquote("42") != "42" {
		t.Error("gsUnquote")
	}
	if got := gsParseArray("['a', 'b']"); len(got) != 2 || got[1] != "b" {
		t.Errorf("parse array = %v", got)
	}
	if gsParseArray("@as []") != nil || gsParseArray("nonsense") != nil {
		t.Error("empty/invalid array should be nil")
	}
	if gsArrayLiteral(nil) != "[]" || gsArrayLiteral([]string{"a", "b"}) != "['a', 'b']" {
		t.Errorf("array literal = %q", gsArrayLiteral([]string{"a", "b"}))
	}
}

func TestLinuxBackendSelected(t *testing.T) {
	if _, ok := newBackend("linux").(*linuxBackend); !ok {
		t.Error("newBackend(linux) is not the GNOME backend")
	}
}

func TestLinuxErrorPaths(t *testing.T) {
	ctx := context.Background()
	// Each read step, made to fail, surfaces from ReadService/ReadBaseline.
	for _, key := range []string{"mode", "host", "port", "autoconfig-url", "ignore-hosts"} {
		f := newFakeGSettings()
		k := key
		f.failOn = func(args []string) ([]byte, error) {
			if args[0] == "get" && args[2] == k {
				return nil, errors.New("read boom")
			}
			return nil, nil
		}
		if _, err := linuxWith(f).ReadBaseline(ctx); err == nil {
			t.Errorf("failing get %q did not surface", k)
		}
	}
	// A failing set surfaces from ApplyService.
	f := newFakeGSettings()
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "set" {
			return nil, errors.New("set boom")
		}
		return nil, nil
	}
	if _, err := linuxWith(f).ApplyService(ctx, Service{Name: gnomeService, Web: Proxy{Enabled: true}}); err == nil {
		t.Error("a failing set did not surface")
	}
}

// TestLinuxDefaultRunner exercises the real gsettings seam: with NOCTIS_GSETTINGS
// pointed at a stub the closure runs it, and with the variable unset it falls
// back to the "gsettings" name. Neither result matters; both drive the closure.
func TestLinuxDefaultRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: the stub is /bin/echo and gsettings is GNOME's; Windows' runner is WinINet (windows_api_windows_test.go)")
	}
	t.Setenv("NOCTIS_GSETTINGS", "/bin/echo")
	if _, err := defaultGSettings(context.Background(), "get", proxySchema, "mode"); err != nil {
		t.Errorf("stubbed gsettings: %v", err)
	}
	// Unset: the closure fills in the "gsettings" default and runs it. On a host
	// without gsettings that errors, which is fine — the branch is what matters.
	t.Setenv("NOCTIS_GSETTINGS", "")
	_, _ = defaultGSettings(context.Background(), "get", proxySchema, "mode")
}

// TestLinuxReadPerSchemaErrors makes each proxy schema's host read fail on its
// own, so ReadService surfaces the https and socks branches, not only http.
func TestLinuxReadPerSchemaErrors(t *testing.T) {
	ctx := context.Background()
	for _, schema := range []string{httpsSchema, socksSchema} {
		f := newFakeGSettings()
		s := schema
		f.failOn = func(args []string) ([]byte, error) {
			if args[0] == "get" && args[1] == s && args[2] == "host" {
				return nil, errors.New("host boom")
			}
			return nil, nil
		}
		if _, err := linuxWith(f).ReadService(ctx, gnomeService); err == nil {
			t.Errorf("failing %s host did not surface", s)
		}
	}
}

// Fedora Server ships the proxy schema without a desktop: GLib then writes to a
// keyfile nobody reads. Mode 2 must say so, as it does where the schema is
// missing, instead of reporting a change.
func TestLinuxCapabilitiesNeedDconf(t *testing.T) {
	f := newFakeGSettings()
	l := linuxWith(f)
	l.dconf = func() bool { return false }
	caps := l.Capabilities(context.Background())
	if caps.Supported || !strings.Contains(caps.Reason, "dconf") {
		t.Fatalf("caps = %+v", caps)
	}
	l.dconf = func() bool { return true }
	if caps := l.Capabilities(context.Background()); !caps.Supported {
		t.Fatalf("with dconf: %+v", caps)
	}
}

func TestHasDconf(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	globAt := func(present ...string) func(string) ([]string, error) {
		return func(p string) ([]string, error) {
			for _, want := range present {
				if ok, _ := path.Match(p, want); ok {
					return []string{want}, nil
				}
			}
			return nil, nil
		}
	}
	cases := []struct {
		name string
		env  map[string]string
		mods []string
		want bool
	}{
		{"fedora desktop", nil, []string{"/usr/lib64/gio/modules/libdconfsettings.so"}, true},
		{"debian desktop", nil, []string{"/usr/lib/x86_64-linux-gnu/gio/modules/libdconfsettings.so"}, true},
		{"arch desktop", nil, []string{"/usr/lib/gio/modules/libdconfsettings.so"}, true},
		{"extra modules dir", map[string]string{"GIO_EXTRA_MODULES": "/nix/store/x-dconf/lib/gio/modules"}, []string{"/nix/store/x-dconf/lib/gio/modules/libdconfsettings.so"}, true},
		{"server without dconf", nil, nil, false},
		{"backend forced to keyfile", map[string]string{"GSETTINGS_BACKEND": "keyfile"}, []string{"/usr/lib64/gio/modules/libdconfsettings.so"}, false},
		{"backend named dconf", map[string]string{"GSETTINGS_BACKEND": "dconf"}, []string{"/usr/lib64/gio/modules/libdconfsettings.so"}, true},
	}
	for _, c := range cases {
		if got := hasDconf(env(c.env), globAt(c.mods...)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
