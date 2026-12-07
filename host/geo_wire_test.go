package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// walkProto reads only the length-delimited fields of a geo database entry,
// so every other wire type has to be stepped over by its own length, and a
// record cut short anywhere is an error rather than a read past the end.
func TestWalkProtoWireTypes(t *testing.T) {
	var seen []int
	collect := func(n int, _ []byte) error { seen = append(seen, n); return nil }

	// varint (field 1), fixed64 (field 2), fixed32 (field 3), then bytes (field 4).
	b := []byte{1<<3 | 0, 0x96, 0x01}
	b = append(b, 2<<3|1, 0, 0, 0, 0, 0, 0, 0, 0)
	b = append(b, 3<<3|5, 0, 0, 0, 0)
	b = appendProtoField(b, 4, []byte("cn"))
	if err := walkProto(b, collect); err != nil || len(seen) != 1 || seen[0] != 4 {
		t.Fatalf("walk = %v, seen %v", err, seen)
	}

	for name, bad := range map[string][]byte{
		"key cut short":     {0x80},
		"varint cut short":  {1 << 3, 0x80},
		"fixed64 past end":  {2<<3 | 1, 0},
		"length past end":   {4<<3 | 2, 5, 'x'},
		"length cut short":  {4<<3 | 2},
		"unknown wire type": {1<<3 | 3},
	} {
		if err := walkProto(bad, collect); !errors.Is(err, errGeoTruncated) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	// errStopWalk ends the walk cleanly; any other error comes back.
	two := appendProtoField(appendProtoField(nil, 1, []byte("a")), 1, []byte("b"))
	calls := 0
	if err := walkProto(two, func(int, []byte) error { calls++; return errStopWalk }); err != nil || calls != 1 {
		t.Errorf("stop: err %v after %d calls", err, calls)
	}
	boom := errors.New("boom")
	if err := walkProto(two, func(int, []byte) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("fn error = %v", err)
	}
	if got := geoEntryCode(appendProtoField(nil, 1, []byte("CN"))); got != "cn" {
		t.Errorf("geoEntryCode = %q", got)
	}
	if sortedKeys(nil) != nil {
		t.Error("sortedKeys of nothing is not nil")
	}
}

// syncFile mirrors one database: a missing source takes the copy away, an
// up-to-date copy is left alone, and anything else is copied over.
func TestSyncFileMirrors(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "geoip.dat"), filepath.Join(dir, "copy.dat")

	// Neither exists: nothing to do, nothing to fail on.
	if err := syncFile(from, to); err != nil {
		t.Fatalf("both missing: %v", err)
	}
	if err := os.WriteFile(from, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(from, to); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if data, _ := os.ReadFile(to); string(data) != "v1" {
		t.Fatalf("copy holds %q", data)
	}
	// Same size and not older: left alone, even when the bytes differ.
	if err := os.WriteFile(to, []byte("xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(to, future, future); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(from, to); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(to); string(data) != "xx" {
		t.Errorf("an up-to-date copy was rewritten: %q", data)
	}
	// The source gone: so is the copy.
	if err := os.Remove(from); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy outlived its source: %v", err)
	}
	// A source that cannot be read is an error, not a silent skip.
	if err := syncFile(filepath.Join(dir, "x\x00"), to); err == nil {
		t.Error("an unreadable source was accepted")
	}
	// A copy whose stale path is a directory cannot be removed: the error says so.
	stuck := filepath.Join(dir, "stuck")
	if err := os.MkdirAll(filepath.Join(stuck, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(from, stuck); err == nil {
		t.Error("a copy that could not be removed was reported gone")
	}
}

// The readers of a database refuse one that is missing or cut short, and the
// merge leaves nothing half-written behind when it cannot finish.
func TestGeoReadersRefuseBrokenDatabases(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.dat")
	if _, err := readGeoCodes(missing); err == nil {
		t.Error("a missing database read")
	}
	if cachedGeoCodes(missing) != nil {
		t.Error("a missing database has codes")
	}
	broken := filepath.Join(dir, "broken.dat")
	if err := os.WriteFile(broken, []byte{1<<3 | 2, 9}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readGeoCodes(broken); !errors.Is(err, errGeoTruncated) {
		t.Errorf("a truncated database read: %v", err)
	}
	if cachedGeoCodes(broken) != nil {
		t.Error("a truncated database has codes")
	}

	good := filepath.Join(dir, "good.dat")
	if err := os.WriteFile(good, appendProtoField(nil, 1, appendProtoField(nil, 1, []byte("ru"))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeGeo(missing, good, filepath.Join(dir, "out.dat")); err == nil {
		t.Error("a merge without the profile's database succeeded")
	}
	if err := mergeGeo(broken, good, filepath.Join(dir, "out.dat")); !errors.Is(err, errGeoTruncated) {
		t.Errorf("a merge of a truncated database: %v", err)
	}
	if err := mergeGeo(good, good, filepath.Join(dir, "nope", "out.dat")); err == nil {
		t.Error("a merge into a missing directory succeeded")
	}
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := mergeGeo(good, good, target); err == nil {
		t.Error("a merge renamed over a directory")
	}
	if _, err := os.Stat(target + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file was left behind: %v", err)
	}
}

// copyFile never leaves a half-written database at the destination.
func TestCopyFileFailures(t *testing.T) {
	dir := t.TempDir()
	if err := copyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "to")); err == nil {
		t.Error("a missing source copied")
	}
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The destination directory does not exist: the temp file cannot be made.
	if err := copyFile(src, filepath.Join(dir, "nope", "to")); err == nil {
		t.Error("a copy into a missing directory succeeded")
	}
	// The destination is a directory: the rename fails and the temp file goes.
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, target); err == nil {
		t.Error("a rename over a directory succeeded")
	}
	if _, err := os.Stat(target + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file was left behind: %v", err)
	}
	// A source that is a directory fails while streaming, and cleans up too.
	if err := copyFile(dir, filepath.Join(dir, "fromdir")); err == nil {
		t.Error("a directory copied as a file")
	}
	if _, err := os.Stat(filepath.Join(dir, "fromdir.new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file was left behind: %v", err)
	}
}
