package tun

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/privileged"
	"noctis/internal/runtimefs"
)

func rec(phase Step) Record {
	return Record{
		Session: "sess-1", OwnerUID: 501, Phase: phase, PFToken: "tok", Interface: "utun7",
		Upstream:    privileged.Upstream{Port: 1080, User: "uuuuuuuuuuuuuuuu", Pass: "pppppppppppppppp"},
		Gateway:     privileged.Upstream{Port: 1081, User: "gggggggggggggggg", Pass: "qqqqqqqqqqqqqqqq"},
		GatewayPort: 1081, Gen: 1,
	}
}

func open(t *testing.T) (*Journal, string) {
	t.Helper()
	dir := t.TempDir()
	j, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

func TestJournalTransitions(t *testing.T) {
	j, _ := open(t)
	for _, p := range []Step{Preparing, FilterUp, CaptureUp, Active, Blocked, CaptureUp, Active, Stopping, CaptureDown, FilterDown, Done, Preparing} {
		if err := j.Advance(rec(p)); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	path := []Step{Preparing, FilterUp, CaptureUp, Active, Blocked}
	for _, from := range path {
		j, _ := open(t)
		for _, p := range path {
			_ = j.Advance(rec(p))
			if p == from {
				break
			}
		}
		if err := j.Advance(rec(Stopping)); err != nil {
			t.Fatalf("%s->stopping: %v", from, err)
		}
	}
}

func TestJournalRefusesIllegal(t *testing.T) {
	j, dir := open(t)
	if err := j.Advance(rec(Active)); err == nil {
		t.Fatal("first record other than preparing accepted")
	}
	if r, _ := Load(dir); r != nil {
		t.Fatal("refused record was written")
	}
	_ = j.Advance(rec(Preparing))
	if err := j.Advance(rec(Active)); err == nil {
		t.Fatal("preparing->active accepted")
	}
	r, _ := Load(dir)
	if r.Phase != Preparing {
		t.Fatalf("phase moved to %s", r.Phase)
	}
	_ = j.Advance(rec(Stopping))
	if err := j.Advance(rec(Done)); err == nil {
		t.Fatal("stopping->done accepted")
	}
	if err := j.Advance(rec("bogus")); err == nil {
		t.Fatal("unknown phase accepted")
	}
}

func TestJournalRepeatWithUpdate(t *testing.T) {
	j, dir := open(t)
	for _, p := range []Step{Preparing, FilterUp, CaptureUp, Active, Blocked} {
		_ = j.Advance(rec(p))
	}
	b := rec(Blocked)
	b.Gen = 9
	if err := j.Advance(b); err != nil {
		t.Fatal(err)
	}
	c := rec(CaptureUp)
	c.Interface = "utun9"
	if err := j.Advance(c); err != nil {
		t.Fatal(err)
	}
	if err := j.Advance(c); err != nil {
		t.Fatal(err)
	}
	r, _ := Load(dir)
	if r.Interface != "utun9" || r.Phase != CaptureUp {
		t.Fatalf("got %+v", r)
	}
}

func TestJournalSurvivesReopen(t *testing.T) {
	j, dir := open(t)
	_ = j.Advance(rec(Preparing))
	_ = j.Advance(rec(FilterUp))
	j2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j2.Advance(rec(Preparing)); err == nil {
		t.Fatal("reopened journal forgot its phase")
	}
	if err := j2.Advance(rec(CaptureUp)); err != nil {
		t.Fatal(err)
	}
	r, err := Load(dir)
	if err != nil || r == nil || r.Upstream.Pass != "pppppppppppppppp" || r.Gateway.Port != 1081 {
		t.Fatalf("got %+v %v", r, err)
	}
	// Windows keeps no POSIX mode: the record is guarded by the state
	// directory's descriptor and judged on every read (journal_windows_test.go).
	fi, _ := os.Stat(filepath.Join(dir, journalFile))
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

// failNthSync makes the fail-th fsync of the journal fail. fail counts in the
// unix sequence, where every journal write is the temp file's fsync and then
// the directory's. Where the rename itself is durable (Windows: a write-through
// move, no directory fsync) an odd fail is the same write's file fsync, and an
// even one names a sync that platform never makes.
func failNthSync(t *testing.T, fail int) {
	t.Helper()
	if !journalDirSync {
		if fail%2 == 0 {
			t.Skipf("sync %d is a directory fsync, which this platform does not make: the rename is write-through (TestJournalWriteThroughDoesNotSyncDirectory)", fail)
		}
		fail = (fail + 1) / 2
	}
	n := 0
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(f *os.File) error {
		n++
		if n == fail {
			return errors.New("sync failed")
		}
		return old(f)
	}
}

func TestJournalFileFsyncFailureKeepsPrevious(t *testing.T) {
	j, dir := open(t)
	_ = j.Advance(rec(Preparing))
	failNthSync(t, 1)
	err := j.Advance(rec(FilterUp))
	if err == nil || errors.Is(err, ErrNotDurable) {
		t.Fatalf("got %v", err)
	}
	if r, _ := Load(dir); r.Phase != Preparing {
		t.Fatalf("on-disk phase %s", r.Phase)
	}
	// In memory the journal did not move either.
	if err := j.Advance(rec(FilterUp)); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestJournalDirFsyncFailureNeverRewinds(t *testing.T) {
	if !journalDirSync {
		t.Skip("this platform persists the rename in the move itself")
	}
	j, dir := open(t)
	_ = j.Advance(rec(Preparing))
	failNthSync(t, 2)
	err := j.Advance(rec(FilterUp))
	if !errors.Is(err, ErrNotDurable) {
		t.Fatalf("got %v", err)
	}
	if r, _ := Load(dir); r.Phase != FilterUp {
		t.Fatalf("on-disk phase %s, want the new one", r.Phase)
	}
	// Memory agrees with the disk: the next step is judged from filter-up.
	if err := j.Advance(rec(Preparing)); err == nil {
		t.Fatal("journal rewound in memory")
	}
	if err := j.Advance(rec(CaptureUp)); err != nil {
		t.Fatal(err)
	}
}

func TestFirstRecordDirSyncFailureStaysOnDisk(t *testing.T) {
	if !journalDirSync {
		t.Skip("this platform persists the rename in the move itself")
	}
	j, dir := open(t)
	failNthSync(t, 2)
	if err := j.Advance(rec(Preparing)); !errors.Is(err, ErrNotDurable) {
		t.Fatalf("got %v", err)
	}
	if r, _ := Load(dir); r == nil || r.Phase != Preparing {
		t.Fatalf("record missing: %+v", r)
	}
}

func TestSyncDirOpenFailure(t *testing.T) {
	if !journalDirSync {
		t.Skip("this platform persists the rename in the move itself")
	}
	if err := syncDir(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("syncDir of a missing dir succeeded")
	}
}

func TestQuarantine(t *testing.T) {
	dir := t.TempDir()
	if p, err := Quarantine(dir); p != "" || err != nil {
		t.Fatalf("no file: %q %v", p, err)
	}
	path := filepath.Join(dir, journalFile)
	_ = os.WriteFile(path, []byte("{not json"), 0o600)
	if _, err := Open(dir); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Open: %v", err)
	}
	moved, err := Quarantine(dir)
	if err != nil || moved == "" || !strings.HasPrefix(filepath.Base(moved), journalFile+".corrupt-") {
		t.Fatalf("got %q %v", moved, err)
	}
	if b, err := os.ReadFile(moved); err != nil || string(b) != "{not json" {
		t.Fatalf("quarantined file: %q %v", b, err)
	}
	if fi, _ := os.Stat(moved); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	j, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Advance(rec(Preparing)); err != nil {
		t.Fatal(err)
	}
	if !journalDirSync {
		return // the move is write-through: there is no directory sync to fail
	}
	// A failing directory sync is reported, with the path still returned.
	_ = os.WriteFile(path+"x", nil, 0o600)
	_ = os.Remove(path + "x")
	if _, err := Quarantine(filepath.Join(path, "sub")); err == nil {
		t.Fatal("rename under a file succeeded")
	}
	failNthSync(t, 1)
	if p, err := Quarantine(dir); p == "" || err == nil {
		t.Fatalf("dir sync failure: %q %v", p, err)
	}
}

func TestOversizeRecordIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, journalFile), make([]byte, maxSize+1), 0o600)
	_, err := Load(dir)
	if !errors.Is(err, ErrCorrupt) || !errors.Is(err, runtimefs.ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
}

func TestLoadAbsentCorruptAndClear(t *testing.T) {
	j, dir := open(t)
	if r, err := Load(dir); r != nil || err != nil {
		t.Fatalf("empty: %v %v", r, err)
	}
	_ = j.Advance(rec(Preparing))
	if err := j.Clear(); err != nil {
		t.Fatal(err)
	}
	if r, _ := Load(dir); r != nil {
		t.Fatal("clear left a record")
	}
	if err := j.Clear(); err != nil {
		t.Fatalf("clearing twice: %v", err)
	}
	if err := j.Advance(rec(Active)); err == nil {
		t.Fatal("cleared journal accepted a non-preparing first record")
	}
	path := filepath.Join(dir, journalFile)
	for _, body := range []string{"{not json", `{"Phase":"warp"}`, `{"Phase":""}`} {
		_ = os.WriteFile(path, []byte(body), 0o600)
		if r, err := Load(dir); err == nil || r != nil {
			t.Fatalf("%q: %v %v", body, r, err)
		}
		if _, err := Open(dir); err == nil {
			t.Fatalf("Open accepted %q", body)
		}
	}
}

func TestOpenAndWriteErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	_ = os.WriteFile(file, nil, 0o600)
	if _, err := Open(filepath.Join(file, "sub")); err == nil {
		t.Fatal("Open under a file succeeded")
	}
	// Unreadable record: a directory where the file should be.
	d2 := t.TempDir()
	_ = os.Mkdir(filepath.Join(d2, journalFile), 0o700)
	if _, err := Open(d2); err == nil {
		t.Fatal("Open on unreadable record succeeded")
	}
	if _, err := Load(d2); err == nil {
		t.Fatal("Load on unreadable record succeeded")
	}
	// State dir vanished after Open: the write cannot create its temp file.
	j, d3 := open(t)
	_ = os.RemoveAll(d3)
	if err := j.Advance(rec(Preparing)); err == nil {
		t.Fatal("write into a missing dir succeeded")
	}
	// Rename fails: target is a non-empty directory.
	j, d4 := open(t)
	p := filepath.Join(d4, journalFile)
	_ = os.MkdirAll(filepath.Join(p, "x"), 0o700)
	if err := j.Advance(rec(Preparing)); err == nil {
		t.Fatal("rename onto a directory succeeded")
	}
	if left, _ := filepath.Glob(filepath.Join(d4, "*.tmp*")); len(left) != 0 {
		t.Fatalf("temp left: %v", left)
	}
	// Clear fails when the path is a non-empty directory.
	if err := j.Clear(); err == nil {
		t.Fatal("Clear of a directory succeeded")
	}
}

func TestJournalRefusesDNSForAnotherOS(t *testing.T) {
	dir := t.TempDir()
	dns := `{"Backend":"resolved","Link":"noctis0","Address":"172.19.0.2"}`
	if runtime.GOOS == "linux" {
		dns = `{"Key":"State:/Network/Service/NoctisTun/DNS","Address":"172.19.0.2"}`
	}
	data := []byte(`{"Phase":"active","DNS":` + dns + `}`)
	if err := os.WriteFile(filepath.Join(dir, journalFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrUntrusted) {
		t.Fatalf("foreign override must block recovery without quarantining its record: %v", err)
	}
}

func TestJournalReadsLegacyDNS(t *testing.T) {
	useOverrideOS(t, "darwin")
	dir := t.TempDir()
	data := []byte(`{"Phase":"active","DNS":{"Key":"State:/Network/Service/NoctisTun/DNS","Address":"172.19.0.2"}}`)
	if err := os.WriteFile(filepath.Join(dir, journalFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(dir)
	if err != nil || r == nil || r.DNS == nil || *r.DNS != WantedDNSOverride() {
		t.Fatalf("load legacy DNS: %v, %v", r, err)
	}
	if err := checkOverride(*r.DNS); err != nil {
		t.Fatal(err)
	}
}

// Advance refuses a record Load could not read back, and the last readable one stays.
func TestJournalRejectsAnOversizeRecord(t *testing.T) {
	j, dir := open(t)
	r := rec(Preparing)
	if err := j.Advance(r); err != nil {
		t.Fatal(err)
	}
	// Advance is the unit under test, so the record skips checkOverride.
	r.DNS = &DNSOverride{Backend: DNSBackendResolved, Address: DNSOverrideAddress, Link: strings.Repeat("x", int(maxSize))}
	if err := j.Advance(r); !errors.Is(err, runtimefs.ErrTooLarge) {
		t.Fatalf("advance: %v, want ErrTooLarge", err)
	}
	got, err := Load(dir)
	if err != nil || got == nil || got.DNS != nil || got.Phase != Preparing {
		t.Fatalf("prior record: %+v, %v", got, err)
	}
}

func TestJournalWriteThroughDoesNotSyncDirectory(t *testing.T) {
	j, dir := open(t)
	oldSync, oldReplace, oldDirSync := syncFile, journalRename, journalDirSync
	t.Cleanup(func() { syncFile, journalRename, journalDirSync = oldSync, oldReplace, oldDirSync })
	journalDirSync = false
	var calls []string
	syncFile = func(f *os.File) error {
		if filepath.Dir(f.Name()) != dir {
			return errors.New("unexpected directory sync")
		}
		calls = append(calls, "sync")
		return oldSync(f)
	}
	journalRename = func(from, to string) error {
		calls = append(calls, "rename")
		return oldReplace(from, to)
	}
	if err := j.Advance(rec(Preparing)); err != nil {
		t.Fatal(err)
	}
	if _, err := Quarantine(dir); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, " ") != "sync rename rename" {
		t.Fatalf("journal operations %v", calls)
	}
}
