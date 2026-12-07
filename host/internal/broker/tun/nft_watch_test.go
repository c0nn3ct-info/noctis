package tun

import (
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsOurDeletion(t *testing.T) {
	for line, want := range map[string]bool{
		"delete rule inet noctis output handle 4": true,
		"delete set inet noctis __set0":           true,
		"delete chain inet noctis output":         true,
		"delete table inet noctis":                true,
		"add table inet noctis":                   false,
		"add rule inet noctis output handle 4":    false,
		"# new generation 5 by process 1 (nft)":   false,
		"delete table inet filter":                false,
		"delete table inet noctisx":               false,
		"delete table inet noctis-ct":             false,
		"":                                        false,
	} {
		if got := isOurDeletion(line); got != want {
			t.Errorf("isOurDeletion(%q) = %v, want %v", line, got, want)
		}
	}
}

func setWatchRestart(t *testing.T, d time.Duration) {
	t.Helper()
	old := watchRestart
	watchRestart = d
	t.Cleanup(func() { watchRestart = old })
}

func TestNFTWatcherReportsDeletions(t *testing.T) {
	setWatchRestart(t, time.Hour)
	out := "add table inet noctis\n# new generation 2 by process 1 (nft)\ndelete rule inet noctis output handle 4\n"
	stop := make(chan struct{})
	defer close(stop)
	ch := NewNFTWatcher(func() (io.ReadCloser, func() error, error) {
		return io.NopCloser(strings.NewReader(out)), func() error { return nil }, nil
	})(stop)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no report")
	}
	select {
	case <-ch:
		t.Fatal("a second report")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNFTWatcherStopsTheProcess(t *testing.T) {
	pr, pw := io.Pipe()
	var called atomic.Bool
	stop := make(chan struct{})
	NewNFTWatcher(func() (io.ReadCloser, func() error, error) {
		return pr, func() error { called.Store(true); return pw.Close() }, nil
	})(stop)
	time.Sleep(20 * time.Millisecond)
	close(stop)
	waitFor(t, "the stop func", called.Load)
}

func TestNFTWatcherRestartsAfterExit(t *testing.T) {
	setWatchRestart(t, 10*time.Millisecond)
	var mu sync.Mutex
	n := 0
	stop := make(chan struct{})
	NewNFTWatcher(func() (io.ReadCloser, func() error, error) {
		mu.Lock()
		n++
		mu.Unlock()
		return io.NopCloser(strings.NewReader("")), func() error { return nil }, nil
	})(stop)
	waitFor(t, "three starts", func() bool { mu.Lock(); defer mu.Unlock(); return n >= 3 })
	close(stop)
}

func TestNFTWatcherClosesItsChannelWhenStopped(t *testing.T) {
	pr, pw := io.Pipe()
	var called atomic.Bool
	stop := make(chan struct{})
	ch := NewNFTWatcher(func() (io.ReadCloser, func() error, error) {
		return pr, func() error { called.Store(true); return pw.Close() }, nil
	})(stop)
	time.Sleep(20 * time.Millisecond)
	close(stop)
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("a report instead of a close")
		}
	case <-time.After(time.Second):
		t.Fatal("the channel was not closed")
	}
	if !called.Load() {
		t.Fatal("the channel closed before the stop func ran")
	}
}
