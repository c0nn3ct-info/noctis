package tun

import (
	"errors"
	"strings"
	"testing"
)

const stubResolv = "/run/systemd/resolve/stub-resolv.conf"

func resolvedWant() DNSOverride {
	return DNSOverride{Backend: DNSBackendResolved, Link: CaptureIface, Address: DNSOverrideAddress}
}

func systemctlSays(state string) *fakeRun {
	return &fakeRun{out: map[string]string{"is-active systemd-resolved": state + "\n"}}
}

func linkTo(target string) func(string) (string, error) {
	return func(p string) (string, error) {
		if p != "/etc/resolv.conf" {
			return "", errors.New("unexpected path " + p)
		}
		return target, nil
	}
}

var notALink = func(string) (string, error) { return "", errors.New("not a symlink") }

func fileWith(content string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(content), nil }
}

func TestDetectDNS(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    string
		readlink func(string) (string, error)
		readFile func(string) ([]byte, error)
		noResctl bool
		noSysctl bool
		want     bool
	}{
		{"stub symlink", "active", linkTo(stubResolv), nil, false, false, true},
		{"uplink symlink", "active", linkTo("/run/systemd/resolve/resolv.conf"), nil, false, false, true},
		{"stub file", "active", notALink, fileWith("nameserver 127.0.0.53\noptions edns0\n"), false, false, true},
		{"plain file", "active", notALink, fileWith("nameserver 1.1.1.1\n"), false, false, false},
		{"two nameservers", "active", notALink, fileWith("nameserver 127.0.0.53\nnameserver 1.1.1.1\n"), false, false, false},
		{"relative stub link", "active", linkTo("../run/systemd/resolve/stub-resolv.conf"), nil, false, false, true},
		{"relative uplink link", "active", linkTo("../run/systemd/resolve/resolv.conf"), nil, false, false, true},
		{"relative link past the root", "active", linkTo("../../run/systemd/resolve/stub-resolv.conf"), nil, false, false, true},
		{"relative link under /etc", "active", linkTo("run/systemd/resolve/stub-resolv.conf"), fileWith("nameserver 1.1.1.1\n"), false, false, false},
		{"foreign symlink", "active", linkTo("/etc/foo"), fileWith("nameserver 1.1.1.1\n"), false, false, false},
		{"inactive", "inactive", linkTo(stubResolv), nil, false, false, false},
		{"no resolvectl", "active", linkTo(stubResolv), nil, true, false, false},
		{"no systemctl", "active", linkTo(stubResolv), nil, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := ResolvedEnv{Readlink: tc.readlink, ReadFile: tc.readFile}
			if tc.readFile == nil {
				env.ReadFile = func(string) ([]byte, error) { return nil, errors.New("must not read") }
			}
			if !tc.noResctl {
				env.Resolvectl = (&fakeRun{}).run
			}
			if !tc.noSysctl {
				env.Systemctl = systemctlSays(tc.state).run
			}
			got, err := DetectDNS(env)
			if tc.want {
				if err != nil || got != resolvedWant() {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrNoDNSOverride) {
				t.Fatalf("got %+v, %v; want ErrNoDNSOverride", got, err)
			}
		})
	}
}

func applyArgs() []string {
	return []string{"dns noctis0 172.19.0.2", "domain noctis0 ~.", "default-route noctis0 yes"}
}

func argvOf(f *fakeRun) []string {
	var a []string
	for _, c := range f.calls {
		a = append(a, c.args)
	}
	return a
}

func TestResolvedApply(t *testing.T) {
	useOverrideOS(t, "linux")
	f := &fakeRun{}
	apply, _ := ResolvedOverrider(ResolvedEnv{Resolvectl: f.run})
	if err := apply(resolvedWant()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argvOf(f), "|"); got != strings.Join(applyArgs(), "|") {
		t.Fatalf("argv %q", got)
	}

	f = &fakeRun{err: map[string]error{"domain noctis0 ~.": errors.New("exit 1")},
		errOut: map[string]string{"domain noctis0 ~.": " boom \n"}}
	apply, _ = ResolvedOverrider(ResolvedEnv{Resolvectl: f.run})
	err := apply(resolvedWant())
	if err == nil || !strings.Contains(err.Error(), "resolvectl domain noctis0 ~.") || !strings.Contains(err.Error(), ": boom") {
		t.Fatalf("error %v", err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls after a failure: %v", argvOf(f))
	}
}

func TestResolvedApplyRefusesAForeignRecord(t *testing.T) {
	useOverrideOS(t, "linux")
	f := &fakeRun{}
	apply, restore := ResolvedOverrider(ResolvedEnv{Resolvectl: f.run})
	o := DNSOverride{Backend: "resolved", Link: "eth0", Address: "172.19.0.2"}
	if err := apply(o); err == nil {
		t.Fatal("applied a foreign record")
	}
	if err := restore(o); err == nil {
		t.Fatal("restored a foreign record")
	}
	if len(f.calls) != 0 {
		t.Fatalf("ran %v", argvOf(f))
	}
}

func TestResolvedRestore(t *testing.T) {
	useOverrideOS(t, "linux")
	f := &fakeRun{}
	_, restore := ResolvedOverrider(ResolvedEnv{Resolvectl: f.run})
	if err := restore(resolvedWant()); err != nil {
		t.Fatal(err)
	}
	if got := argvOf(f); len(got) != 1 || got[0] != "revert noctis0" {
		t.Fatalf("argv %v", got)
	}

	gone := &fakeRun{err: map[string]error{"revert noctis0": errors.New("exit 1")},
		errOut: map[string]string{"revert noctis0": "Failed to resolve interface \"noctis0\": No such device\n"}}
	_, restore = ResolvedOverrider(ResolvedEnv{Resolvectl: gone.run})
	if err := restore(resolvedWant()); err != nil {
		t.Fatalf("a vanished link: %v", err)
	}

	denied := &fakeRun{err: map[string]error{"revert noctis0": errors.New("exit 1")},
		errOut: map[string]string{"revert noctis0": "Permission denied\n"}}
	_, restore = ResolvedOverrider(ResolvedEnv{Resolvectl: denied.run})
	if err := restore(resolvedWant()); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("got %v", err)
	}
}

func TestResolvedFlusher(t *testing.T) {
	res := &fakeRun{}
	if err := ResolvedFlusher(ResolvedEnv{Resolvectl: res.run, Systemctl: systemctlSays("active").run})(); err != nil {
		t.Fatal(err)
	}
	if got := argvOf(res); len(got) != 1 || got[0] != "flush-caches" {
		t.Fatalf("argv %v", got)
	}
	res = &fakeRun{}
	if err := ResolvedFlusher(ResolvedEnv{Resolvectl: res.run, Systemctl: systemctlSays("inactive").run})(); err != nil {
		t.Fatal(err)
	}
	if len(res.calls) != 0 {
		t.Fatalf("flushed an idle resolved: %v", argvOf(res))
	}
	if err := ResolvedFlusher(ResolvedEnv{})(); err != nil {
		t.Fatalf("without tools: %v", err)
	}
}

// A machine whose DNS already reaches the capture has nothing to override: no
// call, no warning, nothing in the journal.
func TestManagerSkipsDNSWhenNoneIsNeeded(t *testing.T) {
	r := newRig(t, "", nil)
	r.m.cfg.WantDNS = func() (DNSOverride, error) { return DNSOverride{}, ErrNoDNSOverride }
	r.m.cfg.OverrideDNS = func(DNSOverride) error { t.Fatal("OverrideDNS ran"); return nil }
	r.start()
	if rec := r.record(); rec == nil || rec.DNS != nil {
		t.Fatalf("record %+v", rec)
	}
	if strings.Contains(r.reports(), "DNS") || r.m.dnsWarn != "" {
		t.Fatalf("reports %q, warn %q", r.reports(), r.m.dnsWarn)
	}
}
