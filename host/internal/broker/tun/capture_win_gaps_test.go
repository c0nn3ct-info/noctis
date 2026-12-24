package tun

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The removal is checked by a second look; one that fails is an error, not a
// success: the device may still be there.
func TestClearCaptureDeviceLookupFailsAfterRemoval(t *testing.T) {
	calls := 0
	removed := 0
	api := captureDeviceAPI{
		find: func(string) (bool, bool, error) {
			calls++
			if calls == 1 {
				return true, false, nil
			}
			return false, false, errors.New("setupapi broke")
		},
		remove: func(string) error { removed++; return nil },
		wait:   200 * time.Millisecond, poll: 50 * time.Millisecond,
		sleep: func(time.Duration) {},
	}
	err := clearCaptureDevice(api)
	if err == nil || !strings.Contains(err.Error(), "looking up") || !strings.Contains(err.Error(), "setupapi broke") || removed != 1 {
		t.Fatalf("err %v, removed %d", err, removed)
	}
}

// A listing with no adapter of the capture's name never makes it the capture,
// whatever else is on the machine.
func TestWinProbeIsCaptureNeedsItsAdapter(t *testing.T) {
	ads := winAdapters()
	p := winProbe{adapters: func() ([]netAdapter, error) { return ads[:1], nil }}
	if p.IsCapture("noctis0", false) {
		t.Fatal("an absent adapter is the capture")
	}
}

// The second listing, which proves no route is left, may fail too.
func TestWinRouteCleanerSecondListingFails(t *testing.T) {
	f := &fakeRoutes{rows: coreRoutes(), luid: 77}
	api := f.api()
	list := api.list
	calls := 0
	api.list = func() ([]winRoute, error) {
		calls++
		if calls > 1 {
			return nil, errors.New("table gone")
		}
		return list()
	}
	err := cleanWinRoutes(api)()
	if err == nil || !strings.Contains(err.Error(), "listing routes: table gone") {
		t.Fatalf("err %v", err)
	}
	if len(f.deleted) != 2 {
		t.Fatalf("deleted %v", f.deleted)
	}
}

// Two quotes in a row inside a quoted argument are a literal quote that also
// ends the quoting, the rule syscall's own command-line parser follows (the
// C runtime before 2008): the next quote opens it again.
func TestSplitCommandLineDoubledQuote(t *testing.T) {
	got := splitCommandLine(`x "a""b" c`)
	if want := []string{"x", `a"b c`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
