package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"noctis/internal/runtimefs"
)

// Errors a caller has to tell apart. Each one means a different next step:
// wait and retry, re-read and rebase, restore a backup, upgrade noctis.
var (
	// ErrBusy: another process held the lock past the bounded wait. The edit
	// was not attempted; retrying is safe.
	ErrBusy = errors.New("store is busy")
	// ErrRevisionConflict: the store changed between the read and the write.
	// The caller has to look at the new state, not overwrite it.
	ErrRevisionConflict = errors.New("store changed since it was read")
	// ErrCorrupt: the file did not decode. The store is read-only until
	// somebody decides what to keep.
	ErrCorrupt = errors.New("store is corrupt")
	// ErrFutureSchema: written by a newer noctis. Read-only, because a
	// downgrade that "migrates" a schema it has never seen destroys data.
	ErrFutureSchema = errors.New("store was written by a newer version")
)

// Tunables. Vars so the tests do not spend two real seconds proving the wait is
// bounded.
var (
	// LockWait is the bounded wait for the lock. Two seconds is long enough to
	// ride out another process's read-modify-write and short enough that a
	// command does not look hung.
	LockWait = 2 * time.Second
	// lockPoll is how often the wait retries.
	lockPoll = 10 * time.Millisecond
	// MaxSize caps a read. A store this large is a bug or an attack, and
	// reading it unbounded turns either into an out-of-memory kill.
	MaxSize int64 = 32 << 20
	// now is the clock, so a corrupt-copy name is predictable in a test.
	now = time.Now
)

// Store is one store.json and the lock beside it.
type Store struct {
	path     string
	lockPath string
}

// Open names the store inside a data directory.
//
// It creates nothing and cannot fail: a store that does not exist yet is a
// clean installation, not an error, and the directory is the caller's to
// prepare (runtimefs.Open already does, with the ownership checks). A directory
// that turns out to be unusable surfaces at the first write, naming the file.
func Open(dataDir string) *Store {
	return &Store{
		path:     filepath.Join(dataDir, "store.json"),
		lockPath: filepath.Join(dataDir, "store.lock"),
	}
}

// Path is where the store lives. For diagnostics and for the error messages
// that tell a user which file to look at.
func (s *Store) Path() string { return s.path }

// Read returns the current state without taking the lock.
//
// Unlocked on purpose: a reader that blocks behind a writer turns `noctis ls`
// into something that can hang, and the write is atomic, so an unlocked read
// sees either the old file or the new one and never a half-written mix. What it
// does not get is a guarantee that the state is still current a moment later,
// which is what Revision and Update's expectedRevision are for.
func (s *Store) Read() (*State, error) {
	data, err := runtimefs.ReadLimited(s.path, MaxSize)
	if errors.Is(err, os.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return nil, err
	}
	return decode(data)
}

func decode(data []byte) (*State, error) {
	// An empty file is a write that was interrupted before it could be a write
	// at all; treating it as a clean installation would silently discard
	// whatever was there. It is corruption.
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: the file is empty", ErrCorrupt)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if st.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("%w: schema %d, this build understands %d",
			ErrFutureSchema, st.SchemaVersion, SchemaVersion)
	}
	if err := migrate(&st); err != nil {
		return nil, err
	}
	normalize(&st)
	return &st, nil
}

// migrate brings an older schema forward. Migrations are pure and idempotent:
// they are re-run on every read, so a crash between the migration and the write
// leaves nothing half-done. A var so the tests can drive the refusal path a
// real failing migration would take.
var migrate = func(st *State) error {
	// Version 0 is a file written before the field existed. There is no such
	// release; the case is here so the first real migration has a shape to
	// follow rather than being invented under pressure.
	if st.SchemaVersion < SchemaVersion {
		st.SchemaVersion = SchemaVersion
	}
	return nil
}

// normalize fills in what a hand-edited or partial file left out, so the rest
// of the program never has to check for a nil slice.
func normalize(st *State) {
	base := NewState()
	if st.Servers == nil {
		st.Servers = base.Servers
	}
	if st.Subscriptions == nil {
		st.Subscriptions = base.Subscriptions
	}
	if st.RoutingProfiles == nil {
		st.RoutingProfiles = base.RoutingProfiles
	}
	if st.Identity.Source == "" {
		st.Identity.Source = base.Identity.Source
	}
	if st.Routing.Mode == "" {
		st.Routing.Mode = base.Routing.Mode
	}
}

// Update is the only way the store changes: read, modify, validate, write, all
// under one OS lock.
//
// expectedRevision guards against the edit racing another process. Zero means
// "whatever it is now", which is right for a command that reads and writes in
// one step and wrong for anything that showed the user a value first.
//
// Anything slow — a network fetch, parsing a subscription — belongs outside
// this call. The lock is held for a read, a function call and a write.
func (s *Store) Update(expectedRevision uint64, fn func(*State) error) (*State, error) {
	lock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer lock.release()

	before, err := s.Read()
	if err != nil {
		return nil, err
	}
	if expectedRevision != 0 && before.Revision != expectedRevision {
		return nil, fmt.Errorf("%w: it is at revision %d, you read %d",
			ErrRevisionConflict, before.Revision, expectedRevision)
	}

	// The revision is bumped before the pre-image is taken, so the two
	// encodings differ only where fn changed something. The question the
	// comparison asks is "would this write produce a different file", and the
	// new revision is part of the file either way.
	before.Revision++
	original, err := encode(before)
	if err != nil {
		return nil, err
	}
	if err := fn(before); err != nil {
		return nil, err
	}
	after, err := encode(before)
	if err != nil {
		return nil, err
	}
	// A command that changed nothing writes nothing, and gives the revision
	// back. Bumping it on a no-op would break every other caller's
	// expectedRevision for free.
	if bytes.Equal(original, after) {
		before.Revision--
		return before, nil
	}
	if err := runtimefs.WriteAtomic(s.path, after, runtimefs.FilePerm); err != nil {
		return nil, err
	}
	return before, nil
}

func encode(st *State) ([]byte, error) {
	// Indented: the file is small, and a user who opens it to see what noctis
	// stored about them should be able to read it.
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// lock takes the OS lock, waiting a bounded time for another process.
func (s *Store) lock() (*fileLock, error) {
	deadline := now().Add(LockWait)
	for {
		lock, ok, err := acquire(s.lockPath)
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", s.lockPath, err)
		}
		if ok {
			return lock, nil
		}
		if !now().Before(deadline) {
			return nil, fmt.Errorf("%w: another noctis is writing to %s", ErrBusy, s.path)
		}
		time.Sleep(lockPoll)
	}
}

// Quarantine copies a store that will not decode to a dated name, under the
// lock, and reports where it went.
//
// A copy, not a rename. Renaming it would make the store look absent to the
// next writer, which would take it for a clean installation and write a new
// empty one over the top of the only evidence of what was lost.
func (s *Store) Quarantine() (string, error) {
	lock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer lock.release()

	data, err := runtimefs.ReadLimited(s.path, MaxSize)
	if err != nil {
		return "", err
	}
	dest := fmt.Sprintf("%s.corrupt-%s", s.path, now().UTC().Format("20060102T150405Z"))
	if err := runtimefs.WriteAtomic(dest, data, runtimefs.FilePerm); err != nil {
		return "", err
	}
	return dest, nil
}
