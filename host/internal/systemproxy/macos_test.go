package systemproxy

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// fakeMac is an in-memory networksetup: the services it knows, which are
// disabled, and each one's proxy state. It answers the getters and applies the
// setters, so the backend is exercised end to end without touching a machine.
type fakeMac struct {
	order    []string // service name, in contact order
	device   map[string]string
	disabled map[string]bool
	state    map[string]*Service
	// failOn makes one argv fail, to drive the error paths.
	failOn func(args []string) ([]byte, error)
	calls  [][]string
}

func newFakeMac() *fakeMac {
	f := &fakeMac{device: map[string]string{}, disabled: map[string]bool{}, state: map[string]*Service{}}
	f.add("Wi-Fi", "en0", false)
	f.add("USB LAN", "en9", false)
	f.add("Old Ethernet", "en5", true) // disabled
	f.add("VPN", "", false)            // virtual: empty device
	return f
}

func (f *fakeMac) add(name, device string, disabled bool) {
	f.order = append(f.order, name)
	f.device[name] = device
	f.disabled[name] = disabled
	f.state[name] = &Service{Name: name, ID: name, Bypass: []string{"*.local", "169.254/16"}}
}

func (f *fakeMac) run(ctx context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if f.failOn != nil {
		if out, err := f.failOn(args); out != nil || err != nil {
			return out, err
		}
	}
	switch args[0] {
	case "-listnetworkserviceorder":
		var b strings.Builder
		for i, name := range f.order {
			fmt.Fprintf(&b, "(%d) %s\n(Hardware Port: %s, Device: %s)\n\n", i+1, name, name, f.device[name])
		}
		return []byte(b.String()), nil
	case "-listallnetworkservices":
		b := strings.Builder{}
		b.WriteString("An asterisk (*) denotes that a network service is disabled.\n")
		for _, name := range f.order {
			if f.disabled[name] {
				b.WriteString("*")
			}
			b.WriteString(name + "\n")
		}
		return []byte(b.String()), nil
	}
	name := args[1]
	svc, ok := f.state[name]
	if !ok {
		return []byte("** Error: Unable to find item in network database.\n"), nil
	}
	switch args[0] {
	case "-getwebproxy":
		return proxyOut(svc.Web), nil
	case "-getsecurewebproxy":
		return proxyOut(svc.SecureWeb), nil
	case "-getsocksfirewallproxy":
		return proxyOut(svc.SOCKS), nil
	case "-getautoproxyurl":
		url := svc.PACURL
		if url == "" {
			url = "(null)"
		}
		return []byte(fmt.Sprintf("URL: %s\nEnabled: %s\n", url, yesNo(svc.PACEnabled))), nil
	case "-getproxyautodiscovery":
		return []byte("Auto Proxy Discovery: " + onOffTitle(svc.AutoDiscovery) + "\n"), nil
	case "-getproxybypassdomains":
		if len(svc.Bypass) == 0 {
			return []byte("There aren't any bypass domains set on this network service.\n"), nil
		}
		return []byte(strings.Join(svc.Bypass, "\n") + "\n"), nil
	case "-setwebproxy":
		svc.Web.Server, svc.Web.Port = args[2], atoi(args[3])
		svc.Web.Enabled = true
	case "-setwebproxystate":
		svc.Web.Enabled = args[2] == "on"
	case "-setsecurewebproxy":
		svc.SecureWeb.Server, svc.SecureWeb.Port = args[2], atoi(args[3])
		svc.SecureWeb.Enabled = true
	case "-setsecurewebproxystate":
		svc.SecureWeb.Enabled = args[2] == "on"
	case "-setsocksfirewallproxy":
		svc.SOCKS.Server, svc.SOCKS.Port = args[2], atoi(args[3])
		svc.SOCKS.Enabled = true
	case "-setsocksfirewallproxystate":
		svc.SOCKS.Enabled = args[2] == "on"
	case "-setautoproxyurl":
		svc.PACURL, svc.PACEnabled = args[2], true
	case "-setautoproxystate":
		svc.PACEnabled = args[2] == "on"
	case "-setproxyautodiscovery":
		svc.AutoDiscovery = args[2] == "on"
	case "-setproxybypassdomains":
		if args[2] == "Empty" {
			svc.Bypass = nil
		} else {
			svc.Bypass = append([]string(nil), args[2:]...)
		}
	default:
		return nil, fmt.Errorf("fake: unknown %q", args[0])
	}
	return nil, nil
}

func proxyOut(p Proxy) []byte {
	return []byte(fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: 0\n", yesNo(p.Enabled), p.Server, p.Port))
}
func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}
func onOffTitle(b bool) string {
	if b {
		return "On"
	}
	return "Off"
}
func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func TestCapabilities(t *testing.T) {
	f := newFakeMac()
	b := &macBackend{run: f.run}
	if caps := b.Capabilities(context.Background()); !caps.Supported || caps.Backend != "networksetup" || caps.Scope == "" {
		t.Errorf("caps = %+v", caps)
	}
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-listnetworkserviceorder" {
			return nil, errors.New("not found")
		}
		return nil, nil
	}
	if caps := b.Capabilities(context.Background()); caps.Supported || !strings.Contains(caps.Reason, "did not run") {
		t.Errorf("unsupported caps = %+v", caps)
	}
}

func TestReadBaselineScope(t *testing.T) {
	f := newFakeMac()
	f.state["Wi-Fi"].Web = Proxy{Server: "127.0.0.1", Port: 8080, Enabled: true}
	f.state["Wi-Fi"].PACURL, f.state["Wi-Fi"].PACEnabled = "http://pac/x.pac", true
	f.state["Wi-Fi"].AutoDiscovery = true
	b := &macBackend{run: f.run}
	base, err := b.ReadBaseline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The disabled service and the VPN are out of scope.
	if len(base.Services) != 2 || base.Services[0].Name != "Wi-Fi" || base.Services[1].Name != "USB LAN" {
		t.Fatalf("scope = %+v", base.Services)
	}
	w := base.Services[0]
	if w.Web != (Proxy{Server: "127.0.0.1", Port: 8080, Enabled: true}) || w.PACURL != "http://pac/x.pac" || !w.PACEnabled || !w.AutoDiscovery {
		t.Errorf("Wi-Fi = %+v", w)
	}
	if len(w.Bypass) != 2 || w.Bypass[0] != "*.local" {
		t.Errorf("bypass = %v", w.Bypass)
	}
	// A service with no bypass reads as none.
	f.state["USB LAN"].Bypass = nil
	base, _ = b.ReadBaseline(context.Background())
	if len(base.Services[1].Bypass) != 0 {
		t.Errorf("empty bypass = %v", base.Services[1].Bypass)
	}
}

func TestDesired(t *testing.T) {
	f := newFakeMac()
	b := &macBackend{run: f.run}
	base, _ := b.ReadBaseline(context.Background())
	want := b.Desired(base, Intent{HTTPHost: "127.0.0.1", HTTPPort: 3128, ExtraBypass: []string{"corp.example", "*.local"}})
	if len(want) != 2 {
		t.Fatalf("want = %+v", want)
	}
	w := want[0]
	proxy := Proxy{Server: "127.0.0.1", Port: 3128, Enabled: true}
	if w.Web != proxy || w.SecureWeb != proxy || w.PACEnabled || w.AutoDiscovery {
		t.Errorf("desired = %+v", w)
	}
	// Loopback and the extra bypass are added to what was there, once each.
	if strings.Join(w.Bypass, ",") != "*.local,169.254/16,127.0.0.1,localhost,::1,corp.example" {
		t.Errorf("bypass = %v", w.Bypass)
	}
}

func TestApplyAndRestore(t *testing.T) {
	f := newFakeMac()
	// Wi-Fi starts with a PAC on and a socks set, to prove restore puts them back.
	f.state["Wi-Fi"].PACURL, f.state["Wi-Fi"].PACEnabled = "http://pac/x", true
	f.state["Wi-Fi"].SOCKS = Proxy{Server: "10.0.0.1", Port: 1080, Enabled: true}
	f.state["Wi-Fi"].AutoDiscovery = true
	b := &macBackend{run: f.run}
	base, _ := b.ReadBaseline(context.Background())
	before := base.Services[0]

	want := b.Desired(base, Intent{HTTPHost: "127.0.0.1", HTTPPort: 3128})[0]
	got, err := b.ApplyService(context.Background(), want)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	// Applied: web/secure on the listener, PAC and discovery off, socks
	// untouched (a mode-2 apply leaves it).
	if got.Web.Port != 3128 || !got.Web.Enabled || got.PACEnabled || got.AutoDiscovery {
		t.Errorf("applied = %+v", got)
	}
	if got.SOCKS != before.SOCKS {
		t.Errorf("socks was touched: %+v", got.SOCKS)
	}
	if !contains(got.Bypass, "127.0.0.1") {
		t.Errorf("loopback not in bypass: %v", got.Bypass)
	}
	// Restore puts the whole service back, PAC and socks and switches.
	restored, err := b.RestoreService(context.Background(), before)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Web != before.Web || restored.PACURL != before.PACURL || restored.PACEnabled != before.PACEnabled || restored.AutoDiscovery != before.AutoDiscovery {
		t.Errorf("restored %+v\nwant     %+v", restored, before)
	}
	if len(restored.Bypass) != len(before.Bypass) {
		t.Errorf("bypass = %v, want %v", restored.Bypass, before.Bypass)
	}
	// Restore with an empty bypass clears it.
	empty := before
	empty.Bypass = nil
	got, _ = b.RestoreService(context.Background(), empty)
	if len(got.Bypass) != 0 {
		t.Errorf("bypass not cleared: %v", got.Bypass)
	}
}

func TestReadServiceUnknown(t *testing.T) {
	f := newFakeMac()
	b := &macBackend{run: f.run}
	// networksetup's getters exit 0 with an error line; the backend surfaces it.
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-getwebproxy" {
			return []byte("** Error: Unable to find item in network database.\n"), nil
		}
		return nil, nil
	}
	if _, err := b.ReadService(context.Background(), "Wi-Fi"); err == nil || !strings.Contains(err.Error(), "Unable to find") {
		t.Errorf("err = %v", err)
	}
}

func TestApplyAndReadErrors(t *testing.T) {
	f := newFakeMac()
	b := &macBackend{run: f.run}
	base, _ := b.ReadBaseline(context.Background())
	want := b.Desired(base, Intent{HTTPHost: "127.0.0.1", HTTPPort: 3128})[0]
	// A setter that fails outright.
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-setsecurewebproxy" {
			return nil, errors.New("boom")
		}
		return nil, nil
	}
	if _, err := b.ApplyService(context.Background(), want); err == nil || !strings.Contains(err.Error(), "setsecurewebproxy") {
		t.Errorf("setter error: %v", err)
	}
	// A setter that "succeeds" but prints an error line.
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-setproxybypassdomains" {
			return []byte("** Error: something\n"), nil
		}
		return nil, nil
	}
	if _, err := b.ApplyService(context.Background(), want); err == nil || !strings.Contains(err.Error(), "something") {
		t.Errorf("error line: %v", err)
	}
	// The list commands failing.
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-listallnetworkservices" {
			return nil, errors.New("nope")
		}
		return nil, nil
	}
	if _, err := b.ReadBaseline(context.Background()); err == nil {
		t.Error("disabled list failure ignored")
	}
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-listnetworkserviceorder" {
			return nil, errors.New("nope")
		}
		return nil, nil
	}
	if _, err := b.ReadBaseline(context.Background()); err == nil {
		t.Error("order list failure ignored")
	}
}

func TestReadServiceEveryGetterError(t *testing.T) {
	b := &macBackend{}
	for _, getter := range []string{"-getsecurewebproxy", "-getsocksfirewallproxy", "-getautoproxyurl", "-getproxyautodiscovery", "-getproxybypassdomains"} {
		f := newFakeMac()
		g := getter
		f.failOn = func(args []string) ([]byte, error) {
			if args[0] == g {
				return nil, errors.New("boom")
			}
			return nil, nil
		}
		b.run = f.run
		if _, err := b.ReadService(context.Background(), "Wi-Fi"); err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(g, "-")) {
			t.Errorf("%s: err = %v", g, err)
		}
	}
}

func TestUnsupportedBackend(t *testing.T) {
	u := newBackend("plan9")
	ctx := context.Background()
	if caps := u.Capabilities(ctx); caps.Supported || !strings.Contains(caps.Reason, "plan9") {
		t.Errorf("caps = %+v", caps)
	}
	if _, err := u.ReadBaseline(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("read: %v", err)
	}
	if u.Desired(&Baseline{}, Intent{}) != nil {
		t.Error("desired is not nil")
	}
	if _, err := u.ApplyService(ctx, Service{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("apply: %v", err)
	}
	if _, err := u.ReadService(ctx, "x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("readservice: %v", err)
	}
	if _, err := u.RestoreService(ctx, Service{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("restore: %v", err)
	}
	// New picks a backend for the host; on darwin it is the mac one.
	if _, ok := New().(*macBackend); !ok && newBackend("darwin") != nil {
		// New() depends on the host; just make sure darwin gives the mac backend.
	}
	if _, ok := newBackend("darwin").(*macBackend); !ok {
		t.Error("darwin backend is not macBackend")
	}
}

func TestDefaultRunnerExists(t *testing.T) {
	// It is wired; running it here would touch the machine, so only its
	// presence is checked.
	if defaultRunner == nil {
		t.Error("no default runner")
	}
	if New() == nil {
		t.Error("New returned nil")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestReadBaselinePropagatesServiceError(t *testing.T) {
	f := newFakeMac()
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-getwebproxy" {
			return nil, errors.New("boom")
		}
		return nil, nil
	}
	b := &macBackend{run: f.run}
	if _, err := b.ReadBaseline(context.Background()); err == nil {
		t.Error("a service read failure did not fail the baseline")
	}
}

func TestReadTogglePlainValue(t *testing.T) {
	f := newFakeMac()
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-getproxyautodiscovery" {
			return []byte("no colon here\n"), nil
		}
		return nil, nil
	}
	b := &macBackend{run: f.run}
	svc, err := b.ReadService(context.Background(), "Wi-Fi")
	if err != nil || svc.AutoDiscovery {
		t.Errorf("toggle without a colon: %+v %v", svc.AutoDiscovery, err)
	}
}

func TestCmdErrorFallsBackToErr(t *testing.T) {
	f := newFakeMac()
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-getwebproxy" {
			return nil, errors.New("exec failed") // err, no error line
		}
		return nil, nil
	}
	b := &macBackend{run: f.run}
	if _, err := b.ReadService(context.Background(), "Wi-Fi"); err == nil || !strings.Contains(err.Error(), "exec failed") {
		t.Errorf("err = %v", err)
	}
}

// The real runner is exercised read-only on a Mac, so the wiring is covered
// against the actual tool without changing anything.
func TestDefaultRunnerReadsRealServices(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("networksetup is macOS only")
	}
	out, err := defaultRunner(context.Background(), "-listnetworkserviceorder")
	if err != nil || len(out) == 0 {
		t.Errorf("real networksetup: %v", err)
	}
}

// When a call both errors and prints networksetup's own error line, the line
// is what surfaces — it says more than "exit status 1".
func TestCmdErrorPrefersTheErrorLine(t *testing.T) {
	f := newFakeMac()
	f.failOn = func(args []string) ([]byte, error) {
		if args[0] == "-getwebproxy" {
			return []byte("** Error: Unable to find item in network database.\n"), errors.New("exit status 1")
		}
		return nil, nil
	}
	b := &macBackend{run: f.run}
	if _, err := b.ReadService(context.Background(), "Wi-Fi"); err == nil || !strings.Contains(err.Error(), "Unable to find") || strings.Contains(err.Error(), "exit status") {
		t.Errorf("err = %v", err)
	}
}
