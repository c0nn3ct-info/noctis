package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// restoreFailed is the broker's own refusal of a teardown that did not finish,
// as it arrives over the wire.
var restoreFailed = &privileged.Error{Code: privileged.CodeRestoreFailed, Message: "the anchor would not flush"}

// upModeThree starts a mode-3 session against mode3App's broker.
func upModeThree(t *testing.T) (*App, *recordingConn, *Running) {
	t.Helper()
	a, conn := mode3App(t)
	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	t.Cleanup(func() { r.Stop(context.Background()) })
	return a, conn, r
}

// Retry and Restore act on this process's own mode-3 session; with none they
// say so rather than dialling the broker for nothing.
func TestTUNControlsNeedAModeThreeSession(t *testing.T) {
	a := testApp(t)
	a.Broker = trustedLink{dial: func() (BrokerConn, error) { t.Fatal("dialled with no session"); return nil, nil }}
	if err := a.RetryTUN(); !errors.Is(err, ErrNoTUNSession) {
		t.Errorf("retry with no session = %v", err)
	}
	if err := a.RestoreTUN(); !errors.Is(err, ErrNoTUNSession) {
		t.Errorf("restore with no session = %v", err)
	}
	if !strings.Contains(ErrNoTUNSession.Error(), "mode-3") {
		t.Errorf("the refusal does not name the mode: %v", ErrNoTUNSession)
	}
}

// With no session the state is read on a connection of its own, closed after;
// no capture at all is the off phase, not an error, and a broker that cannot be
// reached is mode 3 being unavailable.
func TestTUNStateWithoutASession(t *testing.T) {
	a := testApp(t)
	conn := &recordingConn{gw: privileged.TUNInfo{Gateway: testGateway, Gen: 2, Phase: privileged.PhaseRecovering}}
	a.Broker = trustedLink{dial: func() (BrokerConn, error) { return conn, nil }}
	info, err := a.TUNState()
	if err != nil || info.Phase != privileged.PhaseRecovering || info.Gateway != (privileged.Upstream{}) {
		t.Errorf("state = %+v, %v", info, err)
	}
	if got := conn.calls(); got != "gateway,close" {
		t.Errorf("broker calls = %s", got)
	}
	conn.gwErr = &privileged.Error{Code: privileged.CodeNoTUN, Message: "no capture is up"}
	if info, err := a.TUNState(); err != nil || info.Phase != privileged.PhaseOff {
		t.Errorf("no capture = %+v, %v", info, err)
	}
	a.Broker = trustedLink{dialErr: errors.New("no socket")}
	if _, err := a.TUNState(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("unreachable broker = %v", err)
	}
}

// A retry is tun.start again, on the lease's connection, with the very spec the
// session was raised with: the core still listens on that upstream.
func TestRetryTUNStartsAgainOnTheLease(t *testing.T) {
	a, conn, r := upModeThree(t)
	first := conn.spec
	conn.info = privileged.TUNInfo{Interface: "utun9", Gateway: testGateway, Gen: 3, Phase: privileged.PhaseActive}
	if err := a.RetryTUN(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := conn.calls(); got != "session,acquire,start,start" {
		t.Errorf("broker calls = %s", got)
	}
	if conn.spec != first {
		t.Errorf("the retry asked for another capture: %+v, was %+v", conn.spec, first)
	}
	if r.tun.info.Interface != "utun9" {
		t.Errorf("the lease kept the old answer: %+v", r.tun.info)
	}
	// A refusal that kept the filter is told apart from any other.
	conn.startErr = restoreFailed
	if err := a.RetryTUN(); !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "would not flush") {
		t.Errorf("retry refused with restore_failed = %v", err)
	}
	conn.startErr = &privileged.Error{Code: privileged.CodeInternal, Message: "capture core exited"}
	if err := a.RetryTUN(); err == nil || errors.Is(err, privileged.ErrRestoreFailed) {
		t.Errorf("an ordinary failed retry = %v", err)
	}
}

// A restore takes the capture down, gives the scope back, and ends the session:
// the machine has its own network again, and nothing tunnels.
func TestRestoreTUNStopsAndDisconnects(t *testing.T) {
	a, conn, r := upModeThree(t)
	if err := a.RestoreTUN(); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := conn.calls(); got != raisedAndGivenBack {
		t.Errorf("broker calls = %s", got)
	}
	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the session outlived its restore")
	}
	if err := a.RetryTUN(); !errors.Is(err, ErrNoTUNSession) {
		t.Errorf("retry after a restore = %v", err)
	}
	// The owner's own Stop afterwards touches the broker no further.
	r.Stop(context.Background())
	if got := conn.calls(); got != raisedAndGivenBack {
		t.Errorf("broker calls after a second stop = %s", got)
	}
}

// A restore the broker could not finish keeps everything: the filter is up, the
// session still owns its lease, and the error says it was a restore failure.
func TestRestoreTUNFailureKeepsTheSession(t *testing.T) {
	a, conn, r := upModeThree(t)
	conn.stopErr = restoreFailed
	err := a.RestoreTUN()
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "would not flush") {
		t.Fatalf("restore failure = %v", err)
	}
	select {
	case <-r.Done():
		t.Fatal("a failed restore ended the session")
	default:
	}
	if got := conn.calls(); got != "session,acquire,start,stop" {
		t.Errorf("broker calls = %s", got)
	}
	// Any other failure is passed on as it came.
	conn.stopErr = &privileged.Error{Code: privileged.CodeInternal, Message: "teardown refused"}
	if err := a.RestoreTUN(); err == nil || errors.Is(err, privileged.ErrRestoreFailed) {
		t.Errorf("an ordinary failed restore = %v", err)
	}
	// The local wrapper's own sentinel is recognised too.
	if err := tunErr(privileged.ErrRestoreFailed); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Errorf("sentinel = %v", err)
	}
}

// The watch runs on a connection of its own, kept between calls; a broken one is
// closed and the next call dials again. Its answer carries no credentials either.
func TestWatchTUNOwnConnection(t *testing.T) {
	a := testApp(t)
	link := &countingLink{make: func() *recordingConn {
		return &recordingConn{watch: privileged.TUNInfo{Gateway: testGateway, Gen: 5, Phase: privileged.PhaseBlocked}}
	}}
	a.Broker = link
	for i := 0; i < 2; i++ {
		info, err := a.WatchTUN(4, time.Second)
		if err != nil || info.Phase != privileged.PhaseBlocked || info.Gen != 5 || info.Gateway != (privileged.Upstream{}) {
			t.Fatalf("watch %d = %+v, %v", i, info, err)
		}
	}
	if len(link.conns) != 1 || link.conns[0].calls() != "watch,watch" {
		t.Fatalf("watch connections = %d", len(link.conns))
	}
	// No capture is the off phase, and the connection is still good.
	link.conns[0].watchErr = &privileged.Error{Code: privileged.CodeNoTUN}
	if info, err := a.WatchTUN(0, time.Second); err != nil || info.Phase != privileged.PhaseOff {
		t.Errorf("watch with no capture = %+v, %v", info, err)
	}
	// A broken connection is closed, and the next watch dials a new one.
	link.conns[0].watchErr = errors.New("read timeout")
	if _, err := a.WatchTUN(0, time.Second); err == nil {
		t.Error("a broken watch reported success")
	}
	if !strings.HasSuffix(link.conns[0].calls(), "watch,close") {
		t.Errorf("the broken connection was kept: %s", link.conns[0].calls())
	}
	if _, err := a.WatchTUN(0, time.Second); err != nil || len(link.conns) != 2 {
		t.Errorf("watch after a break = %v, %d connections", err, len(link.conns))
	}
	link.mu.Lock()
	link.err = errors.New("no socket")
	link.mu.Unlock()
	link.conns[1].watchErr = errors.New("eof")
	_, _ = a.WatchTUN(0, time.Second)
	if _, err := a.WatchTUN(0, time.Second); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("watch with no broker = %v", err)
	}
}
