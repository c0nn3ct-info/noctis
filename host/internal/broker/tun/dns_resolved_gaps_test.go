package tun

import (
	"errors"
	"strings"
	"testing"
)

// When resolv.conf cannot be read the machine is not taken to use resolved:
// without proof, the override is left out rather than applied to a resolver
// that may not honour it.
func TestResolvConfUnreadableIsNotResolved(t *testing.T) {
	for name, env := range map[string]ResolvedEnv{
		"no readlink, no readfile": {},
		"link unreadable, no readfile": {
			Readlink: notALink,
		},
		"link unreadable, file unreadable": {
			Readlink: notALink,
			ReadFile: func(string) ([]byte, error) { return nil, errors.New("permission denied") },
		},
	} {
		env.Resolvectl = (&fakeRun{}).run
		env.Systemctl = systemctlSays("active").run
		if _, err := DetectDNS(env); !errors.Is(err, ErrNoDNSOverride) {
			t.Errorf("%s: %v, want ErrNoDNSOverride", name, err)
		}
	}
}

// With resolvectl missing the overrider fails with a message that says so, and
// nothing runs; a restore does the same.
func TestResolvedOverriderWithoutResolvectl(t *testing.T) {
	useOverrideOS(t, "linux")
	apply, restore := ResolvedOverrider(ResolvedEnv{})
	if err := apply(resolvedWant()); err == nil || !strings.Contains(err.Error(), "resolvectl dns noctis0") || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("apply: %v", err)
	}
	if err := restore(resolvedWant()); err == nil || !strings.Contains(err.Error(), "resolvectl revert noctis0: not installed") {
		t.Errorf("restore: %v", err)
	}
}

func TestResolvedFlusherReportsAFailure(t *testing.T) {
	res := &fakeRun{
		err:    map[string]error{"flush-caches": errors.New("exit 1")},
		errOut: map[string]string{"flush-caches": " no bus \n"},
	}
	err := ResolvedFlusher(ResolvedEnv{Resolvectl: res.run, Systemctl: systemctlSays("active").run})()
	if err == nil || !strings.Contains(err.Error(), "resolvectl flush-caches") || !strings.HasSuffix(err.Error(), ": no bus") {
		t.Fatalf("flush: %v", err)
	}
}

// An override record for a system with no backend is refused, whichever backend
// it names.
func TestCheckOverrideOnAnotherSystem(t *testing.T) {
	useOverrideOS(t, "windows")
	err := checkOverride(DNSOverride{Backend: DNSBackendResolved, Link: CaptureIface, Address: DNSOverrideAddress})
	if err == nil || !strings.Contains(err.Error(), "invalid DNS override for windows") {
		t.Fatalf("got %v", err)
	}
}
