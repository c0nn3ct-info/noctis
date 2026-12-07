package privileged

import (
	"errors"
	"time"
)

// Effects is the machine work the broker performs — the only part that needs
// elevation. The broker validates and journals a request, then calls one of
// these; nothing else in this package touches the system.
//
// A method takes the scope it operates under and the re-validated spec. Applying
// is expected to read a baseline and journal it before it mutates, so Restore
// can put the machine back; the broker owns that journal, not the client.
type Effects interface {
	AcquireScope(scope string, spec ScopeSpec) error
	ReleaseScope(scope string) error
	ApplyProxy(scope string, spec ProxySpec) error
	RestoreProxy(scope string) error
	// StartTUN raises the capture for one session, handing its traffic to the
	// session's upstream, and reports the capture with its gateway.
	StartTUN(scope, session string, spec TUNSpec) (TUNInfo, error)
	StopTUN(scope string) error
	// TUNState is the capture as it stands, gateway included; PhaseOff when
	// there is none.
	TUNState() (TUNInfo, error)
	// WatchTUN waits until the capture's generation passes sinceGen or the
	// deadline comes, and reports the state either way. It must not hold
	// anything another request needs while it waits. It reads the generation
	// and takes what it waits on under the same lock that bumps the generation,
	// so a change landing between the two is never missed.
	WatchTUN(sinceGen uint64, deadline time.Time) (TUNInfo, error)
	Status() (StatusInfo, error)
	// Recover puts back whatever a gone owner left, and says what it did.
	Recover() (RecoveryReport, error)
}

// ErrUnsupported is what an operation returns when it is not built on this
// platform yet. The broker turns it into a CodeUnsupported response, and mode 3
// stays refused rather than half-applied.
var ErrUnsupported = errors.New("not built on this platform yet")

// ErrRestoreFailed is a teardown that could not finish: the fail-closed filter
// is kept, so nothing leaks, but the machine is not put back. The broker
// reports it as CodeRestoreFailed rather than as a rollback, because it is not
// one, and a recovery can try again.
var ErrRestoreFailed = errors.New("restore failed; the filter is kept")

// Unsupported is the Effects used until the real per-OS operations land: it
// leases and reads (which change nothing) but refuses every mutation, so the
// protocol, the framing and both sides can be exercised end to end without a
// device, a route or a filter ever being touched. The real device work — utun,
// wintun, tun, the routes, the DNS, the fail-closed filter (G14) — replaces this
// on each platform in milestone IV.
type Unsupported struct{}

func (Unsupported) AcquireScope(string, ScopeSpec) error { return nil }
func (Unsupported) ReleaseScope(string) error            { return nil }
func (Unsupported) ApplyProxy(string, ProxySpec) error   { return ErrUnsupported }
func (Unsupported) RestoreProxy(string) error            { return ErrUnsupported }
func (Unsupported) StopTUN(string) error                 { return ErrUnsupported }
func (Unsupported) Status() (StatusInfo, error)          { return StatusInfo{}, nil }
func (Unsupported) Recover() (RecoveryReport, error)     { return RecoveryReport{}, nil }

func (Unsupported) StartTUN(string, string, TUNSpec) (TUNInfo, error) {
	return TUNInfo{}, ErrUnsupported
}

// The capture's reads are refused too, rather than reporting a capture that is
// off: "off" would tell a session the machine is safe to leave directly, which
// a broker that cannot see the capture has no business saying.
func (Unsupported) TUNState() (TUNInfo, error)                  { return TUNInfo{}, ErrUnsupported }
func (Unsupported) WatchTUN(uint64, time.Time) (TUNInfo, error) { return TUNInfo{}, ErrUnsupported }
