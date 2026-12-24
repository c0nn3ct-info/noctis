package app

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
)

// plantPorts replaces the two pickers for one test.
func plantPorts(t *testing.T, steady, free func() (int, error)) {
	t.Helper()
	oldSteady, oldFree, oldWait := steadyPort, freePort, portWait
	t.Cleanup(func() { steadyPort, freePort, portWait = oldSteady, oldFree, oldWait })
	steadyPort, freePort, portWait = steady, free, time.Millisecond
}

func gives(p int) func() (int, error) { return func() (int, error) { return p, nil } }

func noPorts() (int, error) { return 0, errors.New("no ports") }

func TestEndpointsFor(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	busy, free := taken.Addr().(*net.TCPAddr).Port, closedPort(t)

	plantPorts(t, gives(20001), gives(5))
	for name, tc := range map[string]struct {
		core       domain.Core
		in         UpInput
		set, kept  store.Ports
		want       []int
		wantPicked store.Ports
		wantBusy   int
	}{
		"asked for":                 {domain.CoreSingBox, UpInput{Port: 1080}, store.Ports{SOCKS: 1}, store.Ports{SOCKS: 2}, []int{1080}, store.Ports{}, 0},
		"set in the preferences":    {domain.CoreXray, UpInput{}, store.Ports{SOCKS: 1, HTTP: 2}, store.Ports{SOCKS: 3, HTTP: 4}, []int{1, 2}, store.Ports{}, 0},
		"the first time":            {domain.CoreMihomo, UpInput{}, store.Ports{}, store.Ports{}, []int{20001}, store.Ports{SOCKS: 20001}, 0},
		"the first time, xray":      {domain.CoreXray, UpInput{}, store.Ports{}, store.Ports{SOCKS: free}, []int{free, 20001}, store.Ports{HTTP: 20001}, 0},
		"kept":                      {domain.CoreSingBox, UpInput{}, store.Ports{}, store.Ports{SOCKS: free}, []int{free}, store.Ports{}, 0},
		"kept, and somebody has it": {domain.CoreSingBox, UpInput{}, store.Ports{}, store.Ports{SOCKS: busy}, []int{20001}, store.Ports{}, busy},
		"any will do":               {domain.CoreSingBox, UpInput{AnyPort: true}, store.Ports{}, store.Ports{SOCKS: free}, []int{5}, store.Ports{}, 0},
	} {
		eps, news, err := endpointsFor(tc.core, tc.in, tc.set, tc.kept)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got := make([]int, 0, 2)
		for _, ep := range eps {
			got = append(got, ep.Port)
		}
		if len(got) != len(tc.want) || got[0] != tc.want[0] || got[len(got)-1] != tc.want[len(tc.want)-1] {
			t.Errorf("%s: ports %v, want %v", name, got, tc.want)
		}
		if news.picked != tc.wantPicked || news.busy != tc.wantBusy {
			t.Errorf("%s: news %+v", name, news)
		}
	}

	steadyPort, freePort = noPorts, noPorts
	for name, in := range map[string]struct {
		core domain.Core
		in   UpInput
	}{
		"sing-box":        {domain.CoreSingBox, UpInput{}},
		"sing-box, any":   {domain.CoreSingBox, UpInput{AnyPort: true}},
		"xray, no second": {domain.CoreXray, UpInput{Port: 1080}},
	} {
		if _, _, err := endpointsFor(in.core, in.in, store.Ports{}, store.Ports{}); err == nil {
			t.Errorf("%s: started with no port to listen on", name)
		}
	}
}

// The real pickers: one keeps to its range, and falls back when the range has
// nothing.
func TestSteadyPort(t *testing.T) {
	if p, err := steadyPort(); err != nil || p < keptLow || p > keptHigh {
		t.Errorf("picked %d, %v", p, err)
	}
	if p, err := freePort(); err != nil || p == 0 {
		t.Errorf("free: %d, %v", p, err)
	}
	old := listenTCP
	t.Cleanup(func() { listenTCP = old })
	listenTCP = func(network, addr string) (net.Listener, error) {
		if addr != "127.0.0.1:0" {
			return nil, errors.New("excluded range")
		}
		return old(network, addr)
	}
	if p, err := steadyPort(); err != nil || p == 0 {
		t.Errorf("fallback: %d, %v", p, err)
	}
}

// An address given to a program works at the next connection too.
func TestUpKeepsItsPort(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	port := func(in UpInput) (int, int) {
		t.Helper()
		in.Ref = "Frankfurt"
		r, err := a.Up(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Stop(context.Background())
		return r.Endpoints[0].Port, r.BusyPort
	}
	first, _ := port(UpInput{})
	if second, busy := port(UpInput{}); second != first || busy != 0 {
		t.Errorf("listened on %d, then on %d (busy %d)", first, second, busy)
	}
	if other, _ := port(UpInput{AnyPort: true}); other == first {
		t.Errorf("a session that takes any port took the kept one")
	}
	st, err := a.Store.Read()
	if err != nil || st.KeptPorts.SOCKS != first {
		t.Fatalf("kept %+v, %v", st.KeptPorts, err)
	}
	// Somebody else sits on it: this session moves, the kept port stays.
	portWaitWas := portWait
	portWait = time.Millisecond
	t.Cleanup(func() { portWait = portWaitWas })
	l, err := net.Listen("tcp", domain.JoinHostPort("127.0.0.1", first))
	if err != nil {
		t.Fatal(err)
	}
	moved, busy := port(UpInput{})
	_ = l.Close()
	if moved == first || busy != first {
		t.Errorf("listened on %d, busy %d, with %d taken", moved, busy, first)
	}
	if again, busy := port(UpInput{}); again != first || busy != 0 {
		t.Errorf("after it was free again: %d (busy %d), want %d", again, busy, first)
	}
}
