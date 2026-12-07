package runtimefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/testcore"
)

// envOf builds an Env whose environment is a map, so a Linux XDG layout can be
// described from a test running on macOS.
func envOf(goos string, vars map[string]string) Env {
	return Env{
		GOOS:    goos,
		Getenv:  func(k string) string { return vars[k] },
		Stat:    os.Stat,
		OwnerOK: func(string, os.FileInfo) bool { return true },
	}
}

// unixLayout skips a test of the darwin or XDG layout on Windows: Resolve joins
// with this OS's separator, and those layouts are only ever resolved on their
// own OS. Windows' own layout is TestResolveWindows*.
func unixLayout(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("windows: a unix layout is joined with '\\' here and never resolved on this OS")
	}
}

func TestResolveDarwin(t *testing.T) {
	unixLayout(t)
	r, err := Resolve(envOf("darwin", map[string]string{"HOME": "/Users/x"}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	want := "/Users/x/Library/Application Support/Noctis"
	if r.Data != want {
		t.Errorf("data = %q, want %q", r.Data, want)
	}
	if r.State != filepath.Join(want, "state") || r.Run != filepath.Join(want, "run") {
		t.Errorf("state/run under the wrong root: %+v", r)
	}
	if r.RunFellBack {
		t.Error("darwin has no runtime-dir fallback to report")
	}
}

func TestResolveDarwinNoHome(t *testing.T) {
	if _, err := Resolve(envOf("darwin", nil)); err == nil {
		t.Fatal("want an error without HOME")
	}
}

func TestResolveWindows(t *testing.T) {
	r, err := Resolve(envOf("windows", map[string]string{"LOCALAPPDATA": `C:\Users\x\AppData\Local`}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !strings.HasSuffix(r.Data, "Noctis") {
		t.Errorf("data = %q", r.Data)
	}
}

// A service account can run without LOCALAPPDATA; USERPROFILE rebuilds the same
// location rather than failing the start.
func TestResolveWindowsFromUserProfile(t *testing.T) {
	r, err := Resolve(envOf("windows", map[string]string{"USERPROFILE": `C:\Users\x`}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !strings.Contains(r.Data, "AppData") {
		t.Errorf("data = %q, want it under AppData", r.Data)
	}
}

func TestResolveWindowsNoProfile(t *testing.T) {
	if _, err := Resolve(envOf("windows", nil)); err == nil {
		t.Fatal("want an error with neither LOCALAPPDATA nor USERPROFILE")
	}
}

func TestResolveLinuxDefaults(t *testing.T) {
	unixLayout(t)
	r, err := Resolve(envOf("linux", map[string]string{"HOME": "/home/x"}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Data != "/home/x/.local/share/noctis" {
		t.Errorf("data = %q", r.Data)
	}
	if r.State != "/home/x/.local/state/noctis" {
		t.Errorf("state = %q", r.State)
	}
	// No XDG_RUNTIME_DIR: the registry lands under state and says so.
	if r.Run != "/home/x/.local/state/noctis/run" || !r.RunFellBack {
		t.Errorf("run = %q fellBack=%v", r.Run, r.RunFellBack)
	}
}

func TestResolveLinuxExplicitXDG(t *testing.T) {
	unixLayout(t)
	r, err := Resolve(envOf("linux", map[string]string{
		"XDG_DATA_HOME":  "/d",
		"XDG_STATE_HOME": "/s",
	}))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Data != "/d/noctis" || r.State != "/s/noctis" {
		t.Errorf("roots = %+v", r)
	}
}

func TestResolveLinuxMissingHome(t *testing.T) {
	if _, err := Resolve(envOf("linux", nil)); err == nil {
		t.Fatal("want an error with no HOME and no XDG_DATA_HOME")
	}
	// Data resolves, state does not.
	if _, err := Resolve(envOf("linux", map[string]string{"XDG_DATA_HOME": "/d"})); err == nil {
		t.Fatal("want an error with no HOME and no XDG_STATE_HOME")
	}
}

func TestResolveLinuxRuntimeDir(t *testing.T) {
	unixLayout(t)
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	env := envOf("linux", map[string]string{
		"XDG_DATA_HOME":   "/d",
		"XDG_STATE_HOME":  "/s",
		"XDG_RUNTIME_DIR": run,
	})
	r, err := Resolve(env)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Run != filepath.Join(run, "noctis") || r.RunFellBack {
		t.Errorf("run = %q fellBack=%v", r.Run, r.RunFellBack)
	}
}

// Every way XDG_RUNTIME_DIR can be unusable ends at the same fallback, and the
// fallback is reported rather than silently taken.
func TestResolveLinuxRuntimeDirRejected(t *testing.T) {
	unixLayout(t)
	dir := t.TempDir()
	loose := filepath.Join(dir, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(dir, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		value   string
		ownerOK bool
	}{
		{"relative", "relative/path", true},
		{"missing", filepath.Join(dir, "nope"), true},
		{"not a directory", file, true},
		{"group readable", loose, true},
		{"owned by someone else", private, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := envOf("linux", map[string]string{
				"XDG_DATA_HOME":   "/d",
				"XDG_STATE_HOME":  "/s",
				"XDG_RUNTIME_DIR": tc.value,
			})
			env.OwnerOK = func(string, os.FileInfo) bool { return tc.ownerOK }
			r, err := Resolve(env)
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if r.Run != "/s/noctis/run" || !r.RunFellBack {
				t.Errorf("run = %q fellBack=%v, want the state fallback", r.Run, r.RunFellBack)
			}
		})
	}
}

func TestOpenCreatesRootsPrivate(t *testing.T) {
	home := t.TempDir()
	d, err := Open(envOf("darwin", map[string]string{"HOME": home}))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, dir := range []string{d.Data, d.State, d.Run} {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != DirPerm {
			t.Errorf("%s is %v, want %v", dir, fi.Mode().Perm(), DirPerm)
		}
	}
	if got := d.DataPath("store.json"); got != filepath.Join(d.Data, "store.json") {
		t.Errorf("DataPath = %q", got)
	}
	if got := d.StatePath("journal", "a.json"); got != filepath.Join(d.State, "journal", "a.json") {
		t.Errorf("StatePath = %q", got)
	}
	if got := d.RunPath("sessions"); got != filepath.Join(d.Run, "sessions") {
		t.Errorf("RunPath = %q", got)
	}
}

func TestOpenPropagatesResolveError(t *testing.T) {
	if _, err := Open(envOf("darwin", nil)); err == nil {
		t.Fatal("want the resolve error")
	}
}

func TestOpenRefusesUncreatableRoot(t *testing.T) {
	// HOME is a regular file: MkdirAll cannot make the tree under it.
	file := filepath.Join(t.TempDir(), "home")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(envOf("darwin", map[string]string{"HOME": file})); err == nil {
		t.Fatal("want an error when the root cannot be created")
	}
}

func TestEnsureDirTightensMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(dir); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != DirPerm {
		t.Errorf("mode = %v, want %v", fi.Mode().Perm(), DirPerm)
	}
}

func TestEnsureDirRefusesSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err := EnsureDir(link)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err = %v, want a symlink refusal", err)
	}
}

func TestEnsureDirRefusesFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(file); err == nil {
		t.Fatal("want an error for a plain file")
	}
}

func TestEnsureDirMkdirError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(filepath.Join(file, "under")); err == nil {
		t.Fatal("want an error creating under a file")
	}
}

func TestWriteAtomicRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	if err := WriteAtomic(path, []byte(`{"a":1}`), FilePerm); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":1}` {
		t.Errorf("contents = %q", got)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != FilePerm {
		t.Errorf("mode = %v, want %v", fi.Mode().Perm(), FilePerm)
	}
	// Windows has no mode: an owner-only file gets a protected DACL instead,
	// or it would take whatever its folder hands down.
	if p := testcore.OwnerOnly(path); p != "" {
		t.Errorf("owner-only write: %s", p)
	}
	// A replacement leaves no temp files behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte(`{"a":2}`), FilePerm); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	after, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(entries) {
		t.Errorf("directory grew from %d to %d entries", len(entries), len(after))
	}
}

func TestWriteAtomicNoDirectory(t *testing.T) {
	err := WriteAtomic(filepath.Join(t.TempDir(), "missing", "f"), nil, FilePerm)
	if err == nil {
		t.Fatal("want an error when the directory does not exist")
	}
}

func TestReadLimited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Exactly at the cap reads clean.
	got, err := ReadLimited(path, 5)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "12345" {
		t.Errorf("got %q", got)
	}
	// One byte over trips, and says so with a typed error.
	if _, err := ReadLimited(path, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if _, err := ReadLimited(filepath.Join(t.TempDir(), "nope"), 5); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

// A directory reads as a file on some platforms and errors on others; either
// way ReadLimited must not panic or return contents.
func TestReadLimitedDirectory(t *testing.T) {
	if data, err := ReadLimited(t.TempDir(), 16); err == nil && len(data) != 0 {
		t.Fatalf("got %d bytes from a directory", len(data))
	}
}

func TestSafeName(t *testing.T) {
	ok := []string{"a", "session-1", "3fa9c1.json", "..hidden"}
	bad := []string{"", ".", "..", "a/b", `a\b`, "a\x00b"}
	for _, s := range ok {
		if !SafeName(s) {
			t.Errorf("SafeName(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if SafeName(s) {
			t.Errorf("SafeName(%q) = true, want false", s)
		}
	}
}

// fakeInfo is a FileInfo the platform owner check cannot recognise.
type fakeInfo struct{}

func (fakeInfo) Name() string       { return "fake" }
func (fakeInfo) Size() int64        { return 0 }
func (fakeInfo) Mode() os.FileMode  { return os.ModeDir | 0o700 }
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (fakeInfo) IsDir() bool        { return true }
func (fakeInfo) Sys() any           { return nil }

// An unfamiliar FileInfo has no uid to compare; refusing it would break more
// than it protects, so it passes.
func TestOwnedByCurrentUserUnknownInfo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows checks the path via its security descriptor")
	}
	if !ownedByCurrentUser("", fakeInfo{}) {
		t.Error("an unrecognised FileInfo must not be treated as foreign")
	}
}

func TestOwnedByCurrentUserRealDir(t *testing.T) {
	dir := t.TempDir()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ownedByCurrentUser(dir, fi) {
		t.Error("a directory we just created reads as another user's")
	}
}

func TestOSEnv(t *testing.T) {
	env := OSEnv()
	if env.GOOS != runtime.GOOS {
		t.Errorf("GOOS = %q", env.GOOS)
	}
	if env.Getenv == nil || env.Stat == nil || env.OwnerOK == nil {
		t.Fatal("OSEnv left a hook nil")
	}
	t.Setenv("NOCTIS_TEST_VAR", "v")
	if env.Getenv("NOCTIS_TEST_VAR") != "v" {
		t.Error("Getenv is not reading the process environment")
	}
	if _, err := env.Stat(t.TempDir()); err != nil {
		t.Errorf("Stat: %v", err)
	}
}

// syncDir is best-effort: a path that cannot be opened must not fail the write.
func TestSyncDirMissing(t *testing.T) { syncDir(filepath.Join(t.TempDir(), "nope")) }

// An absent directory lists as nothing; a file where the directory should be is
// an error on every OS, though Windows reports it as a path not found.
func TestReadDirIfExists(t *testing.T) {
	root := t.TempDir()
	if e, err := ReadDirIfExists(filepath.Join(root, "absent")); e != nil || err != nil {
		t.Fatalf("absent: %v %v", e, err)
	}
	if e, err := ReadDirIfExists(filepath.Join(root, "no", "parent")); e != nil || err != nil {
		t.Fatalf("absent parent: %v %v", e, err)
	}
	file := filepath.Join(root, "f")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDirIfExists(file); err == nil {
		t.Fatal("a file listed as an empty directory")
	}
	if e, err := ReadDirIfExists(root); err != nil || len(e) != 1 || e[0].Name() != "f" {
		t.Fatalf("dir: %v %v", e, err)
	}
}
