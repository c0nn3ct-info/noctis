package observe

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/testcore"
)

func record(id string, pid int) *Record {
	return &Record{
		SessionID: id, Generation: 1, Surface: "system", Owner: Owner{PID: pid, StartedAt: 100, UID: 501},
		Child: Child{PID: pid + 1, StartedAt: 101}, Core: CoreRef{ID: "sing-box", Version: "1.13.21"},
		Endpoints: []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 1080}},
		Mode:      0, Lifecycle: Active, StartedAt: 100, UpdatedAt: 100, Label: Label{Source: "none"}, Stats: Stats{State: "unsupported"},
	}
}

func TestWriteListRemove(t *testing.T) {
	r := Open(t.TempDir())
	if l, err := r.List(); err != nil || len(l.Entries) != 0 || l.Truncated {
		t.Fatalf("empty registry: %+v %v", l, err)
	}
	me := os.Getpid()
	live := record("aaaa", me)
	live.Owner.StartedAt = time.Now().Unix()
	if err := r.Write(live); err != nil {
		t.Fatal(err)
	}
	if err := r.Write(record("bbbb", 999_999_9)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.SessionDir("aaaa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if p := testcore.OwnerOnly(filepath.Join(r.Dir(), "aaaa.json")); p != "" {
		t.Errorf("record file: %s", p)
	}
	l, err := r.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 2 || len(l.Problems) != 0 {
		t.Fatalf("listing = %+v", l)
	}
	byID := map[string]Entry{}
	for _, e := range l.Entries {
		byID[e.Record.SessionID] = e
	}
	if !byID["aaaa"].Alive || byID["bbbb"].Alive {
		t.Errorf("liveness: %+v", byID)
	}
	if byID["aaaa"].Record.SchemaMajor != SchemaMajor || byID["aaaa"].Record.Core.Version != "1.13.21" {
		t.Errorf("record = %+v", byID["aaaa"].Record)
	}
	// A stale record is reported, never removed by the reader.
	if _, err := os.Stat(filepath.Join(r.Dir(), "bbbb.json")); err != nil {
		t.Error("the reader removed a stale record")
	}
	if err := r.Remove("aaaa"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.SessionDir("aaaa")); !os.IsNotExist(err) {
		t.Error("the session directory survived Remove")
	}
	if err := r.Remove("aaaa"); err != nil {
		t.Errorf("removing twice: %v", err)
	}
	l, _ = r.List()
	if len(l.Entries) != 1 {
		t.Errorf("after remove: %+v", l.Entries)
	}
}

func TestWriteRejectsAnonymousRecord(t *testing.T) {
	r := Open(t.TempDir())
	if err := r.Write(&Record{}); err == nil {
		t.Error("a record without a session id was written")
	}
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(filepath.Join(file, "run")).Write(record("x", 1)); err == nil {
		t.Error("a directory that cannot be made was accepted")
	}
}

// Broken files are problems beside the good entries, not a failed listing.
func TestListProblems(t *testing.T) {
	r := Open(t.TempDir())
	if err := r.Write(record("good", os.Getpid())); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(r.Dir(), name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("junk.json", "{not json")
	write("future.json", `{"schemaMajor":2,"sessionID":"f","owner":{"pid":1}}`)
	write("anon.json", `{"schemaMajor":1,"sessionID":"","owner":{"pid":0}}`)
	write("deep.json", strings.Repeat("[", 40)+strings.Repeat("]", 40))
	write("big.json", strings.Repeat(" ", int(MaxRecordSize)+1))
	write("notes.txt", "ignored")
	if err := os.Mkdir(filepath.Join(r.Dir(), "dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := r.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 1 || l.Entries[0].Record.SessionID != "good" {
		t.Errorf("entries = %+v", l.Entries)
	}
	if len(l.Problems) != 5 {
		t.Errorf("problems = %+v", l.Problems)
	}
	reasons := ""
	for _, p := range l.Problems {
		reasons += p.Reason + "\n"
	}
	for _, want := range []string{"does not read", "schema 2 is unknown", "names no session", "nested deeper", "larger"} {
		if !strings.Contains(reasons, want) {
			t.Errorf("missing %q in %s", want, reasons)
		}
	}
}

func TestListLimitsAndErrors(t *testing.T) {
	r := Open(t.TempDir())
	if err := os.MkdirAll(r.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := processAlive
	processAlive = func(int, int64) bool { return true }
	t.Cleanup(func() { processAlive = old })
	for i := 0; i < 5; i++ {
		if err := r.Write(record(strings.Repeat("a", i+1), 100+i)); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.List()
	if err != nil || len(l.Entries) != 5 || l.Truncated {
		t.Fatalf("listing = %+v %v", l, err)
	}
	oldMax := MaxRecords
	MaxRecords = 3
	t.Cleanup(func() { MaxRecords = oldMax })
	l, err = r.List()
	if err != nil || len(l.Entries) != 3 || !l.Truncated {
		t.Fatalf("truncated listing = %+v %v", l, err)
	}
	MaxRecords = oldMax
	// A registry directory that is a file is an error, not an empty list.
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Registry{dir: file}).List(); err == nil {
		t.Error("a file for a directory listed fine")
	}
}

// A record or a session directory that cannot be removed is an error, not a
// silent leftover.
func TestRemoveFailures(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes anything")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: chmod only sets the read-only attribute, which does not stop creating, renaming or removing files in a directory")
	}
	r := Open(t.TempDir())
	if err := r.Write(record("locked", os.Getpid())); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(r.Dir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.Dir(), 0o700) })
	if err := r.Remove("locked"); err == nil {
		t.Error("removing from a read-only directory succeeded")
	}
	if err := os.Chmod(r.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(r.SessionDir("locked"), "inner")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(inner, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(inner, 0o700) })
	if err := r.Remove("locked"); err == nil {
		t.Error("removing an undeletable session directory succeeded")
	}
}

func TestProcessAlive(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Error("this process is alive")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Error("a non-positive pid is not alive")
	}
	if ProcessAlive(999_999_9) {
		t.Error("an absurd pid is alive")
	}
	// PID 1 is somebody else's and exists on every unix.
	if runtime.GOOS != "windows" && os.Getuid() != 0 && !ProcessAlive(1) {
		t.Error("init is alive")
	}
}

func TestNowIsAClock(t *testing.T) {
	if Now().IsZero() {
		t.Error("Now is zero")
	}
}

// Another command lists the registry while the owner updates and withdraws its
// record: `noctis stop` does so for as long as it waits. Neither the update nor
// the removal may fail for that, or a session that ended stays on record.
func TestARecordIsUpdatedAndGoesWhileItIsRead(t *testing.T) {
	r := Open(t.TempDir())
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = r.List()
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for i := range 100 {
		rec := record("cccc", os.Getpid())
		for range 2 {
			if err := r.Write(rec); err != nil {
				t.Fatalf("round %d: write: %v", i, err)
			}
		}
		if err := r.Remove("cccc"); err != nil {
			t.Fatalf("round %d: remove: %v", i, err)
		}
	}
}
