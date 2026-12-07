package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"noctis/internal/journal"
	"noctis/internal/observe"
	"noctis/internal/privileged"
	"noctis/internal/systemproxy"
	"noctis/internal/uuid"
)

// Mode 2: after the core is up, point the machine's own proxy settings at its
// HTTP listener, and put them back when the session ends (§4.3). Every write is
// journalled before it happens and verified after, so a crash leaves a record a
// recovery can act on (§3.4).

// ProxyCapabilities is what this machine can do, read-only.
func (a *App) proxyBackend() systemproxy.Backend {
	if a.SystemProxy != nil {
		return a.SystemProxy
	}
	return systemproxy.New()
}

// ProxyStatus is the machine's current proxy settings and whether mode 2 is
// supported here. It changes nothing.
type ProxyStatus struct {
	Capabilities systemproxy.Capabilities `json:"capabilities"`
	Baseline     *systemproxy.Baseline    `json:"baseline,omitempty"`
	// Preview is what an apply of the given endpoint would write, when one was
	// asked for.
	Preview []systemproxy.Service `json:"preview,omitempty"`
}

// ProxyStatus reads the machine. With an intent it also previews what mode 2
// would change, still writing nothing.
func (a *App) ProxyStatus(ctx context.Context, intent *systemproxy.Intent) (*ProxyStatus, error) {
	b := a.proxyBackend()
	caps := b.Capabilities(ctx)
	out := &ProxyStatus{Capabilities: caps}
	if !caps.Supported {
		return out, nil
	}
	baseline, err := b.ReadBaseline(ctx)
	if err != nil {
		return nil, err
	}
	out.Baseline = baseline
	if intent != nil {
		out.Preview = b.Desired(baseline, *intent)
	}
	return out, nil
}

// systemTxn is a mode-2 transaction held by a running session: the backend, the
// journal and what was applied, so Stop can put it back.
type systemTxn struct {
	backend  systemproxy.Backend
	jrnl     *journal.Journal
	applied  []systemproxy.Service // the baseline of each service we changed
	stateDir string
}

// applySystemProxy reads the baseline, journals it, and applies the intent
// service by service. On any failure it rolls back what it managed to change,
// so a half-applied machine is never left behind by apply itself. Returns the
// transaction for Stop to restore.
func (a *App) applySystemProxy(ctx context.Context, sessionID string, generation int, digest string, intent systemproxy.Intent) (*systemTxn, []systemproxy.Service, error) {
	b := a.proxyBackend()
	caps := b.Capabilities(ctx)
	if !caps.Supported {
		return nil, nil, fmt.Errorf("%w: %s", systemproxy.ErrUnsupported, caps.Reason)
	}
	baseline, err := b.ReadBaseline(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(baseline.Services) == 0 {
		return nil, nil, fmt.Errorf("%w: no network service is in scope", systemproxy.ErrUnsupported)
	}
	want := b.Desired(baseline, intent)

	owner := journal.Owner{PID: os.Getpid(), StartedAt: a.now().Unix(), UID: os.Getuid()}
	jrnl, err := journal.Create(a.Dirs.State, sessionID, uuid.New(), caps.Scope, owner, generation, digest)
	if err != nil {
		return nil, nil, err
	}
	txn := &systemTxn{backend: b, jrnl: jrnl, stateDir: a.Dirs.State}

	for i, w := range want {
		before := baseline.Services[i]
		if err := jrnl.Intend(before, w); err != nil {
			txn.restore(context.Background())
			return nil, nil, err
		}
		got, err := b.ApplyService(ctx, w)
		if err != nil {
			// This service did not change; the ones before it did. Roll them
			// back and fail.
			txn.restore(context.Background())
			return nil, nil, fmt.Errorf("apply %q: %w", w.Name, err)
		}
		txn.applied = append(txn.applied, before)
		if err := jrnl.Verify(w.Name, got); err != nil {
			txn.restore(context.Background())
			return nil, nil, err
		}
	}
	return txn, want, nil
}

// restore puts a session's own changes back and removes the journal when
// nothing of ours is left. It reconciles against the OS, so a step that was
// intended but never written (an apply that failed partway) needs no OS change.
func (t *systemTxn) restore(ctx context.Context) {
	if t == nil {
		return
	}
	reconcile(ctx, t.backend, t.jrnl, nil)
	_ = t.jrnl.Remove()
}

// reconcile is the per-key put-back both a clean stop and a recovery share
// (§3.4 step 4): a value equal to what we applied is ours to undo; a value
// already at the baseline needs no write; anything else was changed by
// something else and is left, noted as a conflict. res, when non-nil, collects
// the outcome for a report.
func reconcile(ctx context.Context, b systemproxy.Backend, j *journal.Journal, res *RecoverResult) {
	_ = j.BeginRestore()
	for _, step := range j.Steps {
		if step.Phase != journal.Verified && step.Phase != journal.Intended {
			continue
		}
		current, err := b.ReadService(ctx, step.Service)
		if err != nil {
			_ = j.Conflict(step.Service, "could not read the current value: "+err.Error())
			if res != nil {
				res.Conflicts = append(res.Conflicts, step.Service)
			}
			continue
		}
		atBaseline, applied := step.Matches(current)
		switch {
		case atBaseline:
			// Checked first: a step whose baseline equals what it applied is
			// already restored, and a write could overwrite a concurrent edit.
			_ = j.Rollback(step.Service)
			if res != nil {
				res.Restored = append(res.Restored, step.Service)
			}
		case applied:
			if _, err := b.RestoreService(ctx, step.Before); err != nil {
				_ = j.Conflict(step.Service, "restore failed: "+err.Error())
				if res != nil {
					res.Conflicts = append(res.Conflicts, step.Service)
				}
				continue
			}
			_ = j.Rollback(step.Service)
			if res != nil {
				res.Restored = append(res.Restored, step.Service)
			}
		default:
			_ = j.Conflict(step.Service, "changed by something else since it was applied")
			if res != nil {
				res.Conflicts = append(res.Conflicts, step.Service)
			}
		}
	}
	_ = j.Finish()
}

// --- recovery -------------------------------------------------------------------

// RecoverResult is one journal a recovery acted on.
type RecoverResult struct {
	SessionID string `json:"sessionID,omitempty"`
	// Component names what was recovered when it was not one of this user's
	// journals: "privileged" for the machine's own service, whose transactions
	// only it can put back.
	Component string `json:"component,omitempty"`
	// Outcome: restored, conflicted, failed, skipped (a live owner), preview.
	Outcome   string   `json:"outcome"`
	Reason    string   `json:"reason,omitempty"`
	Restored  []string `json:"restored,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	// Recovering is set on the privileged component's result when it had nothing
	// to put back but holds a capture waiting out its grace: the network stays
	// blocked until the owner returns or the grace ends.
	Recovering bool `json:"recovering,omitempty"`
}

// ownerAlive is the liveness check, a seam for the tests.
var ownerAlive = observe.ProcessAliveSince

// Recover puts back the settings of transactions whose owner is gone. A journal
// whose owner is still alive is skipped: that session restores itself. With
// preview, it reports what it would do and touches nothing.
func (a *App) Recover(ctx context.Context, sessionRef string, preview bool) ([]RecoverResult, error) {
	journals, broken, err := journal.List(a.Dirs.State)
	if err != nil {
		return nil, err
	}
	var out []RecoverResult
	for path, e := range broken {
		out = append(out, RecoverResult{SessionID: path, Outcome: "failed", Reason: "corrupt journal: " + e.Error()})
	}
	b := a.proxyBackend()
	for _, j := range journals {
		if sessionRef != "" && j.SessionID != sessionRef && !strings.HasPrefix(j.SessionID, sessionRef) {
			continue
		}
		if !j.Unfinished() {
			continue
		}
		res := RecoverResult{SessionID: j.SessionID}
		if ownerAlive(j.Owner.PID, j.Owner.StartedAt) {
			res.Outcome, res.Reason = "skipped", "the session's owner is still alive; it will restore itself"
			out = append(out, res)
			continue
		}
		if preview {
			res.Outcome = "preview"
			for _, step := range j.Steps {
				if step.Phase == journal.Verified || step.Phase == journal.Intended {
					res.Restored = append(res.Restored, step.Service)
				}
			}
			out = append(out, res)
			continue
		}
		recoverJournal(ctx, b, j, &res)
		out = append(out, res)
	}
	// The privileged component keeps its own journals, in state this user
	// cannot read, so a whole-machine recovery has to ask it (§3.4). A recovery
	// aimed at one named session is about this user's journals and does not.
	if sessionRef == "" {
		if res, asked := a.recoverPrivileged(preview); asked {
			out = append(out, res)
		}
	}
	return out, nil
}

// privilegedComponent is what a recovery result calls the machine's service,
// where a session's result carries a session id.
const privilegedComponent = "privileged"

// recoverPrivileged asks the component to restore what a gone owner left it
// holding, and says how that went. It asks nothing, and reports nothing, when no
// component is installed: there is no state of ours inside a service that is not
// there.
//
// The component answers with what it touched, so the result reads like a
// session's: the settings put back, and those left because something else had
// changed them. A journal it could not read is a conflict too — the machine may
// still be carrying whatever that transaction did.
func (a *App) recoverPrivileged(preview bool) (RecoverResult, bool) {
	link := a.brokerLink()
	if installed, _ := link.Trusted(); !installed {
		return RecoverResult{}, false
	}
	res := RecoverResult{Component: privilegedComponent}
	if preview {
		res.Outcome = "preview"
		return res, true
	}
	conn, err := link.Dial()
	if err != nil {
		res.Outcome, res.Reason = "failed", err.Error()
		return res, true
	}
	defer conn.Close()
	rep, err := conn.Recover()
	if err != nil {
		res.Outcome, res.Reason = "failed", err.Error()
		return res, true
	}
	res.Restored, res.Conflicts = rep.Restored, rep.Conflicts
	switch {
	case rep.Unreadable > 0:
		res.Outcome = "conflicted"
		res.Reason = fmt.Sprintf("%d of its journals could not be read", rep.Unreadable)
	case len(rep.Conflicts) > 0:
		res.Outcome = "conflicted"
	default:
		res.Outcome = "restored"
	}
	// Nothing to put back is not the whole story when a capture is in its grace
	// after a broker restart: its filter holds the network until the owner
	// returns or the grace ends, and a recover does not shorten that (it
	// finishes only a teardown that failed). The user is told, since the network
	// is blocked.
	if res.Outcome == "restored" && len(res.Restored) == 0 {
		if info, err := conn.TUNGateway(); err == nil && info.Phase == privileged.PhaseRecovering {
			res.Recovering = true
		}
	}
	return res, true
}

// recoverJournal restores one dead owner's journal and reports the outcome.
func recoverJournal(ctx context.Context, b systemproxy.Backend, j *journal.Journal, res *RecoverResult) {
	reconcile(ctx, b, j, res)
	if len(res.Conflicts) > 0 {
		res.Outcome = "conflicted"
	} else {
		res.Outcome = "restored"
	}
	_ = j.Remove()
}

// SystemProxyGrace bounds a mode-2 apply or restore's OS calls together.
const SystemProxyGrace = 15 * time.Second
