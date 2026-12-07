package app

import "noctis/internal/observe"

// A crash-time mitigation for the open guardian gate: when a session's owner
// dies without cleanup (a SIGKILL, a closed terminal), its core can be left
// running — and, in mode 2, the system proxy pointed at a now-dead port. The
// real-time answer is a separate guardian (milestone 0); until then this heals
// it on the next run. ReapStale kills a dead-owner session's core when it is
// still alive and still ours, and drops the stale record; Recover puts the
// proxy back.

// reapProcess ends a process group; processIsOurs verifies the pid still runs
// the session's core (by the session id in its command line) so a reused pid is
// never killed. Both are seams the tests replace.
var (
	reapProcess   = killProcessGroup
	processIsOurs = commandMentions
)

// ReapResult is what happened to one stale session's core.
type ReapResult struct {
	SessionID string `json:"sessionID"`
	Outcome   string `json:"outcome"` // killed | gone | preview
}

// ReapStale kills the orphaned cores of sessions whose owner is gone and clears
// their records. With preview it only reports what it would do.
func (a *App) ReapStale(preview bool) ([]ReapResult, error) {
	reg := observe.Open(a.Dirs.Run)
	listing, err := reg.List()
	if err != nil {
		return nil, err
	}
	var out []ReapResult
	for _, e := range listing.Entries {
		if e.Alive {
			continue // the owner is still running; it cleans up its own core
		}
		res := ReapResult{SessionID: e.Record.SessionID, Outcome: "gone"}
		pid := e.Record.Child.PID
		if pid > 0 && ownerAlive(pid, e.Record.Child.StartedAt) && processIsOurs(pid, e.Record.SessionID) {
			if preview {
				res.Outcome = "preview"
				out = append(out, res)
				continue
			}
			_ = reapProcess(pid)
			res.Outcome = "killed"
		}
		if !preview {
			_ = reg.Remove(e.Record.SessionID)
		}
		out = append(out, res)
	}
	return out, nil
}
