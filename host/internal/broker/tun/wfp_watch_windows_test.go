package tun

import (
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"noctis/internal/wf"
)

// The real subscription, against objects of two throw-away providers made in a
// dynamic session (the engine removes them when it closes, also when the test
// dies), so no production or test-provider filter is touched and nothing
// blocks traffic: the filters permit connections to port 1.
func TestWFPWatchLive(t *testing.T) {
	elevated(t)
	mine, other := newGUID(t), newGUID(t)
	var n atomic.Int32
	alive, end, err := wfpSubscribeFor(wfpGUID(mine), "Noctis watch test")(func() { n.Add(1) })
	if err != nil {
		t.Fatalf("subscribing: %v", err)
	}
	ended := false
	defer func() {
		if !ended {
			end()
		}
	}()

	s, err := wf.New(&wf.Options{Name: "Noctis watch test objects", Dynamic: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rule := func(p windows.GUID) *wf.Rule {
		sl := newGUID(t)
		if err := s.AddProvider(&wf.Provider{ID: wf.ProviderID(p), Name: "Noctis watch test"}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddSublayer(&wf.Sublayer{ID: wf.SublayerID(sl), Name: "Noctis watch test", Provider: wf.ProviderID(p)}); err != nil {
			t.Fatal(err)
		}
		return &wf.Rule{ID: wf.RuleID(newGUID(t)), Name: "Noctis watch test", Layer: wf.LayerALEAuthConnectV4,
			Sublayer: wf.SublayerID(sl), Provider: wf.ProviderID(p), Action: wf.ActionPermit,
			Conditions: []*wf.Match{{Field: wf.FieldIPRemotePort, Op: wf.MatchTypeEqual, Value: uint16(1)}}}
	}
	ro, rm := rule(other), rule(mine)

	if err := s.AddRule(ro); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := n.Load(); got != 0 {
		t.Fatalf("%d notifications for another provider's filter", got)
	}
	waitN := func(what string) {
		t.Helper()
		t0 := time.Now()
		for n.Load() == 0 {
			if time.Since(t0) > 2*time.Second {
				t.Fatalf("no notification for %s", what)
			}
			time.Sleep(time.Millisecond)
		}
		t.Logf("%s: notified after %v", what, time.Since(t0))
		n.Store(0)
	}
	if err := s.AddRule(rm); err != nil {
		t.Fatal(err)
	}
	waitN("an add")
	if err := s.DeleteRule(rm.ID); err != nil {
		t.Fatal(err)
	}
	waitN("a delete")
	if err := alive(); err != nil {
		t.Fatalf("alive: %v", err)
	}

	end()
	ended = true
	if err := s.AddRule(rm); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := n.Load(); got != 0 {
		t.Fatalf("%d notifications after the end", got)
	}
}

func newGUID(t *testing.T) windows.GUID {
	t.Helper()
	g, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	return g
}
