package privileged

import (
	"encoding/json"
	"time"
)

// Version is the protocol's major version. A request naming a different major is
// refused rather than guessed at (§4.5): a client and a broker that disagree on
// the shape of a mutating request must not proceed.
const Version = 1

// The message and nesting limits (§4.5). A request larger than MaxMessage or
// nested past MaxDepth is refused before it is decoded, so a malformed or
// hostile peer cannot make the reader allocate without bound.
const (
	MaxMessage = 1 << 20 // 1 MiB
	MaxDepth   = 32
)

// Op is one operation the broker performs. The set is fixed (§4.5): a scope
// lease, the two reversible proxy operations, the two TUN operations and the
// capture's two reads, a status read, and a recovery.
type Op string

const (
	OpScopeAcquire Op = "scope.acquire"
	OpScopeRelease Op = "scope.release"
	OpProxyApply   Op = "proxy.apply"
	OpProxyRestore Op = "proxy.restore"
	OpTUNStart     Op = "tun.start"
	OpTUNStop      Op = "tun.stop"
	// OpTUNGateway reads the capture's gateway credentials and phase. Any
	// authorised owner may: the gateway is how every session on the machine
	// leaves it while the capture is up, not only the one that raised it.
	OpTUNGateway Op = "tun.gateway"
	// OpTUNWatch long-polls the capture's state until its generation passes the
	// caller's (WatchSpec) or the request's deadline, capped at MaxWatch.
	OpTUNWatch Op = "tun.watch"
	OpStatus   Op = "status"
	// OpServiceDrain reserves an idle broker until the administrator disconnects.
	OpServiceDrain Op = "service.drain"
	OpRecover      Op = "recover"
)

// known reports whether o is an operation the broker defines.
func (o Op) known() bool {
	switch o {
	case OpScopeAcquire, OpScopeRelease, OpProxyApply, OpProxyRestore,
		OpTUNStart, OpTUNStop, OpTUNGateway, OpTUNWatch, OpStatus, OpRecover, OpServiceDrain:
		return true
	}
	return false
}

// mutating reports whether o changes machine state. Only one mutating request
// may be in flight per scope (§4.5); reads and the scope lease itself do not
// count. The capture's reads are reads: a watch that held the slot would hold
// off the very stop or restart it is waiting to see.
func (o Op) mutating() bool {
	switch o {
	case OpProxyApply, OpProxyRestore, OpTUNStart, OpTUNStop:
		return true
	}
	return false
}

// Request is one call from the owner to the broker. Spec is the typed body for
// the op, re-validated by the broker; it never carries a path, an executable or
// a URL.
type Request struct {
	Version    int             `json:"version"`
	ID         string          `json:"id"`
	Scope      string          `json:"scope,omitempty"`
	Session    string          `json:"session,omitempty"`
	Generation uint64          `json:"generation"`
	DeadlineMs int64           `json:"deadlineMs,omitempty"`
	Op         Op              `json:"op"`
	Spec       json.RawMessage `json:"spec,omitempty"`
}

// Phase is where a response sits in an operation's life (§4.5): a mutating call
// is accepted, then either completed or rolled back; a read completes at once;
// anything refused is an error.
type Phase string

const (
	PhaseAccepted   Phase = "accepted"
	PhaseCompleted  Phase = "completed"
	PhaseRolledBack Phase = "rolled_back"
	PhaseError      Phase = "error"
)

// Response is one reply to a request. A mutating op yields an accepted response
// and then a terminal one; the terminal one carries the read body, or the error.
type Response struct {
	ID         string          `json:"id"`
	Generation uint64          `json:"generation"`
	Phase      Phase           `json:"phase"`
	Error      *Error          `json:"error,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

// Error is a refusal or failure, with a stable code the caller can branch on and
// a message it only shows.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// The stable error codes (§4.5). They are not localised and a client may match
// on them.
const (
	CodeBadVersion  = "bad_version" // the request's major is not this broker's
	CodeBadRequest  = "bad_request" // malformed, or a spec that failed validation
	CodeUnknownOp   = "unknown_op"  // an operation this broker does not define
	CodeScopeBusy   = "scope_busy"  // a mutating op is already in flight for the scope
	CodeScopeHeld   = "scope_held"  // the scope is leased by another owner
	CodeNoScope     = "no_scope"    // an op that needs a lease the caller does not hold
	CodeUnsupported = "unsupported" // the operation is not built on this platform yet
	CodeInternal    = "internal"    // the broker failed to carry the operation out
	CodeDenied      = "denied"      // the peer is not authorised to drive this broker
	CodeNoTUN       = "no_tun"      // a capture read with no capture up
	// CodeRestoreFailed: a teardown did not finish and the filter is kept.
	CodeRestoreFailed = "restore_failed"
)

// MaxWatch is the longest a tun.watch waits. A request with no deadline gets
// it, and a longer one is cut to it, so a watcher re-asks often enough to
// notice a broker that has gone.
const MaxWatch = 30 * time.Second

// TUNPhase is where the machine's capture is (§5). Off is no capture; every
// other phase is a capture that exists, so its gateway is the way out.
type TUNPhase string

const (
	PhaseOff        TUNPhase = "off"
	PhasePreparing  TUNPhase = "preparing"
	PhaseActive     TUNPhase = "active"
	PhaseBlocked    TUNPhase = "blocked"    // fail-closed: the filter holds and nothing leaves
	PhaseRecovering TUNPhase = "recovering" // a capture being brought back after a fault
)

// TUNInfo is the capture as the broker holds it: the interface the kernel gave
// it, the gateway sessions dial out through, the generation that moves on every
// change a session must react to, and the phase.
type TUNInfo struct {
	Interface string   `json:"interface,omitempty"`
	Gateway   Upstream `json:"gateway,omitzero"`
	Gen       uint64   `json:"gen"`
	Phase     TUNPhase `json:"phase"`
	// Warning is what the broker could not do and went on without, in one line
	// it has already sanitised (today: the system's DNS was not pointed at the
	// capture, so lookups by name fail while the filter keeps everything closed).
	// Optional both ways, so a broker and a client of different versions agree.
	Warning string `json:"warning,omitempty"`
	// Pending is a startup recovery that has not finished (an unreadable
	// journal, a stray filter not yet flushed, a filter not yet shown to be
	// in place, a core that would not die): whatever the phase, Noctis'
	// filters may still hold the network, and nothing may start until the
	// broker's retry finishes it. The phase is recovering unless the
	// recovery had already published blocked. Optional both ways.
	Pending bool `json:"pending,omitempty"`
}

// RecoveryPendingMessage is what a broker answers while its startup recovery
// is pending.
const RecoveryPendingMessage = "the broker is still recovering the filter"

// StatusInfo is what a status read returns: whether a scope is held and what is
// applied under it. It carries no secrets and no paths.
type StatusInfo struct {
	Scopes []ScopeStatus `json:"scopes"`
	// TUN is the capture's state whether or not a scope is held for it: a
	// capture recovered for a session that has not come back yet has no
	// lease, and is not off. Nil from a broker that cannot run one. Its
	// Gateway is always zero on the wire, as under a scope.
	TUN *TUNInfo `json:"tun,omitempty"`
	// BrokerVersion and BrokerBuild name the service answering: its release
	// version and the first twelve hex of its binary's SHA-256, so a client can
	// tell an installed service from the one it shipped with. Empty from a
	// broker that predates them.
	BrokerVersion string `json:"brokerVersion,omitempty"`
	BrokerBuild   string `json:"brokerBuild,omitempty"`
	// BootNotice is set when the broker started at boot with the network
	// already up (networking in the initramfs): until its filter loaded, early
	// system services could send. One sanitised line; optional both ways.
	BootNotice string `json:"bootNotice,omitempty"`
}

// ScopeStatus is one leased scope and what the broker holds under it.
type ScopeStatus struct {
	Scope   string `json:"scope"`
	Kind    string `json:"kind"`
	Applied string `json:"applied,omitempty"` // "proxy" | "tun" | ""
	// TUN is the capture's state under a tun scope. Its Gateway is always zero
	// here: status carries no secrets, and the credentials are tun.gateway's.
	TUN *TUNInfo `json:"tun,omitempty"`
}

// RecoveryReport is what a recovery did, so a client can say more than that it
// completed. A restore is per machine setting: some go back, and some were
// changed by something else since they were applied and are left alone (§3.4).
type RecoveryReport struct {
	// Restored names the settings put back; Conflicts names those left as
	// somebody else's change. Both are across every transaction touched: a
	// client asks what happened to the machine, not how it was filed.
	Restored  []string `json:"restored,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	// Transactions is how many journals were acted on.
	Transactions int `json:"transactions"`
	// Unreadable counts journals that could not be read at all. They are
	// reported rather than treated as a failed recovery: the ones that could be
	// read have been put back, and the unreadable files are left on disk to be
	// looked at rather than quietly removed.
	Unreadable int `json:"unreadable,omitempty"`
}
