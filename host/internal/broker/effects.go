// Package broker is the machine side of the privileged component: the
// privileged.Effects the installed service runs. The proxy operations are real —
// they drive systemproxy with a write-ahead journal, so a crash leaves a record
// a recovery can act on (§3.4, §4.3) — and are exercised without root behind the
// systemproxy backend's own runner seam. The TUN operations are delegated to a
// tun.Manager when the broker was given one (WithTUN); without one, or off
// darwin, they refuse with privileged.ErrUnsupported and the proxy operations
// carry on as before.
//
// This is the same apply/verify/compare-and-restore shape internal/app runs for
// the unprivileged mode-2 path; the broker keeps its own copy because it is a
// different trust context, keyed by machine scope rather than by session, and
// owns a journal in the service's protected state.
package broker

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/journal"
	"noctis/internal/privileged"
	"noctis/internal/systemproxy"
	"noctis/internal/uuid"
)

// grace bounds the OS calls of one apply or restore together.
const grace = 15 * time.Second

// SystemEffects implements privileged.Effects on a real machine.
type SystemEffects struct {
	backend  systemproxy.Backend
	stateDir string
	now      func() int64

	// tun is mode 3's state machine; nil when the broker was started without
	// a capture core, and then every TUN operation is unsupported.
	tun *tun.Manager

	mu     sync.Mutex
	scopes map[string]*scopeState
}

// scopeState is a leased scope and, while a proxy is applied under it, the
// journal that can put the machine back.
type scopeState struct {
	kind string
	jrnl *journal.Journal
}

var _ privileged.Effects = (*SystemEffects)(nil)

// NewSystemEffects builds the effects over a systemproxy backend (the real one
// when nil) and a state directory the journal is written under.
func NewSystemEffects(backend systemproxy.Backend, stateDir string) *SystemEffects {
	if backend == nil {
		backend = systemproxy.New()
	}
	return &SystemEffects{
		backend:  backend,
		stateDir: stateDir,
		now:      func() int64 { return time.Now().Unix() },
		scopes:   map[string]*scopeState{},
	}
}

// WithTUN hands the TUN operations to m. It is set once, before the effects
// serve anything.
func (e *SystemEffects) WithTUN(m *tun.Manager) *SystemEffects {
	e.tun = m
	return e
}

// errNoScope is returned when a proxy operation names a scope no lease is held
// for. The broker turns a plain error into an internal failure; this keeps the
// invariant that a mutation runs only under a lease (§4.5).
var errNoScope = fmt.Errorf("no lease is held for this scope")

// AcquireScope records a machine-scope lease for a kind of work.
func (e *SystemEffects) AcquireScope(scope string, spec privileged.ScopeSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.scopes[scope]; s != nil {
		s.kind = spec.Kind // idempotent re-acquire
		return nil
	}
	e.scopes[scope] = &scopeState{kind: spec.Kind}
	return nil
}

// ReleaseScope gives a lease back. A proxy still applied under it is put back
// first, so releasing a scope never leaves the machine pointed at a listener
// that is going away. A tun scope's capture is torn down the same way: the
// owner's connection ending is an intentional restore (§5).
func (e *SystemEffects) ReleaseScope(scope string) error {
	e.mu.Lock()
	s := e.scopes[scope]
	delete(e.scopes, scope)
	e.mu.Unlock()
	if s != nil && s.kind == "tun" && e.tun != nil {
		e.tun.OwnerGone(scope)
	}
	if s != nil && s.jrnl != nil {
		reconcile(context.Background(), e.backend, s.jrnl, nil)
		_ = s.jrnl.Remove()
	}
	return nil
}

// ApplyProxy points the machine at the intent's HTTP listener, journalling each
// service before it writes and verifying after. On any failure it rolls back
// what it changed, so apply never leaves a half-pointed machine.
func (e *SystemEffects) ApplyProxy(scope string, spec privileged.ProxySpec) error {
	e.mu.Lock()
	s := e.scopes[scope]
	e.mu.Unlock()
	if s == nil {
		return errNoScope
	}

	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()

	caps := e.backend.Capabilities(ctx)
	if !caps.Supported {
		return fmt.Errorf("%w: %s", systemproxy.ErrUnsupported, caps.Reason)
	}
	// Settings that belong to a login session are not this component's to
	// change. Running as root it would read and write its own session's, report
	// success, and leave the user's exactly as they were — a silent lie about
	// the machine. Where the backend is per-user the unprivileged path in the
	// owner's own process is the one that works, and this refuses.
	if caps.PerUser {
		return fmt.Errorf("%w: %s belong to a login session, not the machine, so a privileged service cannot set them",
			systemproxy.ErrUnsupported, caps.Scope)
	}
	baseline, err := e.backend.ReadBaseline(ctx)
	if err != nil {
		return err
	}
	if len(baseline.Services) == 0 {
		return fmt.Errorf("%w: no network service is in scope", systemproxy.ErrUnsupported)
	}
	intent := systemproxy.Intent{HTTPHost: spec.HTTPHost, HTTPPort: spec.HTTPPort, ExtraBypass: spec.Bypass}
	want := e.backend.Desired(baseline, intent)

	owner := journal.Owner{PID: os.Getpid(), StartedAt: e.now(), UID: os.Getuid()}
	jrnl, err := journal.Create(e.stateDir, scope, uuid.New(), scope, owner, 1, "")
	if err != nil {
		return err
	}
	// abort rolls back whatever was applied and drops the journal, so any failure
	// in the middle of applying leaves the machine at its baseline, not halfway.
	abort := func(err error) error {
		reconcile(ctx, e.backend, jrnl, nil)
		_ = jrnl.Remove()
		return err
	}
	for i, w := range want {
		before := baseline.Services[i]
		if err := jrnl.Intend(before, w); err != nil {
			return abort(err)
		}
		got, err := e.backend.ApplyService(ctx, w)
		if err != nil {
			return abort(fmt.Errorf("apply %q: %w", w.Name, err))
		}
		if err := jrnl.Verify(w.Name, got); err != nil {
			return abort(err)
		}
	}
	e.mu.Lock()
	s.jrnl = jrnl
	e.mu.Unlock()
	return nil
}

// RestoreProxy puts the machine back to the baseline the scope's journal holds.
func (e *SystemEffects) RestoreProxy(scope string) error {
	e.mu.Lock()
	s := e.scopes[scope]
	var jrnl *journal.Journal
	if s != nil {
		jrnl = s.jrnl
		s.jrnl = nil
	}
	e.mu.Unlock()
	if jrnl == nil {
		return nil // nothing applied under this scope
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	reconcile(ctx, e.backend, jrnl, nil)
	_ = jrnl.Remove()
	return nil
}

// errNotTUNScope is a capture asked for under a lease taken for the proxy.
var errNotTUNScope = fmt.Errorf("the lease for this scope is not a tun lease")

// StartTUN raises the capture under a tun lease.
func (e *SystemEffects) StartTUN(scope, session string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	if e.tun == nil {
		return privileged.TUNInfo{}, privileged.ErrUnsupported
	}
	e.mu.Lock()
	s := e.scopes[scope]
	e.mu.Unlock()
	switch {
	case s == nil:
		return privileged.TUNInfo{}, errNoScope
	case s.kind != "tun":
		return privileged.TUNInfo{}, errNotTUNScope
	}
	return e.tun.Start(scope, session, spec)
}

// StopTUN tears the capture down.
func (e *SystemEffects) StopTUN(scope string) error {
	if e.tun == nil {
		return privileged.ErrUnsupported
	}
	return e.tun.Stop(scope)
}

// TUNState and WatchTUN are the capture's reads. Without a Manager they are
// refused rather than reporting "off": a broker that cannot see the capture
// has no business telling a session the machine is safe to leave directly.
func (e *SystemEffects) TUNState() (privileged.TUNInfo, error) {
	if e.tun == nil {
		return privileged.TUNInfo{}, privileged.ErrUnsupported
	}
	return e.tun.State(), nil
}

func (e *SystemEffects) WatchTUN(since uint64, deadline time.Time) (privileged.TUNInfo, error) {
	if e.tun == nil {
		return privileged.TUNInfo{}, privileged.ErrUnsupported
	}
	return e.tun.Watch(since, deadline), nil
}

// Status reports the leased scopes and what is applied under each, and the
// capture's phase on its own, held scope or not (§4).
func (e *SystemEffects) Status() (privileged.StatusInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	info := privileged.StatusInfo{}
	if e.tun != nil {
		// The status op blanks the gateway before it goes on the wire.
		t := e.tun.State()
		info.TUN = &t
	}
	for scope, s := range e.scopes {
		st := privileged.ScopeStatus{Scope: scope, Kind: s.kind}
		if s.jrnl != nil {
			st.Applied = "proxy"
		}
		if s.kind == "tun" && e.tun != nil {
			// The status op blanks the gateway before it goes on the wire.
			if t := e.tun.State(); t.Phase != privileged.PhaseOff {
				st.Applied, st.TUN = "tun", &t
			}
		}
		info.Scopes = append(info.Scopes, st)
	}
	return info, nil
}

// Recover puts back any journal a previous broker left unfinished — the crash
// path (§3.4): on restart the old instance's PID is gone, so its transactions
// are orphaned and restored.
func (e *SystemEffects) Recover() (privileged.RecoveryReport, error) {
	journals, broken, err := journal.List(e.stateDir)
	if err != nil {
		return privileged.RecoveryReport{}, err
	}
	// A corrupt journal is counted, not treated as a failed recovery. Refusing
	// the whole thing because one file is unreadable would leave every other
	// machine setting changed, which is the opposite of what a recovery is for,
	// and the caller can see the count and act on it.
	rep := privileged.RecoveryReport{Unreadable: len(broken)}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	for _, j := range journals {
		if !j.Unfinished() {
			continue
		}
		rep.Transactions++
		reconcile(ctx, e.backend, j, &rep)
		_ = j.Remove()
	}
	// A capture whose teardown failed before is finished here: this op is the
	// "recover" a restore_failed points at.
	if e.tun != nil {
		switch did, err := e.tun.RetryRestore(); {
		case did && err != nil:
			rep.Transactions++
			rep.Conflicts = append(rep.Conflicts, tunSetting+": "+err.Error())
		case did:
			rep.Transactions++
			rep.Restored = append(rep.Restored, tunSetting)
		}
	}
	return rep, nil
}

// tunSetting names the capture in a recovery report.
const tunSetting = "tun capture"

// reconcile is the per-key put-back (§3.4 step 4): a value equal to what was
// applied is the broker's to undo; a value already at the baseline needs no
// write; anything else was changed by something else and is left as a conflict.
// rep, when non-nil, collects what happened for a recovery's report; the
// teardown paths pass nil, because nobody is waiting to be told.
func reconcile(ctx context.Context, b systemproxy.Backend, j *journal.Journal, rep *privileged.RecoveryReport) {
	_ = j.BeginRestore()
	for _, step := range j.Steps {
		if step.Phase != journal.Verified && step.Phase != journal.Intended {
			continue
		}
		current, err := b.ReadService(ctx, step.Service)
		if err != nil {
			_ = j.Conflict(step.Service, "could not read the current value: "+err.Error())
			noteConflict(rep, step.Service)
			continue
		}
		atBaseline, applied := step.Matches(current)
		switch {
		case atBaseline:
			// Checked first: a step whose baseline equals what it applied is
			// already restored, and a write could overwrite a concurrent edit.
			_ = j.Rollback(step.Service) // already at baseline
			noteRestored(rep, step.Service)
		case applied:
			if _, err := b.RestoreService(ctx, step.Before); err != nil {
				_ = j.Conflict(step.Service, "restore failed: "+err.Error())
				noteConflict(rep, step.Service)
				continue
			}
			_ = j.Rollback(step.Service)
			noteRestored(rep, step.Service)
		default:
			_ = j.Conflict(step.Service, "changed by something else since it was applied")
			noteConflict(rep, step.Service)
		}
	}
	_ = j.Finish()
}

func noteRestored(rep *privileged.RecoveryReport, service string) {
	if rep != nil {
		rep.Restored = append(rep.Restored, service)
	}
}

func noteConflict(rep *privileged.RecoveryReport, service string) {
	if rep != nil {
		rep.Conflicts = append(rep.Conflicts, service)
	}
}
