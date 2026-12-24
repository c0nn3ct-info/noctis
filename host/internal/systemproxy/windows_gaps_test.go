package systemproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// failingWininet is the fake with writes and the change notification made to
// fail.
type failingWininet struct {
	*fakeWininet
	setErr, notifyErr error
}

func (f *failingWininet) set(conn string, raw wininetRaw) error {
	if f.setErr != nil {
		f.calls = append(f.calls, "set "+conn)
		return f.setErr
	}
	return f.fakeWininet.set(conn, raw)
}

func (f *failingWininet) notify() error {
	if f.notifyErr != nil {
		f.calls = append(f.calls, "notify")
		return f.notifyErr
	}
	return f.fakeWininet.notify()
}

func newFailingWininet() *failingWininet {
	return &failingWininet{fakeWininet: &fakeWininet{settings: map[string]wininetRaw{"": {Flags: winDirect}}}}
}

func TestWininetWriteFailures(t *testing.T) {
	ctx := t.Context()
	want := Service{ID: "", Web: Proxy{"localhost", 8000, true}}

	api := newFailingWininet()
	api.setErr = errors.New("access denied")
	_, err := (&windowsBackend{api}).ApplyService(ctx, want)
	if !errors.Is(err, api.setErr) || !strings.Contains(err.Error(), `set WinINet connection ""`) {
		t.Fatalf("set: %v", err)
	}
	// A write that failed is not announced to the programs listening.
	for _, c := range api.calls {
		if c == "notify" {
			t.Fatalf("notified after a failed write: %v", api.calls)
		}
	}

	api = newFailingWininet()
	api.notifyErr = errors.New("broadcast failed")
	if _, err := (&windowsBackend{api}).ApplyService(ctx, want); !errors.Is(err, api.notifyErr) {
		t.Fatalf("notify: %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	api = newFailingWininet()
	if _, err := (&windowsBackend{api}).ApplyService(cancelled, want); !errors.Is(err, context.Canceled) || len(api.calls) != 0 {
		t.Fatalf("a cancelled write: %v, calls %v", err, api.calls)
	}
}

func TestWininetReadRefusals(t *testing.T) {
	ctx := t.Context()
	api := &fakeWininet{settings: map[string]wininetRaw{"": {}}}
	w := windowsBackend{api}
	for _, name := range []string{"", "RAS: ", "Wi-Fi", "ras: x"} {
		if _, err := w.ReadService(ctx, name); err == nil || !strings.Contains(err.Error(), "unknown WinINet service") {
			t.Errorf("ReadService(%q): %v", name, err)
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("the system was read for a name that is none: %v", api.calls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.ReadService(cancelled, "LAN"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled read: %v", err)
	}
	if _, err := w.ReadBaseline(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled baseline: %v", err)
	}
}

// A dial-up or VPN entry that cannot be read fails the whole baseline: a
// baseline missing an entry could not put that entry back.
func TestWininetBaselineFailsOnAnEntry(t *testing.T) {
	api := &fakeWininet{settings: map[string]wininetRaw{"": {}}, entries: []string{"Work VPN"}}
	_, err := (&windowsBackend{api}).ReadBaseline(t.Context())
	if err == nil || !strings.Contains(err.Error(), `read WinINet connection "Work VPN"`) {
		t.Fatalf("err = %v", err)
	}
}

// Settings that are put back from the journal are written as they were read;
// a journal entry with no native form is applied as a plain service, and one
// whose native form is unreadable is refused before anything is written.
func TestWininetRestoreFromTheJournal(t *testing.T) {
	ctx := t.Context()
	api := &fakeWininet{settings: map[string]wininetRaw{"": {}}}
	w := windowsBackend{api}

	pac := Service{ID: "", PACURL: "http://wpad/proxy.pac", PACEnabled: true, AutoDiscovery: true}
	got, err := w.RestoreService(ctx, pac)
	if err != nil {
		t.Fatal(err)
	}
	if api.settings[""].Flags != winDirect|winAutoURL|winAutoDetect || api.settings[""].URL != pac.PACURL {
		t.Fatalf("written %+v", api.settings[""])
	}
	if !got.PACEnabled || !got.AutoDiscovery || got.PACURL != pac.PACURL {
		t.Fatalf("read back %+v", got)
	}

	api.calls = nil
	if _, err := w.RestoreService(ctx, Service{ID: "", Native: "{not json"}); err == nil || !strings.Contains(err.Error(), "decode WinINet settings") {
		t.Fatalf("err = %v", err)
	}
	if len(api.calls) != 0 {
		t.Fatalf("something was written from an unreadable record: %v", api.calls)
	}
}

func TestNewBackendOtherSystems(t *testing.T) {
	b := newBackend("plan9")
	c := b.Capabilities(t.Context())
	if c.Supported || !strings.Contains(c.Reason, "not implemented on plan9") {
		t.Fatalf("caps %+v", c)
	}
	if _, err := b.ReadBaseline(t.Context()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("baseline: %v", err)
	}

	w := newBackend("windows")
	if runtime.GOOS == "windows" {
		if _, ok := w.(*windowsBackend); !ok {
			t.Fatalf("%T", w)
		}
	} else if u, ok := w.(unsupported); !ok || u.goos != "windows" {
		t.Fatalf("%T: a backend that cannot reach WinINet pretends to", w)
	}
}

// The linux backend asks whether dconf is there from the real environment and
// session directories.
func TestNewBackendLinuxDconfProbe(t *testing.T) {
	lb, ok := newBackend("linux").(*linuxBackend)
	if !ok {
		t.Fatal("not the linux backend")
	}
	if got, want := lb.dconf(), hasDconf(os.Getenv, filepath.Glob); got != want {
		t.Fatalf("dconf() = %v, hasDconf = %v", got, want)
	}
}
