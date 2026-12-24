package privileged

import (
	"errors"
	"strings"
	"testing"
)

// While the service is drained for an uninstall nothing may start work that
// the uninstall would then have to cut: a release and a recovery are refused
// with the drain's own words, and the refusal changes nothing.
func TestDrainRefusesReleaseAndRecover(t *testing.T) {
	eff := &fakeEffects{}
	b := NewBroker(eff)
	drain := Request{Version: Version, Op: OpServiceDrain}
	if r := b.drain(drain, 1, true); r.Error != nil {
		t.Fatal(r.Error)
	}
	calls := eff.count()
	for name, req := range map[string]Request{
		"release": {Version: Version, Scope: "machine", Op: OpScopeRelease},
		"recover": {Version: Version, Op: OpRecover},
	} {
		r := b.handle(req, 2)[0]
		if r.Error == nil || r.Error.Code != CodeScopeBusy || !strings.Contains(r.Error.Message, "draining for uninstall") {
			t.Errorf("%s while draining: %+v", name, r)
		}
	}
	if eff.count() != calls {
		t.Errorf("a refused request reached the effects: %q", eff.calls)
	}
}

// A drain that finds the service busy, or cannot tell, gives its hold back so
// the next attempt is not refused by the last one.
func TestDrainGivesTheHoldBackWhenNotIdle(t *testing.T) {
	drain := Request{Version: Version, Op: OpServiceDrain}
	t.Run("a session is live", func(t *testing.T) {
		eff := &fakeEffects{status: StatusInfo{Scopes: []ScopeStatus{{Scope: "machine/tun", Kind: "tun"}}}}
		b := NewBroker(eff)
		r := b.drain(drain, 1, true)
		if r.Error == nil || r.Error.Code != CodeScopeBusy || r.Error.Message != "a session or capture is still active" {
			t.Fatalf("drain: %+v", r)
		}
		if b.draining != 0 {
			t.Error("a refused drain kept its hold")
		}
	})
	t.Run("the status cannot be read", func(t *testing.T) {
		eff := &fakeEffects{statusErr: errors.New("journal unreadable")}
		b := NewBroker(eff)
		r := b.drain(drain, 1, true)
		if r.Error == nil || !strings.Contains(r.Error.Message, "journal unreadable") {
			t.Fatalf("drain: %+v", r)
		}
		if b.draining != 0 {
			t.Error("a failed drain kept its hold")
		}
	})
}

// The client reads what a drain, a recovery and a failed answer say.
func TestClientAnswersOfDrainAndRecover(t *testing.T) {
	ok := Response{ID: "r1", Generation: 1, Phase: PhaseCompleted}
	if err := NewClient(&scriptConn{frames(t, ok)}).Drain(); err != nil {
		t.Errorf("drain: %v", err)
	}
	denied := Response{ID: "r1", Generation: 1, Phase: PhaseError, Error: &Error{Code: CodeDenied, Message: "not an administrator"}}
	if err := NewClient(&scriptConn{frames(t, denied)}).Drain(); code(err) != CodeDenied {
		t.Errorf("a refused drain: %v", err)
	}
	// An error answer that names no error is still an error, and says which phase.
	bare := Response{ID: "r1", Generation: 1, Phase: PhaseError}
	if err := NewClient(&scriptConn{frames(t, bare)}).Drain(); err == nil || !strings.Contains(err.Error(), "broker error with no error detail") {
		t.Errorf("an answer with no detail: %v", err)
	}
	// A recovery report that is not one is not returned as an empty one.
	junk := Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: []byte(`"not a report"`)}
	if rep, err := NewClient(&scriptConn{frames(t, junk)}).Recover(); err == nil || rep.Transactions != 0 {
		t.Errorf("a malformed report: %+v, %v", rep, err)
	}
}

// What cannot be encoded is an error before anything is sent.
func TestUnencodableValuesAreRefused(t *testing.T) {
	var sent strings.Builder
	if err := writeFrame(&sent, make(chan int)); err == nil || sent.Len() != 0 {
		t.Errorf("writeFrame: %v, wrote %d bytes", err, sent.Len())
	}
	conn := &scriptConn{frames(t)}
	cl := NewClient(conn)
	if _, err := cl.doWithin(OpProxyApply, "machine", make(chan int), 0, 0); err == nil {
		t.Error("a spec that cannot be encoded was sent")
	}
}

// The system root a test installs moves the paths and gives a pipe a name of
// its own, so a test never meets a service that is installed on the machine.
func TestSystemRootForTests(t *testing.T) {
	old := SystemRoot()
	t.Cleanup(func() { SetSystemRootForTests(old) })
	SetSystemRootForTests("/tmp/noctis-root")
	if SystemRoot() != "/tmp/noctis-root" {
		t.Errorf("SystemRoot = %q", SystemRoot())
	}
	if got := DefaultEndpoint("windows"); got != `\\.\pipe\noctis-broker-noctis-root` {
		t.Errorf("windows endpoint under a test root = %q", got)
	}
	SetSystemRootForTests(old)
	if got := DefaultEndpoint("windows"); got != `\\.\pipe\noctis-broker` {
		t.Errorf("windows endpoint = %q", got)
	}
}
