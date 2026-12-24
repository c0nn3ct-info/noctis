package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
)

// fakeDial routes by host: "up.example" connects, "slow.example" times out,
// anything else is unreachable. No socket is opened.
func fakeDial(t *testing.T) {
	t.Helper()
	prev := dialContext
	t.Cleanup(func() { dialContext = prev })
	dialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		switch {
		case strings.HasPrefix(address, "up.example:"):
			c, other := net.Pipe()
			_ = other.Close()
			return c, nil
		case strings.HasPrefix(address, "slow.example:"):
			return nil, context.DeadlineExceeded
		default:
			return nil, errors.New("connect: connection refused")
		}
	}
}

func addServer(t *testing.T, a *App, name, host string, port int) {
	t.Helper()
	_, err := a.Store.Update(0, func(st *store.State) error {
		st.Servers = append(st.Servers, &domain.Server{
			ID: name + "-id-0000", Name: name, Host: host, Port: port, Source: "manual",
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPingMixed(t *testing.T) {
	fakeDial(t)
	a := testApp(t)
	addServer(t, a, "Up", "up.example", 443)
	addServer(t, a, "Slow", "slow.example", 443)
	addServer(t, a, "Down", "down.example", 443)
	res, err := a.Ping(context.Background(), nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("got %d results", len(res))
	}
	if !res[0].OK || res[0].Name != "Up" {
		t.Errorf("up = %+v", res[0])
	}
	if res[1].OK || res[1].Error != "timeout" {
		t.Errorf("slow = %+v", res[1])
	}
	if res[2].OK || res[2].Error != "unreachable" {
		t.Errorf("down = %+v", res[2])
	}
}

func TestPingByRefKeepsOrder(t *testing.T) {
	fakeDial(t)
	a := testApp(t)
	addServer(t, a, "A", "up.example", 1)
	addServer(t, a, "B", "up.example", 2)
	res, err := a.Ping(context.Background(), []string{"B", "A"}, 0) // 0 -> default timeout
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Name != "B" || res[1].Name != "A" {
		t.Errorf("order = %+v", res)
	}
}

func TestPingBadRef(t *testing.T) {
	fakeDial(t)
	a := testApp(t)
	if _, err := a.Ping(context.Background(), []string{"ghost"}, time.Second); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v", err)
	}
}

func TestPingNoEndpoint(t *testing.T) {
	fakeDial(t)
	a := testApp(t)
	addServer(t, a, "Blank", "", 0)
	res, err := a.Ping(context.Background(), nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].OK || res[0].Error != "no endpoint" {
		t.Errorf("blank = %+v", res[0])
	}
}

func TestPingEmptyLibrary(t *testing.T) {
	fakeDial(t)
	a := testApp(t)
	res, err := a.Ping(context.Background(), nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Errorf("got %d results", len(res))
	}
}

func TestPingErrTextTimeout(t *testing.T) {
	// A net.Error that reports a timeout folds to "timeout" even when it is not
	// the context deadline.
	if got := pingErrText(timeoutErr{}); got != "timeout" {
		t.Errorf("got %q", got)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// Each answer is reported as it comes, and the last connect going out is said. A
// server that does not answer keeps the next one waiting no longer than its slot,
// and is waited for all the same.
func TestPingEach(t *testing.T) {
	was := pingSlot
	pingSlot = 5 * time.Millisecond
	t.Cleanup(func() { pingSlot = was })
	prev := dialContext
	t.Cleanup(func() { dialContext = prev })
	hold := make(chan struct{})
	dialContext = func(ctx context.Context, _, address string) (net.Conn, error) {
		if strings.HasPrefix(address, "up.example:") {
			c, other := net.Pipe()
			_ = other.Close()
			return c, nil
		}
		<-hold
		return nil, context.DeadlineExceeded
	}
	a := testApp(t)
	for i := range pingConcurrency + 1 {
		addServer(t, a, fmt.Sprintf("dead%02d", i), "dead.example", 443)
	}
	addServer(t, a, "Up", "up.example", 443)
	var mu sync.Mutex
	var got []PingResult
	up, sent := make(chan struct{}), make(chan struct{})
	done := make(chan error)
	go func() {
		done <- a.PingEach(context.Background(), nil, func(r PingResult) {
			mu.Lock()
			got = append(got, r)
			mu.Unlock()
			if r.OK {
				close(up)
			}
		}, func() { close(sent) })
	}()
	for name, ch := range map[string]chan struct{}{"the one that works": up, "the last connect": sent} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s waits for the dead ones", name)
		}
	}
	close(hold)
	if err := <-done; err != nil || len(got) != pingConcurrency+2 {
		t.Errorf("%d answers, %v", len(got), err)
	}
	if err := a.PingEach(context.Background(), []string{"ghost"}, func(PingResult) {}, func() {}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("an unknown server: %v", err)
	}
}
