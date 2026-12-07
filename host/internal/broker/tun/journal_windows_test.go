package tun

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// These run on the Windows VM, elevated: the state directory is SYSTEM's and
// the administrators', as the service's is.

// securedState is a state directory with the service's descriptor.
func securedState(t *testing.T) string {
	t.Helper()
	elevated(t)
	dir := filepath.Join(t.TempDir(), "state")
	if err := privileged.SecureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Review H1: a directory opened read-only cannot be flushed on Windows, which
// is why the journal does not try. The record is durable through the file's
// own flush and a write-through replace, and every step of a session can be
// journalled.
func TestJournalCommitsOnNTFS(t *testing.T) {
	dir := securedState(t)
	if d, err := os.Open(dir); err == nil {
		if err := d.Sync(); err == nil {
			t.Log("note: this Windows flushed a read-only directory handle")
		}
		d.Close()
	}
	j, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Step{Preparing, FilterUp, CaptureUp, Active} {
		if err := j.Advance(rec(s)); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	got, err := Load(dir)
	if err != nil || got == nil || got.Phase != Active {
		t.Fatalf("read back %+v, %v", got, err)
	}
	// Nothing left of the temp files.
	if left, _ := filepath.Glob(filepath.Join(dir, journalFile+".tmp*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	path, err := Quarantine(dir)
	if err != nil || path == "" {
		t.Fatalf("quarantine: %q, %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(dir, journalFile)); !os.IsNotExist(err) {
		t.Fatalf("the journal is still in place: %v", err)
	}
}

// Review H5: the journal is read from a handle whose owner and descriptor are
// judged first. A record another user may write is not trusted, and is not
// taken for corruption either (which would flush the filter): recovery keeps
// the filter and starts nothing.
func TestJournalRefusesARecordUsersMayWrite(t *testing.T) {
	dir := securedState(t)
	j, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Advance(rec(Preparing)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, journalFile)
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-5-32-545:(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	_, err = Load(dir)
	if err == nil || errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrUntrusted) || !strings.Contains(err.Error(), "S-1-5-32-545") {
		t.Fatalf("Load = %v", err)
	}
}

// A link at the journal's name is the link itself, never what it leads to.
func TestJournalRefusesALink(t *testing.T) {
	dir := securedState(t)
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"Phase":"active"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, journalFile)); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	if _, err := Load(dir); err == nil || errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrUntrusted) {
		t.Fatalf("Load through a link = %v", err)
	}
}
