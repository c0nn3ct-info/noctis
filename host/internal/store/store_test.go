package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/domain"
)

func newStore(t *testing.T) *Store { return Open(t.TempDir()) }

func server(t *testing.T, uri string) *domain.Server {
	t.Helper()
	s, err := domain.ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A store that does not exist yet is a clean installation, not an error.
func TestReadMissingIsCleanInstall(t *testing.T) {
	st, err := newStore(t).Read()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if st.Revision != 0 || st.SchemaVersion != SchemaVersion {
		t.Errorf("got %+v", st)
	}
	if st.Servers == nil || len(st.Servers) != 0 {
		t.Errorf("servers = %v, want an empty slice", st.Servers)
	}
	if st.Preferences.PreferredCore != "auto" {
		t.Errorf("preferences were not defaulted: %+v", st.Preferences)
	}
}

func TestUpdateWritesAndBumpsRevision(t *testing.T) {
	s := newStore(t)
	got, err := s.Update(0, func(st *State) error {
		st.Servers = append(st.Servers, server(t, "trojan://pw@t.example:443#T"))
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if got.Revision != 1 {
		t.Errorf("revision = %d, want 1", got.Revision)
	}
	reread, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(reread.Servers) != 1 || reread.Servers[0].Name != "T" {
		t.Fatalf("what came back: %+v", reread.Servers)
	}
	// The store holds credentials, so the file is private.
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
	}
}

// A command that changed nothing writes nothing. Bumping the revision on a
// no-op would break every other caller's expectedRevision for free.
func TestUpdateNoOpDoesNotWrite(t *testing.T) {
	s := newStore(t)
	if _, err := s.Update(0, func(st *State) error {
		st.Servers = append(st.Servers, server(t, "trojan://pw@t.example:443#T"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(s.Path())
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.Update(0, func(*State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 {
		t.Errorf("revision = %d, want it unchanged at 1", got.Revision)
	}
	after, err := os.Stat(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Error("the file was rewritten for a no-op")
	}
}

// A write that reorders a slice without changing it is still a no-op; the
// comparison is on the encoded bytes, not on a pointer.
func TestUpdateDetectsRealChangesOnly(t *testing.T) {
	s := newStore(t)
	if _, err := s.Update(0, func(st *State) error {
		st.Preferences.SpeedUnit = "bits"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Update(0, func(st *State) error {
		st.Preferences.SpeedUnit = "bits"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 {
		t.Errorf("revision = %d, want 1", got.Revision)
	}
}

func TestUpdateRevisionConflict(t *testing.T) {
	s := newStore(t)
	if _, err := s.Update(0, func(st *State) error {
		st.Selection.SelectedServerID = "a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Somebody read revision 0, thought about it, and now wants to write.
	_, err := s.Update(0+0, func(st *State) error { return nil })
	if err != nil {
		t.Fatalf("expectedRevision 0 must mean 'whatever it is now': %v", err)
	}
	_, err = s.Update(99, func(st *State) error {
		st.Selection.SelectedServerID = "b"
		return nil
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("err = %v, want ErrRevisionConflict", err)
	}
	// And the store was not touched.
	st, _ := s.Read()
	if st.Selection.SelectedServerID != "a" {
		t.Errorf("selection = %q", st.Selection.SelectedServerID)
	}
}

// An error out of the callback aborts the write; the store keeps what it had.
func TestUpdateCallbackErrorAborts(t *testing.T) {
	s := newStore(t)
	boom := errors.New("boom")
	_, err := s.Update(0, func(st *State) error {
		st.Selection.SelectedServerID = "a"
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(s.Path()); !os.IsNotExist(statErr) {
		t.Error("a failed update created the file")
	}
}

// --- corruption and schema -------------------------------------------------

func TestReadCorrupt(t *testing.T) {
	for _, contents := range []string{"", "   \n", "{not json", "[1,2,3]"} {
		s := newStore(t)
		if err := os.WriteFile(s.Path(), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%q -> %v, want ErrCorrupt", contents, err)
		}
	}
}

// A store from a newer noctis is read-only. A downgrade that "migrates" a
// schema it has never seen destroys data.
func TestReadFutureSchema(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte(`{"schemaVersion":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Read()
	if !errors.Is(err, ErrFutureSchema) {
		t.Fatalf("err = %v, want ErrFutureSchema", err)
	}
	if !strings.Contains(err.Error(), "99") {
		t.Errorf("err = %v, want it to name the schema it found", err)
	}
	// And Update refuses too, rather than overwriting it.
	if _, err := s.Update(0, func(*State) error { return nil }); !errors.Is(err, ErrFutureSchema) {
		t.Errorf("update: err = %v", err)
	}
}

// A file missing half its fields still reads: the rest of the program never has
// to check for a nil slice.
func TestReadPartialFileNormalizes(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte(`{"schemaVersion":1,"revision":4}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Servers == nil || st.Subscriptions == nil || st.RoutingProfiles == nil {
		t.Errorf("nil slices survived: %+v", st)
	}
	if st.Identity.Source != "none" || st.Routing.Mode != domain.RoutingRules {
		t.Errorf("defaults not applied: %+v", st)
	}
	if st.Revision != 4 {
		t.Errorf("revision = %d", st.Revision)
	}
}

// A schema older than this build is brought forward on read. The migration is
// idempotent, so a crash between migrating and writing leaves nothing half-done.
func TestReadMigratesOldSchema(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte(`{"revision":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.SchemaVersion != SchemaVersion {
		t.Errorf("schemaVersion = %d", st.SchemaVersion)
	}
}

// Quarantine copies rather than renames: a renamed store looks absent to the
// next writer, which would take it for a clean install and write over the only
// evidence of what was lost.
func TestQuarantineCopies(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest, err := s.Quarantine()
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Errorf("the original is gone: %v", err)
	}
	saved, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != "{not json" {
		t.Errorf("the copy is %q", saved)
	}
	if !strings.Contains(dest, ".corrupt-") {
		t.Errorf("name = %q", dest)
	}
}

func TestQuarantineMissingFile(t *testing.T) {
	if _, err := newStore(t).Quarantine(); err == nil {
		t.Fatal("want an error for a store that is not there")
	}
}

// --- locking ---------------------------------------------------------------

// Two updates in the same process serialise rather than losing one.
func TestConcurrentUpdatesSerialize(t *testing.T) {
	s := newStore(t)
	const writers = 8
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Update(0, func(st *State) error {
				st.Servers = append(st.Servers, &domain.Server{ID: string(rune('a' + i))})
				return nil
			})
			if err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	st, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Servers) != writers {
		t.Errorf("got %d servers, want %d — an update was lost", len(st.Servers), writers)
	}
	if st.Revision != writers {
		t.Errorf("revision = %d, want %d", st.Revision, writers)
	}
}

// The wait is bounded: a lock somebody else is holding fails with ErrBusy
// rather than hanging the command.
func TestLockWaitIsBounded(t *testing.T) {
	s := newStore(t)
	held, ok, err := acquire(s.lockPath)
	if err != nil || !ok {
		t.Fatalf("could not take the lock first: ok=%v err=%v", ok, err)
	}
	t.Cleanup(held.release)

	old := LockWait
	LockWait = 30 * time.Millisecond
	t.Cleanup(func() { LockWait = old })

	start := time.Now()
	_, err = s.Update(0, func(*State) error { return nil })
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("waited %s, which is not bounded", elapsed)
	}
}

// A lock path that cannot be opened at all is a real failure, not a busy loop.
func TestLockOpenFailure(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	s.lockPath = filepath.Join(dir, "missing-dir", "store.lock")
	if _, err := s.Update(0, func(*State) error { return nil }); err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want a real failure", err)
	}
}

// A directory that cannot hold the store surfaces at the first write, naming
// the file, rather than at a construction step that can only guess.
func TestWriteIntoUnusableDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(file, "under")).Update(0, func(st *State) error {
		st.Selection.SelectedServerID = "a"
		return nil
	}); err == nil {
		t.Fatal("want an error")
	}
}

// --- lookups ---------------------------------------------------------------

func TestLookups(t *testing.T) {
	a := server(t, "trojan://pw@a.example:443#A")
	b := server(t, "trojan://pw@b.example:443#B")
	st := NewState()
	st.Servers = append(st.Servers, a, b)
	st.Subscriptions = append(st.Subscriptions, &Subscription{ID: "s1", Name: "Sub"})

	if got := st.ServerByID(b.ID); got != b {
		t.Errorf("ServerByID = %v", got)
	}
	if got := st.ServerByID("nope"); got != nil {
		t.Errorf("ServerByID(missing) = %v", got)
	}
	if got := st.SubscriptionByID("s1"); got == nil || got.Name != "Sub" {
		t.Errorf("SubscriptionByID = %v", got)
	}
	if got := st.SubscriptionByID("nope"); got != nil {
		t.Errorf("SubscriptionByID(missing) = %v", got)
	}
	if got := st.ServerByFingerprint(a.Fingerprint); got != a {
		t.Errorf("ServerByFingerprint = %v", got)
	}
	// An empty fingerprint matches nothing, or every server without one would
	// look like the same tunnel.
	if got := st.ServerByFingerprint(""); got != nil {
		t.Errorf("ServerByFingerprint(\"\") = %v", got)
	}
	if got := st.ServerByFingerprint("nope"); got != nil {
		t.Errorf("ServerByFingerprint(missing) = %v", got)
	}
}

// The file a user opens to see what noctis stored about them should be
// readable, and it must round-trip.
func TestFileIsReadableJSON(t *testing.T) {
	s := newStore(t)
	if _, err := s.Update(0, func(st *State) error {
		st.Servers = append(st.Servers, server(t, "trojan://pw@t.example:443#T"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\n  \"servers\"") {
		t.Errorf("not indented:\n%s", data)
	}
	var round State
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatalf("does not round-trip: %v", err)
	}
}

// A store past the size cap is refused rather than read into memory.
func TestReadRejectsOversizedFile(t *testing.T) {
	s := newStore(t)
	old := MaxSize
	MaxSize = 16
	t.Cleanup(func() { MaxSize = old })
	if err := os.WriteFile(s.Path(), []byte(strings.Repeat("x", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(); err == nil {
		t.Fatal("want an error")
	}
}
