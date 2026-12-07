package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/testcore"
)

func fast(t *testing.T) {
	t.Helper()
	// The tests poll quickly; PollInterval is a const, so they wait real
	// intervals — short ones are what the cases below need.
}

func TestAskAndAnswer(t *testing.T) {
	fast(t)
	run := t.TempDir()
	m := Open(run, "s1")
	// The owner watches; the asker asks; the owner accepts once.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// got is touched by both the owner's Watch goroutine and this one, so it is
	// read and written under a lock; seen orders those reads after the append.
	var mu sync.Mutex
	var got []Request
	seen := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		m.Watch(ctx, 4242, func(r Request) {
			mu.Lock()
			got = append(got, r)
			mu.Unlock()
			seen <- struct{}{}
		})
		close(done)
	}()
	ack, err := m.Ask(context.Background(), 777, 5*time.Second)
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if ack.Outcome != Accepted || ack.OwnerPID != 4242 || ack.RequestID == "" || ack.At == 0 {
		t.Errorf("ack = %+v", ack)
	}
	// Ask returns on the ack, which the owner writes just before onStop runs;
	// wait for the callback so this read is ordered after the append.
	select {
	case <-seen:
	case <-time.After(2 * time.Second):
		t.Fatal("owner never recorded the request")
	}
	mu.Lock()
	if len(got) != 1 || got[0].From != 777 || got[0].Type != "stop" || got[0].SessionID != "s1" {
		t.Errorf("owner saw %+v", got)
	}
	mu.Unlock()
	// A second asker while stopping is told so.
	_, err = m.Ask(context.Background(), 778, 5*time.Second)
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "already stopping") {
		t.Errorf("second ask: %v", err)
	}
	cancel()
	<-done
	mu.Lock()
	if len(got) != 1 {
		t.Errorf("onStop ran %d times", len(got))
	}
	mu.Unlock()
	// Files are private; Remove clears the mailbox.
	entries, _ := os.ReadDir(m.Dir())
	if len(entries) != 4 {
		t.Errorf("%d files in the mailbox", len(entries))
	}
	for _, e := range entries {
		if p := testcore.OwnerOnly(filepath.Join(m.Dir(), e.Name())); p != "" {
			t.Errorf("%s: %s", e.Name(), p)
		}
	}
	if err := m.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Dir()); !os.IsNotExist(err) {
		t.Error("the mailbox survived Remove")
	}
}

func TestAskWithoutAnOwner(t *testing.T) {
	m := Open(t.TempDir(), "s1")
	start := time.Now()
	_, err := m.Ask(context.Background(), 1, 300*time.Millisecond)
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("the wait was not bounded")
	}
	// Cancelled before the deadline.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := m.Ask(ctx, 1, time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// The default deadline applies when none is given; the request still
	// lands.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	_, err = m.Ask(ctx2, 1, 0)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("default deadline: %v", err)
	}
	entries, _ := os.ReadDir(m.Dir())
	if len(entries) != 3 {
		t.Errorf("%d requests written", len(entries))
	}
}

func TestAskWriteFailures(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(file, "run"), "s1").Ask(context.Background(), 1, time.Second); err == nil {
		t.Error("a mailbox under a file was created")
	}
	if os.Getuid() != 0 {
		run := t.TempDir()
		m := Open(run, "s1")
		if err := os.MkdirAll(m.Dir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(m.Dir(), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(m.Dir(), 0o700) })
		if _, err := m.Ask(context.Background(), 1, time.Second); err == nil {
			t.Error("a request was written into a read-only mailbox")
		}
	}
}

func TestPendingRejectsWhatItCannotServe(t *testing.T) {
	m := Open(t.TempDir(), "s1")
	if err := os.MkdirAll(m.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(m.Dir(), name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("bad.request.json", "{not json")
	write("other.request.json", `{"requestID":"other","sessionID":"s2","type":"stop"}`)
	write("kill.request.json", `{"requestID":"kill","sessionID":"s1","type":"kill"}`)
	write("late.request.json", `{"requestID":"late","sessionID":"s1","type":"stop","deadline":1}`)
	write("mismatch.request.json", `{"requestID":"nope","sessionID":"s1","type":"stop"}`)
	write("good.request.json", `{"requestID":"good","sessionID":"s1","type":"stop","deadline":0}`)
	write("answered.request.json", `{"requestID":"answered","sessionID":"s1","type":"stop"}`)
	write("answered.ack.json", `{"requestID":"answered","outcome":"accepted"}`)
	write("notes.txt", "ignored")
	if err := os.Mkdir(filepath.Join(m.Dir(), "dir.request.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("big.request.json", strings.Repeat(" ", int(MaxRequestSize)+1))
	pending, err := m.Pending(99)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].RequestID != "good" {
		t.Errorf("pending = %+v", pending)
	}
	for id, want := range map[string]string{"bad": "not JSON", "other": "another session", "kill": "only stop", "late": "expired", "mismatch": "does not match", "big": "unreadable"} {
		ack, err := m.readAck(id)
		if err != nil || ack.Outcome != Rejected || !strings.Contains(ack.Reason, want) || ack.OwnerPID != 99 {
			t.Errorf("%s: ack = %+v (%v)", id, ack, err)
		}
	}
	if _, err := m.readAck("good"); err == nil {
		t.Error("the good request was answered by Pending")
	}
	// An unreadable ack is an error to the asker, who keeps waiting.
	write("good.ack.json", "{not json")
	if _, err := m.readAck("good"); err == nil {
		t.Error("a broken ack read")
	}
	// No mailbox at all is nothing pending; a file for a mailbox is an error.
	if p, err := Open(t.TempDir(), "s9").Pending(1); err != nil || p != nil {
		t.Errorf("absent mailbox: %v %v", p, err)
	}
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Mailbox{dir: f}).Pending(1); err == nil {
		t.Error("a file for a mailbox listed fine")
	}
}

func TestNowIsAClock(t *testing.T) {
	if Now().IsZero() {
		t.Error("Now is zero")
	}
}
