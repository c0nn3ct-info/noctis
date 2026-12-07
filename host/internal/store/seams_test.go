package store

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"time"
)

var errSeam = errors.New("seam")

func swap[T any](t *testing.T, target *T, value T) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

// A migration that fails leaves the store unreadable rather than writing a
// half-migrated file.
func TestReadMigrationFailure(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte(`{"schemaVersion":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	swap(t, &migrate, func(*State) error { return errSeam })
	if _, err := s.Read(); !errors.Is(err, errSeam) {
		t.Fatalf("err = %v, want the migration failure", err)
	}
}

// A value the encoder cannot render must abort the update, not write a
// truncated file. ExchangeMetadata is free-form by design, so it is the field
// a bad value can actually arrive in.
func TestUpdateEncodeFailure(t *testing.T) {
	s := newStore(t)
	// Before fn runs: the pre-image cannot be taken.
	if err := os.WriteFile(s.Path(), []byte(`{"schemaVersion":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	swap(t, &migrate, func(st *State) error {
		st.ExchangeMetadata = map[string]any{"bad": make(chan int)}
		return nil
	})
	if _, err := s.Update(0, func(*State) error { return nil }); err == nil {
		t.Fatal("want the encode failure")
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Errorf("the original file was disturbed: %v", err)
	}
}

func TestUpdateEncodeFailureAfterCallback(t *testing.T) {
	s := newStore(t)
	_, err := s.Update(0, func(st *State) error {
		st.ExchangeMetadata = map[string]any{"bad": make(chan int)}
		return nil
	})
	if err == nil {
		t.Fatal("want the encode failure")
	}
	if _, statErr := os.Stat(s.Path()); !os.IsNotExist(statErr) {
		t.Error("a file was written despite the failure")
	}
}

// A write that cannot land reports it; the previous contents stay.
func TestUpdateWriteFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only directory anyway")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: chmod only sets the read-only attribute, which does not stop creating, renaming or removing files in a directory")
	}
	dir := t.TempDir()
	s := Open(dir)
	if _, err := s.Update(0, func(st *State) error {
		st.Selection.SelectedServerID = "a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Readable, not writable: the atomic write has nowhere to put its temp
	// file, which is what a full or read-only filesystem looks like.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, err := s.Update(0, func(st *State) error {
		st.Selection.SelectedServerID = "b"
		return nil
	}); err == nil {
		t.Fatal("want the write failure")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Selection.SelectedServerID != "a" || st.Revision != 1 {
		t.Errorf("the failed write changed the store: %+v", st.Selection)
	}
}

// Quarantine takes the same lock every write does, so it cannot copy a file
// another process is in the middle of replacing.
func TestQuarantineWaitsForTheLock(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, ok, err := acquire(s.lockPath)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	t.Cleanup(held.release)
	swap(t, &LockWait, 20*time.Millisecond)
	if _, err := s.Quarantine(); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

// The quarantine copy is named for when it was taken, so two of them do not
// overwrite each other.
func TestQuarantineNameIsDated(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	swap(t, &now, func() time.Time { return time.Date(2026, 9, 5, 12, 34, 56, 0, time.UTC) })
	dest, err := s.Quarantine()
	if err != nil {
		t.Fatal(err)
	}
	if want := s.Path() + ".corrupt-20260905T123456Z"; dest != want {
		t.Errorf("dest = %q, want %q", dest, want)
	}
}

// A copy that cannot be written is reported rather than silently skipped.
func TestQuarantineWriteFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only directory anyway")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: chmod only sets the read-only attribute, which does not stop creating, renaming or removing files in a directory")
	}
	dir := t.TempDir()
	s := Open(dir)
	if err := os.WriteFile(s.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, ok, err := acquire(s.lockPath)
	if err != nil || !ok {
		t.Fatal(err)
	}
	held.release()
	// The store is readable, the directory is not writable: the copy has
	// nowhere to land.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := s.Quarantine(); err == nil {
		t.Fatal("want the write failure")
	}
}

// A store that will not decode fails the update rather than being overwritten
// with a fresh one.
func TestUpdateRefusesCorruptStore(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(0, func(*State) error { return nil }); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil || string(data) != "{not json" {
		t.Errorf("the corrupt file was disturbed: %q %v", data, err)
	}
}
