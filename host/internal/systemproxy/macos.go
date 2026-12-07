package systemproxy

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// The macOS backend drives networksetup(8). Settings belong to network
// services, machine-wide, not to a user (§4.3). It reads and writes one service
// at a time and reads back after every write.

// Runner runs networksetup and returns its combined output. A seam: the tests
// answer from a table, and no real service is touched.
type Runner func(ctx context.Context, args ...string) ([]byte, error)

var defaultRunner Runner = func(ctx context.Context, args ...string) ([]byte, error) {
	// A test points NOCTIS_NETWORKSETUP at a fake so `up --system 2` mutates a
	// file, not the machine; in production it is unset and the real tool runs.
	bin := os.Getenv("NOCTIS_NETWORKSETUP")
	if bin == "" {
		bin = "networksetup"
	}
	return exec.CommandContext(ctx, bin, args...).CombinedOutput()
}

type macBackend struct{ run Runner }

func (m *macBackend) Capabilities(ctx context.Context) Capabilities {
	caps := Capabilities{Backend: "networksetup", Scope: "network services (machine-wide)"}
	// A read that works is the proof the tool is there and answers; it changes
	// nothing.
	if _, err := m.run(ctx, "-listnetworkserviceorder"); err != nil {
		caps.Reason = "networksetup did not run: " + err.Error()
		return caps
	}
	caps.Supported = true
	return caps
}

var (
	serviceLineRe = regexp.MustCompile(`^\(\d+\)\s+(.*)$`)
	deviceLineRe  = regexp.MustCompile(`^\(Hardware Port: .*, Device: (.*)\)$`)
)

// inScopeServices are the enabled, physical services a change covers: a
// disabled service (a `*` in listallnetworkservices) is out, and so is a
// virtual one (a VPN, which lists with an empty device).
func (m *macBackend) inScopeServices(ctx context.Context) ([]string, error) {
	disabled, err := m.disabledServices(ctx)
	if err != nil {
		return nil, err
	}
	out, err := m.run(ctx, "-listnetworkserviceorder")
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	var names []string
	var pending string
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := serviceLineRe.FindStringSubmatch(line); m != nil {
			pending = m[1]
			continue
		}
		if m := deviceLineRe.FindStringSubmatch(line); m != nil && pending != "" {
			device := strings.TrimSpace(m[1])
			if device != "" && !disabled[pending] {
				names = append(names, pending)
			}
			pending = ""
		}
	}
	return names, nil
}

// disabledServices are the ones listallnetworkservices marks with a leading *.
func (m *macBackend) disabledServices(ctx context.Context) (map[string]bool, error) {
	out, err := m.run(ctx, "-listallnetworkservices")
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	disabled := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			first = false // the header line about the asterisk
			continue
		}
		if name, ok := strings.CutPrefix(line, "*"); ok {
			disabled[strings.TrimSpace(name)] = true
		}
	}
	return disabled, nil
}

func (m *macBackend) ReadBaseline(ctx context.Context) (*Baseline, error) {
	names, err := m.inScopeServices(ctx)
	if err != nil {
		return nil, err
	}
	b := &Baseline{Services: make([]Service, 0, len(names))}
	for _, name := range names {
		svc, err := m.ReadService(ctx, name)
		if err != nil {
			return nil, err
		}
		b.Services = append(b.Services, svc)
	}
	return b, nil
}

// ReadService reads one service's whole proxy state.
func (m *macBackend) ReadService(ctx context.Context, name string) (Service, error) {
	svc := Service{Name: name, ID: name}
	var err error
	if svc.Web, err = m.readProxy(ctx, "-getwebproxy", name); err != nil {
		return svc, err
	}
	if svc.SecureWeb, err = m.readProxy(ctx, "-getsecurewebproxy", name); err != nil {
		return svc, err
	}
	if svc.SOCKS, err = m.readProxy(ctx, "-getsocksfirewallproxy", name); err != nil {
		return svc, err
	}
	if svc.PACURL, svc.PACEnabled, err = m.readPAC(ctx, name); err != nil {
		return svc, err
	}
	if svc.AutoDiscovery, err = m.readToggle(ctx, "-getproxyautodiscovery", name); err != nil {
		return svc, err
	}
	if svc.Bypass, err = m.readBypass(ctx, name); err != nil {
		return svc, err
	}
	return svc, nil
}

var (
	kvRe      = regexp.MustCompile(`^([A-Za-z ]+):\s*(.*)$`)
	yesNoTrue = map[string]bool{"Yes": true, "On": true}
)

// fields parses networksetup's "Key: value" block into a map.
func fields(out []byte) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if kv := kvRe.FindStringSubmatch(strings.TrimSpace(sc.Text())); kv != nil {
			m[strings.TrimSpace(kv[1])] = strings.TrimSpace(kv[2])
		}
	}
	return m
}

// get runs a getter and returns its output, treating networksetup's ok-exit
// error line as an error (its getters exit 0 on "Unable to find item").
func (m *macBackend) get(ctx context.Context, getter, name string) ([]byte, error) {
	out, err := m.run(ctx, getter, name)
	if err != nil {
		return nil, fmt.Errorf("%s %q: %w", getter, name, cmdError(err, out))
	}
	if line := firstErrorLine(out); line != "" {
		return nil, fmt.Errorf("%s %q: %s", getter, name, line)
	}
	return out, nil
}

func (m *macBackend) readProxy(ctx context.Context, getter, name string) (Proxy, error) {
	out, err := m.get(ctx, getter, name)
	if err != nil {
		return Proxy{}, err
	}
	f := fields(out)
	port, _ := strconv.Atoi(f["Port"])
	return Proxy{Server: f["Server"], Port: port, Enabled: yesNoTrue[f["Enabled"]]}, nil
}

func (m *macBackend) readPAC(ctx context.Context, name string) (string, bool, error) {
	out, err := m.get(ctx, "-getautoproxyurl", name)
	if err != nil {
		return "", false, err
	}
	f := fields(out)
	url := f["URL"]
	if url == "(null)" {
		url = ""
	}
	return url, yesNoTrue[f["Enabled"]], nil
}

func (m *macBackend) readToggle(ctx context.Context, getter, name string) (bool, error) {
	out, err := m.get(ctx, getter, name)
	if err != nil {
		return false, err
	}
	// "Auto Proxy Discovery: On" — the value after the last colon.
	line := strings.TrimSpace(string(out))
	if i := strings.LastIndex(line, ":"); i >= 0 {
		return yesNoTrue[strings.TrimSpace(line[i+1:])], nil
	}
	return false, nil
}

func (m *macBackend) readBypass(ctx context.Context, name string) ([]string, error) {
	out, err := m.get(ctx, "-getproxybypassdomains", name)
	if err != nil {
		return nil, err
	}
	var domains []string
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		d := strings.TrimSpace(sc.Text())
		// A service with no bypass answers with a "There aren't any…" line.
		if d == "" || strings.HasPrefix(d, "There aren't any") {
			continue
		}
		domains = append(domains, d)
	}
	return domains, nil
}

// cmdError folds networksetup's own error line into the error, since its exit
// code is often 0 even on "Unable to find item in network database".
func cmdError(err error, out []byte) error {
	if line := firstErrorLine(out); line != "" {
		return fmt.Errorf("%s", line)
	}
	return err
}

func firstErrorLine(out []byte) string {
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); strings.HasPrefix(line, "** Error") {
			return line
		}
	}
	return ""
}

const loopbackBypass = "127.0.0.1"

// Desired is the state Apply writes: web and secure web point at the HTTP
// CONNECT listener and turn on; the PAC and auto-discovery go off while a
// manual proxy is set, to be restored after; SOCKS is left alone; loopback and
// any extra bypass are added to what is there.
func (m *macBackend) Desired(baseline *Baseline, intent Intent) []Service {
	want := make([]Service, 0, len(baseline.Services))
	for _, svc := range baseline.Services {
		next := svc
		proxy := Proxy{Server: intent.HTTPHost, Port: intent.HTTPPort, Enabled: true}
		next.Web, next.SecureWeb = proxy, proxy
		next.PACEnabled, next.AutoDiscovery = false, false
		next.Bypass = mergeBypass(svc.Bypass, append([]string{loopbackBypass, "localhost", "::1"}, intent.ExtraBypass...))
		want = append(want, next)
	}
	return want
}

func mergeBypass(existing, add []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{existing, add} {
		for _, d := range list {
			d = strings.TrimSpace(d)
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// ApplyService writes one service to `want` and reads it back.
func (m *macBackend) ApplyService(ctx context.Context, want Service) (Service, error) {
	return m.write(ctx, want, true)
}

// RestoreService writes one service back to a baseline state, switches and all.
func (m *macBackend) RestoreService(ctx context.Context, want Service) (Service, error) {
	return m.write(ctx, want, false)
}

// write applies a whole service's proxy state and reads it back. applying is
// true for a mode-2 apply (a manual proxy that turns PAC off) and false for a
// restore (which puts every switch back as it was).
func (m *macBackend) write(ctx context.Context, want Service, applying bool) (Service, error) {
	name := want.Name
	// Each setter takes the service first, then its values.
	steps := [][]string{
		{"-setwebproxy", name, want.Web.Server, strconv.Itoa(want.Web.Port)},
		{"-setwebproxystate", name, onOff(want.Web.Enabled)},
		{"-setsecurewebproxy", name, want.SecureWeb.Server, strconv.Itoa(want.SecureWeb.Port)},
		{"-setsecurewebproxystate", name, onOff(want.SecureWeb.Enabled)},
	}
	// SOCKS is written only on restore, where every key goes back; a mode-2
	// apply leaves it alone.
	if !applying {
		steps = append(steps,
			[]string{"-setsocksfirewallproxy", name, want.SOCKS.Server, strconv.Itoa(want.SOCKS.Port)},
			[]string{"-setsocksfirewallproxystate", name, onOff(want.SOCKS.Enabled)},
		)
		if want.PACURL != "" {
			steps = append(steps, []string{"-setautoproxyurl", name, want.PACURL})
		}
		steps = append(steps, []string{"-setautoproxystate", name, onOff(want.PACEnabled)})
	} else {
		steps = append(steps, []string{"-setautoproxystate", name, "off"})
	}
	steps = append(steps,
		[]string{"-setproxyautodiscovery", name, onOff(want.AutoDiscovery)},
		bypassArgs(name, want.Bypass),
	)
	for _, args := range steps {
		out, err := m.run(ctx, args...)
		if err != nil {
			return Service{}, fmt.Errorf("%s %q: %w", args[0], name, cmdError(err, out))
		}
		if line := firstErrorLine(out); line != "" {
			return Service{}, fmt.Errorf("%s %q: %s", args[0], name, line)
		}
	}
	return m.ReadService(ctx, name)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// bypassArgs builds the setproxybypassdomains call; "Empty" clears the list,
// which is how networksetup spells an empty bypass.
func bypassArgs(name string, bypass []string) []string {
	args := []string{"-setproxybypassdomains", name}
	if len(bypass) == 0 {
		return append(args, "Empty")
	}
	return append(args, bypass...)
}
