package tun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ipFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func fibArgs(addr string) string { return "-j route get fibmatch " + addr }

// fibAnswers fills f with one answer per address of the halves; answer maps an
// address to a fixture name.
func fibAnswers(t *testing.T, answer func(addr string) string) *fakeRun {
	t.Helper()
	f := &fakeRun{out: map[string]string{}}
	for _, half := range halfProbes {
		for _, a := range half {
			f.out[fibArgs(a)] = ipFixture(t, answer(a))
		}
	}
	return f
}

func inFirstHalf(addr string) bool {
	for _, a := range halfProbes[0] {
		if a == addr {
			return true
		}
	}
	return false
}

func TestIPProbeDefaultViaCapture(t *testing.T) {
	f := fibAnswers(t, func(a string) string {
		if inFirstHalf(a) {
			return "ip-fibmatch-capture-half1-linux.json"
		}
		return "ip-fibmatch-capture-half2-linux.json"
	})
	if via, err := NewIPProbe(f.run).DefaultVia(); err != nil || via != "noctis0" {
		t.Fatalf("via = %q, %v", via, err)
	}
}

func TestIPProbeDefaultViaPhysical(t *testing.T) {
	f := fibAnswers(t, func(string) string { return "ip-fibmatch-default-linux.json" })
	if via, err := NewIPProbe(f.run).DefaultVia(); err != nil || via != "eth0" {
		t.Fatalf("via = %q, %v", via, err)
	}
}

func TestIPProbeSkipsAnotherVPNsHostRoute(t *testing.T) {
	f := fibAnswers(t, func(a string) string {
		switch {
		case a == "8.8.8.8":
			return "ip-fibmatch-hostroute-wg0-linux.json"
		case inFirstHalf(a):
			return "ip-fibmatch-capture-half1-linux.json"
		}
		return "ip-fibmatch-capture-half2-linux.json"
	})
	if via, err := NewIPProbe(f.run).DefaultVia(); err != nil || via != "noctis0" {
		t.Fatalf("via = %q, %v", via, err)
	}
	if len(f.calls) < 2 || f.calls[0].args != fibArgs("8.8.8.8") || f.calls[1].args != fibArgs(halfProbes[0][1]) {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestIPProbeAllNarrowIsAnError(t *testing.T) {
	f := fibAnswers(t, func(a string) string {
		if inFirstHalf(a) {
			return "ip-fibmatch-hostroute-wg0-linux.json"
		}
		return "ip-fibmatch-capture-half2-linux.json"
	})
	_, err := NewIPProbe(f.run).DefaultVia()
	if err == nil || !strings.Contains(err.Error(), "narrower than /8") {
		t.Fatalf("err = %v", err)
	}
}

func TestIPProbeHalvesDisagree(t *testing.T) {
	f := fibAnswers(t, func(a string) string {
		if inFirstHalf(a) {
			return "ip-fibmatch-capture-half1-linux.json"
		}
		return "ip-fibmatch-default-linux.json"
	})
	_, err := NewIPProbe(f.run).DefaultVia()
	var split *routeSplit
	if !errors.As(err, &split) || split.A != "noctis0" || split.B != "eth0" {
		t.Fatalf("err = %v", err)
	}
}

func TestIPProbeSkipsWiderHostRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, dst string
		skipped   bool
	}{
		{"slash24", "8.8.8.0/24", true},
		{"slash8", "8.0.0.0/8", false},
		{"slash9", "8.0.0.0/9", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRun{out: map[string]string{}}
			for _, half := range halfProbes {
				for _, a := range half {
					if inFirstHalf(a) {
						f.out[fibArgs(a)] = ipFixture(t, "ip-fibmatch-capture-half1-linux.json")
					} else {
						f.out[fibArgs(a)] = ipFixture(t, "ip-fibmatch-capture-half2-linux.json")
					}
				}
			}
			f.out[fibArgs("8.8.8.8")] = `[{"dst":"` + tc.dst + `","dev":"wg0","flags":[]}]`
			via, err := NewIPProbe(f.run).DefaultVia()
			asked := false
			for _, c := range f.calls {
				if c.args == fibArgs(halfProbes[0][1]) {
					asked = true
				}
			}
			if asked != tc.skipped {
				t.Fatalf("next candidate asked = %v, calls = %v", asked, f.calls)
			}
			if tc.skipped {
				if err != nil || via != "noctis0" {
					t.Fatalf("via = %q, %v", via, err)
				}
				return
			}
			var split *routeSplit
			if !errors.As(err, &split) || split.A != "wg0" || split.B != "noctis0" {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestIPProbeInterfaces(t *testing.T) {
	f := &fakeRun{out: map[string]string{"-j link show": ipFixture(t, "ip-link-linux.json")}}
	p := NewIPProbe(f.run)
	names, err := p.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	has := func(n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
	if !has("lo") || !has("eth0") {
		t.Fatalf("names = %v", names)
	}
	if !p.Exists("eth0") || p.Exists("nope") {
		t.Fatal("Exists")
	}
}

func TestIPProbeIsCapture(t *testing.T) {
	const key = "-j addr show dev noctis0"
	good := ipFixture(t, "ip-addr-noctis0-linux.json")
	probe := func(out string) (RouteProbe, *fakeRun) {
		f := &fakeRun{out: map[string]string{key: out}}
		return NewIPProbe(f.run), f
	}
	p, f := probe(good)
	if !p.IsCapture("noctis0", false) || !p.IsCapture("noctis0", true) {
		t.Fatal("fixture is not the capture")
	}
	f.calls = nil
	if p.IsCapture("eth0", false) || len(f.calls) != 0 {
		t.Fatalf("eth0: calls = %v", f.calls)
	}
	if !strings.Contains(good, `"mtu":9000`) || !strings.Contains(good, `"local":"fdfe:dcba:9876::1"`) {
		t.Fatal("fixture changed")
	}
	p, _ = probe(strings.Replace(good, `"mtu":9000`, `"mtu":1500`, 1))
	if p.IsCapture("noctis0", false) {
		t.Fatal("mtu 1500 accepted")
	}
	p, _ = probe(strings.Replace(good, `"local":"fdfe:dcba:9876::1"`, `"local":"fd00::1"`, 1))
	if p.IsCapture("noctis0", true) || !p.IsCapture("noctis0", false) {
		t.Fatal("inet6 handling")
	}
	noInet := strings.Replace(good, `"local":"172.19.0.1"`, `"local":"10.9.9.9"`, 1)
	if noInet == good {
		t.Fatal("fixture changed")
	}
	p, _ = probe(noInet)
	if p.IsCapture("noctis0", false) || p.IsCapture("noctis0", true) {
		t.Fatal("capture accepted without its inet address")
	}
}

func TestIPProbeBadOutput(t *testing.T) {
	f := &fakeRun{err: map[string]error{fibArgs(halfProbes[0][0]): errors.New("boom")}}
	if _, err := NewIPProbe(f.run).DefaultVia(); err == nil || !strings.Contains(err.Error(), "ip -j route get fibmatch") {
		t.Fatalf("err = %v", err)
	}
	f = &fakeRun{out: map[string]string{fibArgs(halfProbes[0][0]): "[]"}}
	if _, err := NewIPProbe(f.run).DefaultVia(); err == nil {
		t.Fatal("empty array accepted")
	}
	for _, out := range []string{"not json", `[{"dst":"default","flags":[]}]`} {
		f = fibAnswers(t, func(string) string { return "ip-fibmatch-default-linux.json" })
		for _, half := range halfProbes {
			for _, a := range half {
				f.out[fibArgs(a)] = out
			}
		}
		if _, err := NewIPProbe(f.run).DefaultVia(); err == nil {
			t.Fatalf("%q accepted", out)
		}
	}
}
