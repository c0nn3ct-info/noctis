package tun

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"noctis/internal/privileged"
	"noctis/internal/runtimefs"
)

// Step is how far raising or tearing down the capture has got. Each one is
// written, fsynced, before the broker does the thing it names, so a restarted
// broker reads what may be in effect and not only what is known to be (§5).
type Step string

const (
	Preparing   Step = "preparing"
	FilterUp    Step = "filter-up"
	CaptureUp   Step = "capture-up"
	Active      Step = "active"
	Blocked     Step = "blocked"
	Stopping    Step = "stopping"
	CaptureDown Step = "capture-down"
	FilterDown  Step = "filter-down"
	Done        Step = "done"
)

// Record is the session's durable state: who owns it, what is in effect, and
// the credentials a recovered capture reuses so no core restarts. It holds
// secrets; the file is 0600 in the broker's protected state dir and a Record is
// never logged.
type Record struct {
	Session string
	// Boot is the kernel's boot identity when the capture was raised; a recovery
	// that finds another one knows the machine restarted, so the session cannot
	// come back.
	Boot        string `json:",omitempty"`
	OwnerUID    int
	Phase       Step
	PFToken     string
	Interface   string
	Upstream    privileged.Upstream
	Gateway     privileged.Upstream
	GatewayPort int
	Spec        privileged.TUNSpec
	Gen         uint64
	// Pin is the scoped host route this broker added for the default gateway
	// (see GatewayPin), nil when none was. It is written as soon as the route
	// exists, so a broker that dies, or a recovery that finds the record in any
	// phase, knows to delete it. A route that was already there is never
	// recorded: it is not ours to delete.
	Pin *ScopedRoute `json:",omitempty"`
	// StalePins are routes a Retry or a resume tried to remove and could not. They
	// stay in the record so that the next teardown, and a recovery, try again; a
	// route dropped from the record at the first failure would be treated as
	// foreign by every later pin and never leave.
	StalePins []ScopedRoute `json:",omitempty"`
	// GatewayRoute is the system's own route to the default gateway, which the
	// capture core's takes the place of (see GatewayRoute), nil when there was none
	// to replace. It is written BEFORE the core starts, so whatever ends the capture
	// puts it back.
	GatewayRoute *GatewayRoute `json:",omitempty"`
	// DNS is the system DNS override (see DNSOverrider), nil when none was
	// wanted. It is written BEFORE the override is, so a broker that dies mid-write,
	// or a recovery that finds the record in any phase, knows to remove it. It
	// stays through blocked (the system's DNS then points at a dead capture, which
	// is closed, not open) and is cleared only once its removal is checked.
	DNS *DNSOverride `json:",omitempty"`
}

// next lists, per phase, the phases that may follow it. A repeat of the same
// phase is always allowed (an updated record, a retry's new interface) and is
// handled apart from this table.
var next = map[Step][]Step{
	Preparing:   {FilterUp, Stopping},
	FilterUp:    {CaptureUp, Stopping},
	CaptureUp:   {Active, Stopping},
	Active:      {Blocked, Stopping},
	Blocked:     {CaptureUp, Stopping},
	Stopping:    {CaptureDown},
	CaptureDown: {FilterDown},
	FilterDown:  {Done},
	Done:        {Preparing},
}

// journalFile is the record's name in the broker's state dir.
const journalFile = "tun.json"

// maxSize caps a read; a record this large is corruption.
const maxSize int64 = 1 << 20

// ErrCorrupt: the journal file did not decode or names a phase this build does
// not know. Recovery decides what to do; nothing here discards it.
var ErrCorrupt = errors.New("tun journal is corrupt")

// ErrUntrusted: the journal file reads, but this broker will not act on it —
// someone other than the administrators could have written it (Windows), or
// it names a DNS override for another OS. Unlike ErrCorrupt the record and the
// filter stay; unlike a transient read failure (a sharing violation) no retry
// will change it, so it waits for an administrator (review C6).
var ErrUntrusted = errors.New("tun journal is not trusted")

// ErrNotDurable: the record was written and renamed in place but the directory
// fsync failed, so it may not survive a crash. The record is on disk and in
// memory; the caller must not act on the phase.
var ErrNotDurable = errors.New("tun journal record is not durable")

// The journal's commit, per OS (review H1). On unix a record is durable once
// the temp file is fsynced, renamed in place and the directory fsynced. On
// Windows a directory opened read-only cannot be flushed (FlushFileBuffers
// needs write access), so the directory step is skipped: the temp file is
// flushed, and the replace is MoveFileEx with MOVEFILE_WRITE_THROUGH, which
// returns once the rename is on disk (NTFS journals it).
var (
	// syncFile is the fsync of the file, and of the directory where there is
	// one. It is a seam so a test can fail either one.
	syncFile = func(f *os.File) error { return f.Sync() }
	// journalRename is runtimefs.ReplaceFile: os.Rename on unix, the
	// write-through MoveFileEx on Windows.
	journalRename = runtimefs.ReplaceFile
	// journalDirSync says whether a rename is made durable by a directory
	// fsync; false where the rename itself is (Windows).
	journalDirSync = runtime.GOOS != "windows"
	// journalRead reads the record; on Windows only from a file whose owner
	// and descriptor show nobody else could have written it (review H5).
	journalRead = readJournal
	// journalPrepare readies a temp record before it is written; on Windows
	// it gives the file to the administrators when the writer would own it.
	journalPrepare = prepareJournalFile
)

// Journal is the phase journal of one broker.
type Journal struct {
	mu   sync.Mutex
	dir  string
	last *Record
}

// Open prepares the state dir and reads the record in it, so the first Advance
// is judged against what a previous broker left. A corrupt record is an error:
// writing over it would destroy what a recovery needs.
func Open(stateDir string) (*Journal, error) {
	if err := runtimefs.EnsureDir(stateDir); err != nil {
		return nil, err
	}
	r, err := Load(stateDir)
	if err != nil {
		return nil, err
	}
	return &Journal{dir: stateDir, last: r}, nil
}

// Load reads the record, or nil when there is none.
func Load(stateDir string) (*Record, error) {
	data, err := journalRead(filepath.Join(stateDir, journalFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if errors.Is(err, runtimefs.ErrTooLarge) {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if r.DNS != nil {
		// A valid record from another OS must stay in place. ErrCorrupt
		// would tell recovery to quarantine it and flush the filter.
		if err := checkOverride(*r.DNS); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUntrusted, err)
		}
	}
	if _, ok := next[r.Phase]; !ok {
		return nil, fmt.Errorf("%w: phase %q", ErrCorrupt, r.Phase)
	}
	return &r, nil
}

// Advance records r before the caller acts on its phase. It refuses a
// transition the state machine does not allow.
//
// Callers must treat any error as "the machine may or may not be in the new
// phase" and must not act on the phase. A failure before the rename (create,
// write, file fsync) keeps the previous record. A directory fsync failure comes
// after the rename: the new record stays on disk and in memory, because a
// recovery must never see less than was done, and the error wraps
// ErrNotDurable. A recovery that finds a phase ahead of what was acted on redoes
// idempotent teardown, which is safe; rewinding would not be.
func (j *Journal) Advance(r Record) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.allowed(r.Phase); err != nil {
		return err
	}
	// A Record is plain data; the encoder cannot fail on it.
	data, _ := json.MarshalIndent(r, "", "  ")
	data = append(data, '\n')
	// Load refuses a record beyond maxSize as corruption, so one that large is
	// not written: the last readable record stays.
	if int64(len(data)) > maxSize {
		return runtimefs.ErrTooLarge
	}
	if err := j.replace(data); err != nil {
		return err
	}
	j.last = &r
	if err := syncDir(j.dir); err != nil {
		return fmt.Errorf("%w: %v", ErrNotDurable, err)
	}
	return nil
}

// Stamp records gen in the record as last written, at its phase, so a broker
// restarted after it starts its generations past every one published under the
// record. A generation the record already carries, or no record, writes
// nothing.
func (j *Journal) Stamp(gen uint64) error {
	j.mu.Lock()
	last := j.last
	j.mu.Unlock()
	if last == nil || last.Gen >= gen {
		return nil
	}
	r := *last
	r.Gen = gen
	return j.Advance(r)
}

func (j *Journal) allowed(to Step) error {
	if _, ok := next[to]; !ok {
		return fmt.Errorf("unknown tun phase %q", to)
	}
	if j.last == nil {
		if to != Preparing {
			return fmt.Errorf("a tun journal starts at %q, not %q", Preparing, to)
		}
		return nil
	}
	from := j.last.Phase
	if to == from {
		return nil
	}
	for _, n := range next[from] {
		if n == to {
			return nil
		}
	}
	return fmt.Errorf("tun phase %q cannot follow %q", to, from)
}

// syncDir fsyncs a directory so a rename in it is durable. Windows uses
// write-through moves because a read-only directory handle cannot be synced.
func syncDir(dir string) error {
	if !journalDirSync {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return syncFile(d)
}

// replace swaps the record's content through a temp file, fsynced before the
// rename, so a crash leaves either the old record or the new one.
func (j *Journal) replace(data []byte) error {
	f, err := os.CreateTemp(j.dir, journalFile+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// CreateTemp makes the file 0600, which is the mode the record keeps.
	if err = journalPrepare(f); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = journalRename(tmp, filepath.Join(j.dir, journalFile))
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Clear removes the record once recovery has nothing left to do, and forgets
// it, so the next session starts a fresh journal at preparing. It does not fsync
// the directory: if the removal is lost in a crash, the old record reappears at
// a phase of done or earlier, and recovery redoes idempotent teardown, which is
// fail-safe where a lost record would not be.
func (j *Journal) Clear() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := runtimefs.RemoveFile(filepath.Join(j.dir, journalFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	j.last = nil
	return nil
}

// Quarantine moves a record that cannot be read aside, so a fresh Open can
// succeed while the evidence is kept for a person. It renames tun.json to
// tun.json.corrupt-<unix-nanos> (the mode travels with the file), fsyncs the
// directory and returns the new path. With no record it does nothing and
// returns "". Recovery flushes the anchor first, then quarantines, then opens.
func Quarantine(stateDir string) (string, error) {
	from := filepath.Join(stateDir, journalFile)
	to := fmt.Sprintf("%s.corrupt-%d", from, time.Now().UnixNano())
	if err := journalRename(from, to); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return to, syncDir(stateDir)
}
