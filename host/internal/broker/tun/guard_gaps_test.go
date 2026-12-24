package tun

import (
	"errors"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// A filter that cannot be rendered is reported, once, and left as it is: the
// guard does not unload what it cannot describe.
type renderFails struct{ *fakePF }

func (renderFails) Render(string, int, string) (string, error) {
	return "", errors.New("the adapters could not be listed")
}

func TestFilterGuardReportsARenderFailure(t *testing.T) {
	r, _ := guardRig(t, 0, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	anchor, loads := r.pf.loaded(), r.pf.loadCount()
	r.m.cfg.PF = renderFails{r.pf}
	r.m.checkFilter()
	r.m.checkFilter()
	if got := strings.Count(r.reports(), "the adapters could not be listed"); got != 1 {
		t.Fatalf("reported %d times, want once: %q", got, r.reports())
	}
	if r.pf.loaded() != anchor || r.pf.loadCount() != loads {
		t.Fatal("the filter was touched")
	}
}

// A watcher that ends on its own (its channel closes) must not stop the guard
// nor spin it: the periodic check still repairs the filter.
func TestFilterGuardSurvivesAClosedWatcher(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) {
		c.FilterChanges = func(<-chan struct{}) <-chan struct{} {
			ch := make(chan struct{})
			close(ch)
			return ch
		}
		c.FilterCheck = 5 * time.Millisecond
	})
	r.start()
	r.waitPhase(privileged.PhaseActive)
	before := r.pf.loadCount()
	r.pf.vanish()
	waitFor(t, "a reload on the tick", func() bool { return r.pf.loadCount() == before+1 })
	if r.m.State().Phase != privileged.PhaseActive {
		t.Fatalf("phase %s", r.m.State().Phase)
	}
}

// A watcher stopped before nft monitor ever started never starts it.
func TestNFTWatcherStoppedBeforeStarting(t *testing.T) {
	setWatchRestart(t, time.Hour)
	stop := make(chan struct{})
	close(stop)
	started := false
	ch := NewNFTWatcher(func() (io.ReadCloser, func() error, error) {
		started = true
		return nil, nil, errors.New("must not start")
	})(stop)
	if _, ok := <-ch; ok {
		t.Fatal("a report after the stop")
	}
	if started {
		t.Fatal("nft monitor was started after the stop")
	}
}

// Addresses that are neither unicast nor private, like the limited broadcast,
// are no resolver the capture could route.
func TestResolverRefusalBroadcast(t *testing.T) {
	t4, t6 := tunPrefixes()
	if got := resolverRefusal(netip.MustParseAddr("255.255.255.255"), t4, t6, true); got != "not a unicast address" {
		t.Fatalf("refusal %q", got)
	}
}

// A process list that cannot be read makes the recovery refuse to flush: a
// core it could not find may still route through its utun, and the filter is
// then the only guard left.
func TestRecoverUnreadableProcessListKeepsTheFilter(t *testing.T) {
	r, _ := sweeping(t, "", psSays("garbage", nil))
	orphansIn = func(string, string, string, int) ([]int, error) { return nil, errors.New("a line without a pid") }
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "reading the process list to find a left-over capture core: a line without a pid") {
		t.Fatalf("err = %v", err)
	}
	if r.ev.has("pf.flush") {
		t.Fatalf("the filter was flushed: %v", r.ev.list())
	}
	if r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("state %+v", r.m.State())
	}
}
