// Package journal is the write-ahead record of a mode-2 transaction (§3.4): what
// the machine looked like before, what each step meant to change, and how far
// the change got. It is what a recovery reads after a crash to decide, per key,
// whether a step was applied, was not, or was changed by somebody else.
//
// The order is the plan's, and it is not negotiable: the baseline and a
// "prepared" journal are synced to disk before the first OS write; before each
// write a step is recorded "intended"; only after reading the result back is it
// "verified". A journal written after a mutation would not survive the crash it
// exists for.
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"noctis/internal/runtimefs"
	"noctis/internal/systemproxy"
)

// Version is the layout this build writes and reads.
const Version = 1

// Phase is where the transaction as a whole has got to.
type Phase string

const (
	// Prepared: the baseline is captured and synced; no OS write has happened.
	Prepared Phase = "prepared"
	// Applying: at least one write has been intended.
	Applying Phase = "applying"
	// Applied: every step is verified.
	Applied Phase = "applied"
	// Restoring: the rollback has begun.
	Restoring Phase = "restoring"
	// Restored: every owned change is back and verified.
	Restored Phase = "restored"
	// Conflicted: nothing of ours is left applied, but a key was changed by
	// something else and deliberately not touched. Resolved, not clean.
	Conflicted Phase = "conflicted"
	// Failed: the transaction ended with something of ours not put back.
	Failed Phase = "failed"
)

// StepPhase is where one key's change has got to.
type StepPhase string

const (
	// Intended: the write is about to happen; before and after are recorded.
	Intended StepPhase = "intended"
	// Verified: the write happened and the read-back matched.
	Verified StepPhase = "verified"
	// RolledBack: the key was put back to its baseline and verified.
	RolledBack StepPhase = "rolled-back"
	// StepConflict: the key was changed by something else; left as found.
	StepConflict StepPhase = "conflicted"
)

// Owner is the process that ran the transaction, so a recovery can tell a live
// owner (refuse) from a dead one (recover).
type Owner struct {
	PID       int   `json:"pid"`
	StartedAt int64 `json:"startedAt"`
	UID       int   `json:"uid"`
}

// Step is one service's change: its baseline, what the transaction meant it to
// become, and how far that got.
type Step struct {
	Service string              `json:"service"`
	Before  systemproxy.Service `json:"before"`
	After   systemproxy.Service `json:"after"`
	Phase   StepPhase           `json:"phase"`
	// Note carries a conflict's detail.
	Note string `json:"note,omitempty"`
}

// Matches normally identifies our proxy by its endpoints so a bypass edit cannot
// leave a session's dead listener installed. If both snapshots have the same
// endpoints, only the structured settings can distinguish them.
func (s Step) Matches(current systemproxy.Service) (atBaseline, applied bool) {
	atBaseline = current.Web == s.Before.Web && current.SecureWeb == s.Before.SecureWeb
	applied = current.Web == s.After.Web && current.SecureWeb == s.After.SecureWeb
	if !atBaseline || !applied {
		return atBaseline, applied
	}
	matches := func(snapshot systemproxy.Service) bool {
		return current.Name == snapshot.Name && current.ID == snapshot.ID &&
			current.SOCKS == snapshot.SOCKS && current.PACURL == snapshot.PACURL &&
			current.PACEnabled == snapshot.PACEnabled && current.AutoDiscovery == snapshot.AutoDiscovery &&
			slices.Equal(current.Bypass, snapshot.Bypass)
	}
	return matches(s.Before), matches(s.After)
}

// Journal is one transaction on disk.
type Journal struct {
	Version       int    `json:"version"`
	TransactionID string `json:"transactionID"`
	SessionID     string `json:"sessionID"`
	Owner         Owner  `json:"owner"`
	Phase         Phase  `json:"phase"`
	// Scope names what the transaction covers, for a person reading it.
	Scope string `json:"scope"`
	// Generation and Digest tie the transaction to the config it was applied
	// for, so a recovery can tell one session's work from another's.
	Generation int    `json:"generation"`
	Digest     string `json:"digest,omitempty"`
	Steps      []Step `json:"steps"`

	path string
}

// Create starts a journal at Prepared and syncs it before any mutation. The
// path is state/journal/<sessionID>.json, in the state root so it survives a
// logout (§3.3).
func Create(stateDir, sessionID, transactionID, scope string, owner Owner, generation int, digest string) (*Journal, error) {
	j := &Journal{
		Version: Version, TransactionID: transactionID, SessionID: sessionID, Owner: owner,
		Phase: Prepared, Scope: scope, Generation: generation, Digest: digest, Steps: []Step{},
		path: filepath.Join(stateDir, "journal", sessionID+".json"),
	}
	if err := j.save(); err != nil {
		return nil, err
	}
	return j, nil
}

// Path is where the journal lives.
func (j *Journal) Path() string { return j.path }

// save writes the journal atomically and fsynced (runtimefs.WriteAtomic does
// both), so a crash leaves either the old journal or the new one.
func (j *Journal) save() error {
	if err := os.MkdirAll(filepath.Dir(j.path), runtimefs.DirPerm); err != nil {
		return err
	}
	// A Journal is plain data (strings, numbers, slices of those); the encoder
	// cannot fail on it.
	data, _ := json.MarshalIndent(j, "", "  ")
	return runtimefs.WriteAtomic(j.path, append(data, '\n'), runtimefs.FilePerm)
}

// Intend records that a service is about to be written, with its baseline and
// the state it should become, and syncs — before the caller touches the OS.
func (j *Journal) Intend(before, after systemproxy.Service) error {
	j.Phase = Applying
	j.Steps = append(j.Steps, Step{Service: before.Name, Before: before, After: after, Phase: Intended})
	return j.save()
}

// Verify records that the last intended write happened and read back as `after`.
func (j *Journal) Verify(service string, after systemproxy.Service) error {
	s := j.step(service)
	if s == nil {
		return fmt.Errorf("no intended step for %q", service)
	}
	s.After, s.Phase = after, Verified
	if j.allVerified() {
		j.Phase = Applied
	}
	return j.save()
}

// MarkApplied is for a transaction that intended and verified every step
// itself; it sets the overall phase.
func (j *Journal) MarkApplied() error {
	j.Phase = Applied
	return j.save()
}

// BeginRestore moves the transaction into Restoring before the first
// put-back, and syncs.
func (j *Journal) BeginRestore() error {
	j.Phase = Restoring
	return j.save()
}

// Rollback records a key put back to its baseline and verified.
func (j *Journal) Rollback(service string) error {
	if s := j.step(service); s != nil {
		s.Phase = RolledBack
	}
	return j.save()
}

// Conflict records that a key was changed by something else and left as found.
func (j *Journal) Conflict(service, note string) error {
	if s := j.step(service); s != nil {
		s.Phase, s.Note = StepConflict, note
	}
	return j.save()
}

// Finish sets the terminal phase from the steps: Failed if any of our writes is
// still applied, Conflicted if a key was left to somebody else's change, else
// Restored.
func (j *Journal) Finish() error {
	j.Phase = Restored
	conflicted := false
	for _, s := range j.Steps {
		switch s.Phase {
		case Intended, Verified:
			j.Phase = Failed
			return j.save()
		case StepConflict:
			conflicted = true
		}
	}
	if conflicted {
		j.Phase = Conflicted
	}
	return j.save()
}

// Remove deletes a journal whose transaction has nothing left for a recovery to
// do — Restored, or Conflicted where the only change left is somebody else's. A
// journal in any other phase is kept: it is a recovery's only evidence.
func (j *Journal) Remove() error {
	if j.Phase != Restored && j.Phase != Conflicted {
		return fmt.Errorf("refusing to remove a journal in phase %q", j.Phase)
	}
	if err := runtimefs.RemoveFile(j.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (j *Journal) step(service string) *Step {
	for i := range j.Steps {
		if j.Steps[i].Service == service {
			return &j.Steps[i]
		}
	}
	return nil
}

func (j *Journal) allVerified() bool {
	for _, s := range j.Steps {
		if s.Phase != Verified {
			return false
		}
	}
	return len(j.Steps) > 0
}

// --- reading them back ----------------------------------------------------------

// MaxSize caps a journal read. A journal this large is corruption.
var MaxSize int64 = 4 << 20

// ErrCorrupt: a journal file did not decode or is from a newer build.
var ErrCorrupt = errors.New("journal is corrupt or from a newer version")

// Load reads a journal file for recovery.
func Load(path string) (*Journal, error) {
	data, err := runtimefs.ReadLimited(path, MaxSize)
	if err != nil {
		return nil, err
	}
	var j Journal
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if j.Version != Version {
		return nil, fmt.Errorf("%w: version %d", ErrCorrupt, j.Version)
	}
	if j.SessionID == "" || j.Owner.PID <= 0 {
		return nil, fmt.Errorf("%w: no session or owner", ErrCorrupt)
	}
	j.path = path
	return &j, nil
}

// List reads every journal under a state dir, and the paths that would not
// read, so a stuck transaction is never hidden by a broken neighbour.
func List(stateDir string) (journals []*Journal, broken map[string]error, err error) {
	dir := filepath.Join(stateDir, "journal")
	entries, err := runtimefs.ReadDirIfExists(dir)
	if err != nil {
		return nil, nil, err
	}
	broken = map[string]error{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		j, err := Load(path)
		if err != nil {
			broken[path] = err
			continue
		}
		journals = append(journals, j)
	}
	if len(broken) == 0 {
		broken = nil
	}
	return journals, broken, nil
}

// Unfinished reports whether the transaction has changes that were never put
// back — the state a recovery exists for.
func (j *Journal) Unfinished() bool {
	switch j.Phase {
	case Restored, Conflicted:
		return false
	case Prepared:
		// Prepared but nothing intended: no OS write happened, nothing to undo.
		return len(j.Steps) > 0
	default:
		return true
	}
}
