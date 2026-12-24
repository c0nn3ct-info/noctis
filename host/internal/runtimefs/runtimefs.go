// Package runtimefs resolves the three directory roots noctis keeps state in
// and owns every write into them.
//
// Three kinds of data, three roots, per OS convention (plan §3.3):
//
//	data   the store, cores, geo assets   — must survive forever
//	state  transaction journals, logs      — must survive logout and reboot
//	run    the live-session registry       — may vanish on reboot
//
// The split is not cosmetic. A transaction journal in the runtime root would be
// swept between the mutation and the next start, and recovery would have
// nothing to read. os.TempDir() is not a root for any of them: under a browser
// sandbox it is somewhere else entirely, and on Linux it is cleaned.
//
// Every path this package hands out is created 0700 and verified: a symlink or
// a directory owned by somebody else is an error, not a path to write into.
package runtimefs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Directory and file permissions. Private throughout: the store holds server
// credentials, the journal holds what we changed in the OS, and the registry
// says which ports a session is listening on.
const (
	DirPerm  os.FileMode = 0o700
	FilePerm os.FileMode = 0o600
)

// Roots are the resolved directory roots for one user on this machine.
type Roots struct {
	Data  string
	State string
	Run   string
	// RunFellBack records that XDG_RUNTIME_DIR was unset or unusable and Run
	// points at the state root instead. Diagnostics say so rather than
	// pretending the runtime root is where the spec puts it.
	RunFellBack bool
}

// Env is the environment Resolve reads. Injected so the tests can describe a
// Linux XDG layout while running on macOS, and so a missing HOME is a testable
// error instead of a machine-specific one.
type Env struct {
	GOOS   string
	Getenv func(string) string
	// Stat and OwnerOK gate the XDG runtime directory. Split out because the
	// ownership rule is platform-specific and untestable through the real
	// filesystem without being root.
	Stat    func(string) (os.FileInfo, error)
	OwnerOK func(string, os.FileInfo) bool
}

// OSEnv is the real environment.
func OSEnv() Env {
	return Env{
		GOOS:    runtime.GOOS,
		Getenv:  os.Getenv,
		Stat:    os.Stat,
		OwnerOK: ownedByCurrentUser,
	}
}

// Resolve computes the three roots without creating them.
func Resolve(env Env) (Roots, error) {
	switch env.GOOS {
	case "darwin":
		home := env.Getenv("HOME")
		if home == "" {
			return Roots{}, errors.New("HOME is not set")
		}
		base := filepath.Join(home, "Library", "Application Support", "Noctis")
		return Roots{Data: base, State: filepath.Join(base, "state"), Run: filepath.Join(base, "run")}, nil
	case "windows":
		base := env.Getenv("LOCALAPPDATA")
		if base == "" {
			// A service account can run without LOCALAPPDATA set. USERPROFILE
			// reconstructs the same location rather than failing the start.
			if profile := env.Getenv("USERPROFILE"); profile != "" {
				base = filepath.Join(profile, "AppData", "Local")
			}
		}
		if base == "" {
			return Roots{}, errors.New("LOCALAPPDATA is not set")
		}
		base = filepath.Join(base, "Noctis")
		return Roots{Data: base, State: filepath.Join(base, "state"), Run: filepath.Join(base, "run")}, nil
	default:
		return resolveXDG(env)
	}
}

func resolveXDG(env Env) (Roots, error) {
	home := env.Getenv("HOME")
	xdgData := env.Getenv("XDG_DATA_HOME")
	if xdgData == "" {
		if home == "" {
			return Roots{}, errors.New("neither XDG_DATA_HOME nor HOME is set")
		}
		xdgData = filepath.Join(home, ".local", "share")
	}
	xdgState := env.Getenv("XDG_STATE_HOME")
	if xdgState == "" {
		if home == "" {
			return Roots{}, errors.New("neither XDG_STATE_HOME nor HOME is set")
		}
		xdgState = filepath.Join(home, ".local", "state")
	}
	r := Roots{
		Data:  filepath.Join(xdgData, "noctis"),
		State: filepath.Join(xdgState, "noctis"),
	}
	// XDG_RUNTIME_DIR is the right home for the live registry — it is cleared
	// on logout, which is exactly the lifetime of a session record. But the
	// spec's guarantees only hold if the directory is really ours and really
	// private; a shared or foreign-owned one falls back to state, where the
	// records are stale-swept by liveness instead of by the OS.
	if run := env.Getenv("XDG_RUNTIME_DIR"); run != "" && runtimeDirUsable(env, run) {
		r.Run = filepath.Join(run, "noctis")
		return r, nil
	}
	r.Run = filepath.Join(r.State, "run")
	r.RunFellBack = true
	return r, nil
}

func runtimeDirUsable(env Env, dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	fi, err := env.Stat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	if fi.Mode().Perm() != 0o700 {
		return false
	}
	return env.OwnerOK(dir, fi)
}

// Dirs is the resolved layout, with the roots created and checked.
type Dirs struct{ Roots }

// Open resolves the roots and creates them. Every level is created 0700 and
// then verified: a pre-existing symlink or a directory somebody else owns is
// refused rather than written through.
func Open(env Env) (*Dirs, error) {
	roots, err := Resolve(env)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{roots.Data, roots.State, roots.Run} {
		if err := EnsureDir(dir); err != nil {
			return nil, err
		}
	}
	return &Dirs{Roots: roots}, nil
}

// DataPath, StatePath and RunPath join onto the matching root. They do not
// create anything; use EnsureDir on the parent first.
func (d *Dirs) DataPath(parts ...string) string  { return join(d.Data, parts) }
func (d *Dirs) StatePath(parts ...string) string { return join(d.State, parts) }
func (d *Dirs) RunPath(parts ...string) string   { return join(d.Run, parts) }

func join(root string, parts []string) string {
	return filepath.Join(append([]string{root}, parts...)...)
}

// Seams. Each one guards a failure that is reachable in production and not on
// demand: a directory that vanishes between mkdir and stat, a filesystem that
// refuses chmod, a full disk during a journal write.
var (
	lstat      = os.Lstat
	chmod      = os.Chmod
	ownerCheck = ownedByCurrentUser
)

// EnsureDir creates dir (and its parents) 0700 and verifies the result is a
// real directory we own, not a symlink pointing somewhere else. Existing
// directories keep their contents; only the mode is tightened.
func EnsureDir(dir string) error {
	// Windows: each level is created owned by the token's user, so an
	// elevated run leaves the user's directories to the user.
	if err := makeDirs(dir); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	fi, err := lstat(dir)
	if err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing %s: it is a symlink", dir)
	}
	if !fi.IsDir() {
		return fmt.Errorf("refusing %s: not a directory", dir)
	}
	if !ownerCheck(dir, fi) {
		return fmt.Errorf("refusing %s: owned by another user", dir)
	}
	// MkdirAll leaves an existing directory's mode alone, and an inherited
	// 0755 would publish the store to every account on the box.
	if runtime.GOOS != "windows" && fi.Mode().Perm() != DirPerm {
		if err := chmod(dir, DirPerm); err != nil {
			return fmt.Errorf("tighten %s: %w", dir, err)
		}
	}
	return nil
}

// WriteAtomic replaces path with data, or leaves the previous contents intact.
//
// The write lands in a uniquely named temp file in the same directory (a rename
// across filesystems is not atomic), is flushed to disk before the rename, and
// the rename is persisted with a directory sync or a Windows write-through
// move. Without the fsync a crash can leave
// a renamed-but-empty file, which is the one outcome a journal must never have.
func WriteAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	// Owner-only on Windows too, where the mode alone guards nothing: the
	// temp file is created with its private descriptor already on.
	private := perm&0o077 == 0
	tmp, err := createTemp(dir, "."+filepath.Base(path)+".tmp*", private)
	if err != nil {
		return fmt.Errorf("temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := replaceFile(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if runtime.GOOS != "windows" {
		syncDir(dir)
	}
	return nil
}

// tempFile is the slice of *os.File WriteAtomic uses, named so the tests can
// fail any one step of the write without a filesystem that cooperates.
type tempFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

var (
	createTemp  = createTempFile
	replaceFile = ReplaceFile
)

// syncDir persists the rename itself. Best-effort: not every platform and
// filesystem lets a directory be opened for sync, and on those the rename
// durability is the filesystem's own business.
func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_ = f.Sync()
}

// ErrTooLarge is returned by ReadLimited for a file past its cap.
var ErrTooLarge = errors.New("file is larger than the limit")

// ReadLimited reads at most max bytes from path and fails if there are more.
// Every file noctis reads back is bounded: a registry record, a journal, the
// store. An unbounded read of a file another process is appending to is how a
// reader turns into an out-of-memory kill.
func ReadLimited(path string, max int64) ([]byte, error) {
	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	// max+1 so a file exactly at the cap reads clean and one byte over trips.
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s: %w (%d bytes)", path, ErrTooLarge, max)
	}
	return data, nil
}

// ReadDirIfExists reads a directory; one that is not there is no entries and
// no error. Anything else at the path is an error on every OS: Windows reports
// a file read as a directory with ERROR_PATH_NOT_FOUND (syscall.ENOTDIR there),
// which os.IsNotExist takes for absence, so a state directory replaced by a
// file would otherwise list as empty there and fail everywhere else.
func ReadDirIfExists(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err == nil || !os.IsNotExist(err) {
		return entries, err
	}
	if _, serr := os.Lstat(dir); serr == nil || !os.IsNotExist(serr) {
		return nil, err
	}
	return nil, nil
}

// SafeName reports whether name is a single path element that can be joined
// onto a root without escaping it. Session and watcher IDs come from files on
// disk; "../../etc" as a session ID must not become a write target.
func SafeName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	if strings.ContainsRune(name, 0) {
		return false
	}
	return true
}
