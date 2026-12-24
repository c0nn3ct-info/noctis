// Package observe is the runtime registry: one record per live session under
// run/sessions, written by the owner, read by everyone.
//
// The registry is discovery and a cache, not a coordinator (§1). A reader
// never removes a live record and never becomes an owner; it reports what it
// can read and names what it cannot.
package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"noctis/internal/compile"
	"noctis/internal/runtimefs"
)

// Schema is the record layout. A reader refuses a newer major and tolerates
// unknown fields within one.
const (
	SchemaMajor = 1
	SchemaMinor = 0
)

// Limits on what a reader takes in (§3.5). Vars so a test can lower them.
var (
	MaxRecordSize int64 = 256 << 10
	MaxRecords          = 10_000
)

const maxDepth = 32

// Lifecycle states.
const (
	Starting  = "starting"
	Active    = "active"
	Stopping  = "stopping"
	Failed    = "failed"
	Restoring = "restoring"
)

// SurfaceBrowser is the Surface of the browser helper's record: its core is
// the extension's, which noctis neither exports nor stops.
const SurfaceBrowser = "browser"

// Owner identifies the process that owns a session: PID plus its start time
// and user, so a reused PID does not look like a live owner.
type Owner struct {
	PID       int   `json:"pid"`
	StartedAt int64 `json:"startedAt"` // Unix seconds
	UID       int   `json:"uid"`
}

// Child is the core process.
type Child struct {
	PID       int   `json:"pid"`
	StartedAt int64 `json:"startedAt"` // Unix seconds
}

// CoreRef names the engine and its version.
type CoreRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// Label is the free text a session shows, already sanitised to the length
// the plan allows. Source says who wrote it.
type Label struct {
	Text   string `json:"text,omitempty"`
	Source string `json:"source"` // extension | user | none
}

// Stats is the snapshot state a session advertises.
type Stats struct {
	State  string `json:"state"` // available | unsupported | starting | stale | error | stopped
	Reason string `json:"reason,omitempty"`
}

// Record is one session as its owner describes it.
type Record struct {
	SchemaMajor int    `json:"schemaMajor"`
	SchemaMinor int    `json:"schemaMinor"`
	SessionID   string `json:"sessionID"`
	Generation  int    `json:"generation"`
	// Surface is who owns the tunnel: browser | system | run.
	Surface   string             `json:"surface"`
	Owner     Owner              `json:"owner"`
	Child     Child              `json:"child"`
	Core      CoreRef            `json:"core"`
	Endpoints []compile.Endpoint `json:"endpoints"`
	Mode      int                `json:"mode"`
	Lifecycle string             `json:"lifecycle"`
	// DesiredRevision is the store revision the session was started from;
	// AppliedRevision and AppliedConfigDigest are what runs.
	DesiredRevision     uint64 `json:"desiredRevision"`
	AppliedRevision     uint64 `json:"appliedRevision"`
	AppliedConfigDigest string `json:"appliedConfigDigest"`
	StartedAt           int64  `json:"startedAt"`
	UpdatedAt           int64  `json:"updatedAt"`
	Label               Label  `json:"label"`
	Stats               Stats  `json:"stats"`
	// Server is the display name of the server, for status; never the link.
	Server string `json:"server,omitempty"`
	// TUNAware: the owner follows mode 3 -- while the broker holds the machine
	// it dials only through the broker's gateway. Written by the browser
	// helper; a browser record without it is a helper mode 3 would break.
	TUNAware bool `json:"tunAware,omitempty"`
}

// Registry is the sessions directory.
type Registry struct {
	dir string
}

// Open names the registry under a runtime root. Nothing is created until a
// record is written.
func Open(runDir string) *Registry {
	return &Registry{dir: filepath.Join(runDir, "sessions")}
}

// Dir is where the records live.
func (r *Registry) Dir() string { return r.dir }

// SessionDir is the private directory a session keeps its files in, beside
// its record.
func (r *Registry) SessionDir(id string) string { return filepath.Join(r.dir, id) }

func (r *Registry) path(id string) string { return filepath.Join(r.dir, id+".json") }

// Write publishes a record, atomically and private.
func (r *Registry) Write(rec *Record) error {
	if rec.SessionID == "" {
		return errors.New("a record needs a session id")
	}
	rec.SchemaMajor, rec.SchemaMinor = SchemaMajor, SchemaMinor
	if err := os.MkdirAll(r.dir, runtimefs.DirPerm); err != nil {
		return err
	}
	// A Record is strings, numbers and lists of those; the encoder cannot
	// fail on it.
	data, _ := json.MarshalIndent(rec, "", "  ")
	return runtimefs.WriteAtomic(r.path(rec.SessionID), append(data, '\n'), runtimefs.FilePerm)
}

// Remove withdraws a record and the session's directory. Absent is fine.
func (r *Registry) Remove(id string) error {
	if err := runtimefs.RemoveFile(r.path(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := runtimefs.RemoveTree(r.SessionDir(id)); err != nil {
		return err
	}
	return nil
}

// Entry is one record as read, with the liveness the reader determined.
type Entry struct {
	Record Record `json:"record"`
	Path   string `json:"path"`
	// Alive: the owner's PID is running. A dead owner means a stale record,
	// which the reader reports and does not delete.
	Alive bool `json:"alive"`
}

// Problem names a file the reader could not take in.
type Problem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Listing is what a reader gets.
type Listing struct {
	Entries  []Entry   `json:"entries"`
	Problems []Problem `json:"problems,omitempty"`
	// Truncated: the directory held more files than the reader reads.
	Truncated bool `json:"truncated,omitempty"`
}

// processAlive is the liveness check, a seam for the tests.
var processAlive = ProcessAliveSince

// List reads every record, oldest first. Files that do not read are problems,
// not failures: one broken record must not hide the others.
func (r *Registry) List() (*Listing, error) {
	out := &Listing{Entries: []Entry{}}
	entries, err := runtimefs.ReadDirIfExists(r.dir)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		n++
		if n > MaxRecords {
			out.Truncated = true
			break
		}
		path := filepath.Join(r.dir, e.Name())
		rec, err := readRecord(path)
		if err != nil {
			out.Problems = append(out.Problems, Problem{Path: path, Reason: err.Error()})
			continue
		}
		out.Entries = append(out.Entries, Entry{Record: *rec, Path: path, Alive: processAlive(rec.Owner.PID, rec.Owner.StartedAt)})
	}
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Record.StartedAt < out.Entries[j].Record.StartedAt })
	return out, nil
}

func readRecord(path string) (*Record, error) {
	data, err := runtimefs.ReadLimited(path, MaxRecordSize)
	if err != nil {
		return nil, err
	}
	if tooDeep(data, maxDepth) {
		return nil, fmt.Errorf("nested deeper than %d", maxDepth)
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("does not read as a record: %v", err)
	}
	if rec.SchemaMajor != SchemaMajor {
		return nil, fmt.Errorf("record schema %d is unknown to this build (reads %d)", rec.SchemaMajor, SchemaMajor)
	}
	if rec.SessionID == "" || rec.Owner.PID <= 0 {
		return nil, errors.New("record names no session or owner")
	}
	return &rec, nil
}

func tooDeep(data []byte, max int) bool {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > max {
				return true
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

// Now is the clock the records are stamped with.
var Now = time.Now
