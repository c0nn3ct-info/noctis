package privileged

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Broker serves one connected owner: it validates each request against the
// protocol's limits, enforces the one-mutating-op-per-scope rule and idempotency,
// and dispatches the work to Effects. It touches no machine state itself — that
// is Effects' job, and the real one owns the durable journal.
type Broker struct {
	eff Effects
	mu  sync.Mutex
	// busy holds the scopes with a mutating op in flight.
	busy map[string]bool
	// done caches the terminal response for a finished (owner,scope,id), so a
	// retried request returns the same answer rather than repeating the
	// mutation. The owner is part of the key because request ids are each
	// client's own counter: two owners both open with "r1", and a cache keyed
	// without them would hand the second one the first's answer.
	done map[string]Response
	// leases holds who owns each scope. A scope is one machine-wide resource —
	// the proxy settings, the capture interface — so it has one owner at a
	// time, and a second owner asking for it is refused rather than queued.
	leases map[string]owner
	// nextOwner numbers the connections. It is not persisted: an owner is a
	// live connection, so a lease cannot outlive the broker that granted it.
	nextOwner owner
	// draining is the administrator's connection that holds the broker idle
	// for an uninstall (OpServiceDrain), 0 when none: while it is set no
	// lease, release or recovery starts, so nothing can begin between the
	// uninstaller's idle check and the SCM stop (review H9). It ends with that
	// connection, so an uninstall that gives up leaves no broker stuck.
	draining owner
	// changing counts releases and recoveries still changing the machine: a
	// released scope has left leases while its effects may still be putting
	// the machine back, so a drain waits for those too.
	changing int
}

// owner identifies one connected client for the life of its connection.
type owner uint64

// NewBroker builds a broker over the given effects; a nil Effects is the
// Unsupported one, so a broker with no platform backend still speaks the
// protocol and refuses the mutations.
func NewBroker(eff Effects) *Broker {
	if eff == nil {
		eff = Unsupported{}
	}
	return &Broker{eff: eff, busy: map[string]bool{}, done: map[string]Response{}, leases: map[string]owner{}}
}

// Serve reads requests from one connection and writes their responses until the
// peer closes (clean io.EOF) or a framing error ends it.
//
// One connection is one owner, and the leases it takes are its own. When it
// ends — cleanly, or because the client died and the kernel closed the socket —
// every scope it held is given back, which puts the machine back with it. That
// is what "the broker recovers when its client goes" means in practice (§4.5):
// an owner that disappears cannot leave the settings pointed at a listener that
// is no longer there.
func (b *Broker) Serve(conn io.ReadWriter) error { return b.serve(conn, false) }

func (b *Broker) serve(conn io.ReadWriter, admin bool) error {
	b.mu.Lock()
	b.nextOwner++
	own := b.nextOwner
	b.mu.Unlock()
	defer b.releaseOwner(own)

	for {
		var req Request
		if err := readFrame(conn, &req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		responses := b.dispatch(req, own, admin)
		for _, resp := range responses {
			if err := writeFrame(conn, resp); err != nil {
				return err
			}
		}
	}
}

// releaseOwner gives back every scope a gone connection held. The effects are
// called outside the lock: releasing a scope reads and writes the machine, and
// holding the broker's mutex across that would stall every other owner.
func (b *Broker) releaseOwner(own owner) {
	b.mu.Lock()
	if b.draining == own {
		b.draining = 0
	}
	var held []string
	for scope, at := range b.leases {
		if at == own {
			held = append(held, scope)
			delete(b.leases, scope)
		}
	}
	// The idempotency cache is this owner's; it goes with the connection rather
	// than growing for the life of the broker.
	for key := range b.done {
		if strings.HasPrefix(key, ownerPrefix(own)) {
			delete(b.done, key)
		}
	}
	b.changing += len(held)
	b.mu.Unlock()
	for _, scope := range held {
		_ = b.eff.ReleaseScope(scope)
		b.changeDone()
	}
}

func (b *Broker) changeDone() {
	b.mu.Lock()
	b.changing--
	b.mu.Unlock()
}

// ownerPrefix is the leading part of a cache key belonging to one owner.
func ownerPrefix(own owner) string { return strconv.FormatUint(uint64(own), 10) + "\x00" }

// handle turns one request into the responses it produces: a refusal is one
// error response; a read is one completed response; a mutation is an accepted
// response followed by a completed, rolled-back or error one.
func (b *Broker) handle(req Request, own owner) []Response { return b.dispatch(req, own, false) }

func (b *Broker) dispatch(req Request, own owner, admin bool) []Response {
	if req.Version != Version {
		return []Response{b.fail(req, CodeBadVersion, "this broker speaks protocol version 1")}
	}
	if !req.Op.known() {
		return []Response{b.fail(req, CodeUnknownOp, "unknown operation "+string(req.Op))}
	}

	if req.Op == OpServiceDrain {
		return []Response{b.drain(req, own, admin)}
	}

	key := ownerPrefix(own) + req.Scope + "\x00" + req.ID
	b.mu.Lock()
	if cached, ok := b.done[key]; ok {
		b.mu.Unlock()
		cached.Generation = req.Generation
		return []Response{cached}
	}
	if req.Op.mutating() {
		// A mutation runs only under this owner's own lease. The effects check
		// again, but refusing here means an owner that never leased the scope
		// cannot even reach the machine work.
		if b.leases[req.Scope] != own {
			b.mu.Unlock()
			return []Response{b.fail(req, CodeNoScope, "this connection holds no lease for scope "+req.Scope)}
		}
		if b.busy[req.Scope] {
			b.mu.Unlock()
			return []Response{b.fail(req, CodeScopeBusy, "a mutating operation is already in flight for this scope")}
		}
		b.busy[req.Scope] = true
	}
	b.mu.Unlock()

	if !req.Op.mutating() {
		return []Response{b.runReadOrLease(req, own)}
	}

	// A mutation is accepted, carried out, then reported; its terminal response
	// is cached so a retry is idempotent, and the scope is freed.
	terminal := b.runMutation(req)
	b.mu.Lock()
	b.done[key] = terminal
	delete(b.busy, req.Scope)
	b.mu.Unlock()
	return []Response{b.accepted(req), terminal}
}

// runReadOrLease carries out a non-mutating op: the scope lease, a status or
// capture read, or a recovery.
func (b *Broker) runReadOrLease(req Request, own owner) Response {
	switch req.Op {
	case OpScopeAcquire:
		var spec ScopeSpec
		if err := decodeSpec(req.Spec, &spec); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		if err := spec.Validate(); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		// One owner at a time. Re-acquiring one's own lease is idempotent, so a
		// client that reconnects its intent does not have to track whether it
		// already asked.
		b.mu.Lock()
		if b.draining != 0 {
			b.mu.Unlock()
			return b.fail(req, CodeScopeBusy, "the service is draining for uninstall")
		}
		if at, held := b.leases[req.Scope]; held && at != own {
			b.mu.Unlock()
			return b.fail(req, CodeScopeHeld, "scope "+req.Scope+" is leased by another owner")
		}
		b.leases[req.Scope] = own
		b.mu.Unlock()
		if err := b.eff.AcquireScope(req.Scope, spec); err != nil {
			// The lease is only real once the effects have taken it.
			b.mu.Lock()
			delete(b.leases, req.Scope)
			b.mu.Unlock()
			return b.fromErr(req, err, nil)
		}
		return b.completed(req, nil)
	case OpScopeRelease:
		b.mu.Lock()
		at, held := b.leases[req.Scope]
		if held && at != own {
			b.mu.Unlock()
			return b.fail(req, CodeScopeHeld, "scope "+req.Scope+" is leased by another owner")
		}
		if b.draining != 0 {
			b.mu.Unlock()
			return b.fail(req, CodeScopeBusy, "the service is draining for uninstall")
		}
		delete(b.leases, req.Scope)
		b.changing++
		b.mu.Unlock()
		defer b.changeDone()
		return b.fromErr(req, b.eff.ReleaseScope(req.Scope), nil)
	case OpStatus:
		info, err := b.eff.Status()
		if err != nil {
			return b.fromErr(req, err, nil)
		}
		body, _ := json.Marshal(withoutSecrets(info))
		return b.completed(req, body)
	case OpTUNGateway:
		// Any authorised owner may read the gateway, lease or not: it is the
		// way out for every session on the machine while the capture is up.
		info, err := b.eff.TUNState()
		if err != nil {
			return b.fromErr(req, err, nil)
		}
		if info.Phase == "" || info.Phase == PhaseOff {
			return b.fail(req, CodeNoTUN, "no capture is up")
		}
		body, _ := json.Marshal(info)
		return b.completed(req, body)
	case OpTUNWatch:
		var spec WatchSpec
		if err := decodeSpec(req.Spec, &spec); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		// The wait happens with no broker lock held, so it holds up only this
		// connection, whose requests are served one after another anyway.
		info, err := b.eff.WatchTUN(spec.SinceGen, time.Now().Add(watchWait(req.DeadlineMs)))
		if err != nil {
			return b.fromErr(req, err, nil)
		}
		body, _ := json.Marshal(info)
		return b.completed(req, body)
	case OpRecover:
		b.mu.Lock()
		if b.draining != 0 {
			b.mu.Unlock()
			return b.fail(req, CodeScopeBusy, "the service is draining for uninstall")
		}
		b.changing++
		b.mu.Unlock()
		defer b.changeDone()
		rep, err := b.eff.Recover()
		if err != nil {
			return b.fromErr(req, err, nil)
		}
		body, _ := json.Marshal(rep)
		return b.completed(req, body)
	}
	return b.fail(req, CodeInternal, "unreachable")
}

// drain reserves the idle state before asking the effects about detached
// capture. Both reservations and lease acquisition use the same lock.
func (b *Broker) drain(req Request, own owner, admin bool) Response {
	if !admin {
		return b.fail(req, CodeDenied, "an elevated administrator must drain the service")
	}
	b.mu.Lock()
	if b.draining != 0 || len(b.leases) != 0 || len(b.busy) != 0 || b.changing != 0 {
		b.mu.Unlock()
		return b.fail(req, CodeScopeBusy, "the service has a lease, ongoing work, or an uninstall in progress")
	}
	b.draining = own
	b.mu.Unlock()

	info, err := b.eff.Status()
	pending := err == nil && info.TUN != nil && info.TUN.Pending
	if err == nil && !pending && len(info.Scopes) == 0 && (info.TUN == nil || info.TUN.Phase == "" || info.TUN.Phase == PhaseOff) {
		return b.completed(req, nil)
	}
	b.mu.Lock()
	b.draining = 0
	b.mu.Unlock()
	if err != nil {
		return b.fromErr(req, err, nil)
	}
	if pending {
		// Persistent filters may still block the network, and the retry that
		// finishes the recovery runs whatever the drain holds (review F6 4).
		return b.fail(req, CodeScopeBusy, RecoveryPendingMessage)
	}
	return b.fail(req, CodeScopeBusy, "a session or capture is still active")
}

// runMutation carries out a state-changing op and reports how it ended.
func (b *Broker) runMutation(req Request) Response {
	switch req.Op {
	case OpProxyApply:
		var spec ProxySpec
		if err := decodeSpec(req.Spec, &spec); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		if err := spec.Validate(); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		return b.fromMutation(req, b.eff.ApplyProxy(req.Scope, spec))
	case OpProxyRestore:
		return b.fromMutation(req, b.eff.RestoreProxy(req.Scope))
	case OpTUNStart:
		// A capture is filed under the session it serves, so the broker can
		// tell a recovered capture's owner from a stranger's; a start for no
		// session is one it could not file.
		if err := validSession(req.Session); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		var spec TUNSpec
		if err := decodeSpec(req.Spec, &spec); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		if err := spec.Validate(); err != nil {
			return b.fail(req, CodeBadRequest, err.Error())
		}
		info, err := b.eff.StartTUN(req.Scope, req.Session, spec)
		r := b.fromMutation(req, err)
		if err == nil {
			r.Body, _ = json.Marshal(info)
		}
		return r
	case OpTUNStop:
		return b.fromMutation(req, b.eff.StopTUN(req.Scope))
	}
	return b.fail(req, CodeInternal, "unreachable")
}

// fromMutation maps a mutating effect's outcome to a terminal response: success
// completes; ErrUnsupported is refused as such; ErrRestoreFailed is an error and
// not a rollback, since the machine was not put back; any other failure is
// reported as rolled back, since the effect's contract is to restore the
// baseline before it returns any other error.
func (b *Broker) fromMutation(req Request, err error) Response {
	switch {
	case err == nil:
		return b.completed(req, nil)
	case errors.Is(err, ErrUnsupported):
		return b.fail(req, CodeUnsupported, err.Error())
	case errors.Is(err, ErrRestoreFailed):
		return b.fail(req, CodeRestoreFailed, err.Error())
	default:
		r := b.fail(req, CodeInternal, err.Error())
		r.Phase = PhaseRolledBack
		return r
	}
}

// fromErr maps a non-mutating effect's error to a completed or error response.
func (b *Broker) fromErr(req Request, err error, body json.RawMessage) Response {
	if err == nil {
		return b.completed(req, body)
	}
	if errors.Is(err, ErrUnsupported) {
		return b.fail(req, CodeUnsupported, err.Error())
	}
	return b.fail(req, CodeInternal, err.Error())
}

func (b *Broker) accepted(req Request) Response {
	return Response{ID: req.ID, Generation: req.Generation, Phase: PhaseAccepted}
}

func (b *Broker) completed(req Request, body json.RawMessage) Response {
	return Response{ID: req.ID, Generation: req.Generation, Phase: PhaseCompleted, Body: body}
}

func (b *Broker) fail(req Request, code, msg string) Response {
	return Response{ID: req.ID, Generation: req.Generation, Phase: PhaseError, Error: &Error{Code: code, Message: msg}}
}

// watchWait is how long a tun.watch may wait: the request's own deadline, cut
// to MaxWatch, with none (or a nonsense negative) meaning the cap.
func watchWait(deadlineMs int64) time.Duration {
	if deadlineMs <= 0 || deadlineMs > MaxWatch.Milliseconds() {
		return MaxWatch
	}
	return time.Duration(deadlineMs) * time.Millisecond
}

// withoutSecrets is a status as it may go on the wire: any TUN state with its
// gateway credentials blanked. The scopes are copied, not edited, so the
// effects' own record keeps them.
func withoutSecrets(info StatusInfo) StatusInfo {
	if info.TUN != nil {
		tun := *info.TUN
		tun.Gateway = Upstream{}
		info.TUN = &tun
	}
	if info.Scopes == nil {
		return info
	}
	scopes := make([]ScopeStatus, len(info.Scopes))
	for i, s := range info.Scopes {
		if s.TUN != nil {
			tun := *s.TUN
			tun.Gateway = Upstream{}
			s.TUN = &tun
		}
		scopes[i] = s
	}
	info.Scopes = scopes
	return info
}

// decodeSpec unmarshals a request's spec, rejecting a missing one.
func decodeSpec(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return errors.New("the request has no spec")
	}
	return json.Unmarshal(raw, v)
}
