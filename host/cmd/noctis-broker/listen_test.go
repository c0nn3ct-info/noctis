package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// listenSeams makes the endpoint fail fails times and then listen on a
// loopback TCP socket in its place, retrying every few milliseconds, with the
// retry on as it is on Windows. It returns that socket and how many times the
// endpoint was asked for.
func listenSeams(t *testing.T, fails int) (net.Listener, func() int) {
	t.Helper()
	real, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = real.Close() })
	oldListen, oldRetry, oldEvery := listenEndpoint, retryListen, listenRetry
	t.Cleanup(func() { listenEndpoint, retryListen, listenRetry = oldListen, oldRetry, oldEvery })
	var mu sync.Mutex
	calls := 0
	listenEndpoint = func(string) (net.Listener, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if fails < 0 || calls <= fails {
			return nil, errors.New("Access is denied.")
		}
		return real, nil
	}
	retryListen, listenRetry = true, 5*time.Millisecond
	return real, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

// A pipe name another process holds does not keep the broker from starting
// (review C7): the listener comes back at once, the endpoint is tried again
// until it opens, the failure is logged once and the success once, and only
// then is anything accepted.
func TestOpenListenerRetriesUntilItListens(t *testing.T) {
	real, calls := listenSeams(t, 3)
	var out syncBuilder
	l, err := openListener(context.Background(), `\\.\pipe\noctis-broker`, &out)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Addr().String() != `\\.\pipe\noctis-broker` {
		t.Errorf("addr %q", l.Addr())
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for calls() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("the endpoint was tried %d times", calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
	c, err := net.Dial("tcp", real.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case s := <-accepted:
		s.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was accepted once the endpoint opened")
	}
	log := out.String()
	if strings.Count(log, "Access is denied.") != 1 || strings.Count(log, "now listening") != 1 {
		t.Errorf("log:\n%s", log)
	}
}

// Off Windows a failed listen is the start's failure, as before.
func TestOpenListenerFailsAtOnceWithoutRetry(t *testing.T) {
	listenSeams(t, 1)
	retryListen = false
	var out syncBuilder
	if l, err := openListener(context.Background(), "/run/noctis/broker.sock", &out); err == nil {
		l.Close()
		t.Fatal("a failed listen was not reported")
	}
}

// A stop before the endpoint opens ends the wait: Accept returns ErrClosed and
// the retry stops.
func TestRetryListenerClosedWhileWaiting(t *testing.T) {
	_, calls := listenSeams(t, -1)
	var out syncBuilder
	ctx, cancel := context.WithCancel(context.Background())
	l, err := openListener(ctx, `\\.\pipe\noctis-broker`, &out)
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { _, err := l.Accept(); errc <- err }()
	time.Sleep(20 * time.Millisecond)
	_ = l.Close()
	select {
	case err := <-errc:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("accept after close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("accept did not return on close")
	}
	cancel()
	// One attempt may have been under way at the close; none starts after.
	n := calls()
	time.Sleep(50 * time.Millisecond)
	if calls() > n+1 {
		t.Errorf("the endpoint was still tried after the close: %d then %d", n, calls())
	}
}

// The broker's recovery runs and readiness is reported while the endpoint is
// still held by someone else: the grace window and the machine's recovery do
// not wait for the pipe.
func TestServeRecoversBeforeTheEndpointOpens(t *testing.T) {
	listenSeams(t, -1)
	dir := t.TempDir()
	ready := make(chan struct{})
	old := notifyReady
	t.Cleanup(func() { notifyReady = old })
	var once sync.Once
	notifyReady = func() error { once.Do(func() { close(ready) }); return nil }
	var out syncBuilder
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := openListener(ctx, `\\.\pipe\noctis-broker`, &out)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, dir, uidOwners(0), tunFlags{}, &out) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatalf("not ready while the endpoint is held:\n%s", out.String())
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "serving once it opens"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the log claims a listening endpoint:\n%s", out.String())
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return")
	}
}

// syncBuilder is a strings.Builder the retry's goroutine and the test can
// both use.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
