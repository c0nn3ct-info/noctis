package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"noctis/internal/runtimefs"
)

var (
	// ErrBusy is a live session the change would cut.
	ErrBusy = errors.New("the privileged component is in use")
	// ErrUnmanaged is a broker on the endpoint that the service manager does not run.
	ErrUnmanaged = errors.New("a privileged component the service manager does not run is listening")
	// ErrUnqualifiedCore is a capture core mode 3 was not proved with.
	ErrUnqualifiedCore = errors.New("this sing-box is not qualified as the capture core")
)

// Waits, variables so a test does not sit through them.
var (
	waitExit    = 10 * time.Second
	reviveProbe = 2 * time.Second
	waitReady   = 10 * time.Second
	pollEvery   = 200 * time.Millisecond
)

// newsyslogRule rotates the service's log at 1 MB, keeping three compressed.
const newsyslogRule = "# noctis privileged component\n%s root:wheel 640 3 1024 * Z\n"

// Live is what an install or uninstall asks the running service, injected so
// the package never dials a socket itself.
type Live struct {
	// Busy names a live session, "" when idle. An error means it cannot tell,
	// which counts as busy.
	Busy func() (string, error)
	// Unmanaged is the pid of a listener on the endpoint that launchd does not
	// run, 0 when there is none.
	Unmanaged func() (int, error)
	// Ready waits until the endpoint is trusted and status answers with build.
	Ready func(build string, timeout time.Duration) error
	// Hold, when set, takes Busy's place before an install changes the
	// service: it also reserves an idle running service until the service
	// manager stops it, so no session starts between the check and the stop
	// (Windows' drain, review H1). It names what keeps the service busy; an
	// error means it cannot tell, which counts as busy.
	Hold func() (string, error)
	// Recheck, when set, runs once the old service has stopped and before the
	// new one starts. An error is a session the service granted between the
	// check and the stop (a service too old to be held): the install is
	// undone and the old service started again.
	Recheck func() error
}

// InstallInput is one install: the files to place and who may drive them.
type InstallInput struct {
	Version, BrokerSrc, CoreSrc, CoreVersion string
	// Owner is the caller allowed to drive the service: a uid on unix, a SID
	// on Windows.
	Owner string
	// Render is the service definition for these arguments.
	Render func(BrokerArgs) string
	Live   Live
	// Platform is the OS's service manager and user database.
	Platform Platform
}

// InstallResult is the receipt now in place; Unchanged when nothing needed
// placing.
type InstallResult struct {
	Receipt   Receipt
	Unchanged bool
	Networkd  Networkd
	// MovedAside are the untrusted directories found in the installer's place
	// and moved out of its way (Windows only; see Layout.MoveAside).
	MovedAside []Moved
	// UnblockErr is a failure to refresh the emergency unblock's copy of the
	// broker (Windows only). The install stands; the previous copy stays.
	UnblockErr error
}

// Moved is one directory moved aside, and where it went.
type Moved struct{ From, To string }

// Install places the service, or brings it up to this build, or puts the old
// one back when the new one does not come up.
func Install(sys System, lay Layout, in InstallInput) (InstallResult, error) {
	if in.Platform == nil {
		return InstallResult{}, errors.New("service: no platform")
	}
	plat := in.Platform
	if !QualifiedCore(in.CoreVersion) {
		return InstallResult{}, fmt.Errorf("%w: %s (qualified: 1.13.13)", ErrUnqualifiedCore, in.CoreVersion)
	}
	brokerSum, err := fileSHA(in.BrokerSrc)
	if err != nil {
		return InstallResult{}, err
	}
	coreSum, err := fileSHA(in.CoreSrc)
	if err != nil {
		return InstallResult{}, err
	}
	// Who owns the way to every path is settled before anything is read from
	// or written under it: a receipt or a directory a user could have planted
	// would otherwise decide what root runs.
	var aside []string
	if !lay.SkipOwnerCheck {
		if aside, err = checkOwnership(lay); err != nil {
			return InstallResult{}, err
		}
	}
	// A receipt in a directory about to be moved aside is not this
	// installer's and says nothing.
	var old *Receipt
	// A missing Windows directory may have appeared since checkOwnership.
	// Its receipt is read only once both entries pass the trust checks.
	readReceipt := !slices.Contains(aside, lay.Libexec)
	if readReceipt && lay.MoveAside && !lay.SkipOwnerCheck {
		readReceipt = leafTrust(lay, lay.Libexec) == nil && rootOnly(lay.Receipt) == nil
	}
	if readReceipt {
		if old, err = LoadReceipt(lay.Receipt); err != nil {
			return InstallResult{}, fmt.Errorf("reading the install receipt: %w", err)
		}
	}
	if !validOwner(in.Owner) {
		return InstallResult{}, fmt.Errorf("owner %q is neither a uid nor a SID", in.Owner)
	}
	owners := []string{in.Owner}
	if old != nil {
		owners = append(owners, old.Owners...)
	}
	owners = sortOwners(owners)
	build := brokerSum[:12]
	// Both files name the directory, so a directory, once published, holds one
	// pair forever and is never rewritten under a service running from it.
	dir := lay.VersionDir(in.Version, build+"-"+coreSum[:8])

	if old != nil && len(aside) == 0 && old.Dir == dir && old.CoreSHA256 == coreSum && slices.Equal([]string(old.Owners), owners) &&
		defined(sys, lay, plat) && exists(dir) && (!lay.MoveAside || lay.SkipOwnerCheck || trustedDir(lay, dir)) {
		var moved []Moved
		if lay.MoveAside && !lay.SkipOwnerCheck {
			moved, err = prepareDirs(lay, aside)
			if err == nil {
				err = secureCore(lay.CoreIn(dir))
			}
			if err != nil {
				return InstallResult{MovedAside: moved}, err
			}
		}
		if err := revive(sys, lay, plat, in.Live, build); err != nil {
			return InstallResult{Receipt: *old, Unchanged: true, MovedAside: moved}, err
		}
		// A same-build reinstall can run while a session does; restarting
		// networkd then would end it, so the restart waits for an idle service.
		restart := false
		if who, err := in.Live.Busy(); err == nil && who == "" {
			restart = true
		}
		return InstallResult{Receipt: *old, Unchanged: true, MovedAside: moved, Networkd: EnsureNetworkd(sys, lay, restart)}, nil
	}

	if pid, err := in.Live.Unmanaged(); err != nil {
		return InstallResult{}, err
	} else if pid != 0 {
		return InstallResult{}, fmt.Errorf("%w (pid %d); stop it first: %s", ErrUnmanaged, pid, killCommand(lay, pid))
	}
	busy := in.Live.Busy
	if in.Live.Hold != nil {
		busy = in.Live.Hold
	}
	if who, err := busy(); err != nil {
		return InstallResult{}, fmt.Errorf("%w: cannot tell whether a session is live: %v", ErrBusy, err)
	} else if who != "" {
		return InstallResult{}, fmt.Errorf("%w: %s; stop it, then install again", ErrBusy, who)
	}

	moved, err := prepareDirs(lay, aside)
	if err != nil {
		return InstallResult{MovedAside: moved}, err
	}
	acct, err := plat.EnsureAccount(sys)
	if err != nil {
		return InstallResult{}, err
	}
	gid, madeGroup := acct.GID, acct.Created
	created := madeGroup || (old != nil && old.GroupCreated && old.GID == gid)
	madeDir, err := placeVersion(lay, dir, in.BrokerSrc, in.CoreSrc, brokerSum, coreSum)
	if err != nil {
		if madeGroup {
			_ = plat.DeleteAccount(sys)
		}
		return InstallResult{}, err
	}
	args := BrokerArgs{Program: lay.BrokerIn(dir), Endpoint: lay.Endpoint, State: lay.State,
		Owners: owners, GID: gid, CaptureUID: acct.UID, Core: lay.CoreIn(dir), Digest: coreSum}
	oldDef, oldErr := readDefinition(sys, lay, plat)
	var bootedOut, startedNew bool
	rollback := func(cause error) (InstallResult, error) {
		errs := []error{cause}
		if startedNew && plat.Loaded(sys) {
			_ = plat.Stop(sys)
		}
		if oldErr == nil {
			errs = append(errs, restoreDefinition(sys, lay, plat, oldDef))
		} else {
			_, _ = removeDefinition(sys, lay, plat)
		}
		// The old service is started again only if this install stopped it;
		// one that never stopped is still running and is left alone. With no
		// definition from before there was no old service: systemd calls a unit
		// loaded as soon as its file is there, so a first install "stops" its own.
		if bootedOut && oldErr == nil {
			if err := start(sys, lay, plat, Live{Ready: func(string, time.Duration) error { return nil }}, ""); err != nil {
				errs = append(errs, fmt.Errorf("the previous service did not start again: %w", err))
			}
		}
		if madeDir {
			_ = os.RemoveAll(dir)
		}
		if madeGroup {
			if err := plat.DeleteAccount(sys); err != nil {
				errs = append(errs, err)
			}
		}
		return InstallResult{MovedAside: moved}, errors.Join(errs...)
	}
	if err := plat.PlaceDefinition(sys, lay, in.Render(args)); err != nil {
		return rollback(err)
	}
	if lay.Newsyslog != "" {
		if err := writeAtomic(lay.Newsyslog, []byte(fmt.Sprintf(newsyslogRule, lay.Log)), 0o644); err != nil {
			return rollback(err)
		}
	}
	if plat.Loaded(sys) {
		// A stop the service manager refused leaves the old service running;
		// one it accepted but the service outlived has been taken out, and a
		// rollback starts it again.
		err := plat.Stop(sys)
		var late errStopTimeout
		bootedOut = err == nil || errors.As(err, &late)
		if err != nil {
			return rollback(err)
		}
		if in.Live.Recheck != nil {
			if err := in.Live.Recheck(); err != nil {
				return rollback(fmt.Errorf("%w: %v; the previous service was started again", ErrBusy, err))
			}
		}
	}
	startedNew = true
	if err := start(sys, lay, plat, in.Live, build); err != nil {
		return rollback(err)
	}
	r := Receipt{Version: in.Version, Build: build, Dir: dir, BrokerSHA256: brokerSum, CoreSHA256: coreSum,
		CoreVersion: in.CoreVersion, UID: acct.UID, GID: gid, GroupCreated: created, Owners: owners, Installed: time.Now().UTC()}
	// A service nothing records is one no update and no uninstall knows about, so
	// an install that cannot write its receipt is undone like any other failure.
	if err := saveReceipt(lay, r); err != nil {
		return rollback(fmt.Errorf("writing the install receipt: %w", err))
	}
	res := InstallResult{Receipt: r, MovedAside: moved}
	res.UnblockErr = placeUnblock(lay, dir)
	prune(lay, dir)
	// Written only after the install stood, so rollback has nothing of it to undo.
	// The Busy check above has proved no session is live to cut.
	res.Networkd = EnsureNetworkd(sys, lay, true)
	return res, nil
}

// saveReceipt writes r beside the receipt, gives it to root and only then puts it
// in place, so whatever fails, the receipt of the previous install is untouched.
func saveReceipt(lay Layout, r Receipt) error {
	next := lay.Receipt + ".new"
	err := r.Save(next)
	if err == nil && !lay.SkipOwnerCheck {
		err = ownByAdmin(next)
	}
	if err == nil {
		err = runtimefs.ReplaceFile(next, lay.Receipt)
	}
	if err != nil {
		_ = os.Remove(next)
	}
	return err
}

// revive makes sure an installed service that needs no change is running: one
// launchd does not have is started, and one it has that does not answer (a
// clean exit is not restarted under KeepAlive) is kicked, unless it is busy.
func revive(sys System, lay Layout, plat Platform, live Live, build string) error {
	if !plat.Loaded(sys) {
		return start(sys, lay, plat, live, build)
	}
	if live.Ready(build, reviveProbe) == nil {
		return nil
	}
	if who, _ := live.Busy(); who != "" {
		return nil
	}
	if err := plat.Restart(sys); err != nil {
		return err
	}
	return live.Ready(build, waitReady)
}

// start has the service manager load the definition and waits for this build to answer.
func start(sys System, lay Layout, plat Platform, live Live, build string) error {
	if err := plat.Start(sys, lay); err != nil {
		return err
	}
	return live.Ready(build, waitReady)
}

// checkOwnership walks from every path the install writes up to the root and
// fails on the first existing directory that is not root's alone, and on a
// receipt that is not. Where the layout moves an untrusted Libexec or State
// aside (Windows), one that fails is returned to be moved instead, and only
// the directories on the way to it must pass.
func checkOwnership(lay Layout) (aside []string, err error) {
	paths := []string{lay.Libexec, lay.State}
	if lay.Plist != "" {
		paths = append(paths, filepath.Dir(lay.Plist))
	}
	if lay.Newsyslog != "" {
		paths = append(paths, filepath.Dir(lay.Newsyslog))
	}
	for _, p := range paths {
		if lay.MoveAside && (p == lay.Libexec || p == lay.State) {
			if err := chain(filepath.Dir(p), rootAncestor); err != nil {
				return nil, err
			}
			if _, err := os.Lstat(p); err == nil {
				if leafTrust(lay, p) != nil {
					aside = append(aside, p)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			continue
		}
		if err := rootChain(p); err != nil {
			return nil, err
		}
	}
	if !lay.MoveAside && exists(lay.Receipt) {
		return aside, rootOnly(lay.Receipt)
	}
	return aside, nil
}

// leafTrust is the check a Libexec or State that is already there must pass to
// be kept: the state directory also passes the service's own startup check.
func leafTrust(lay Layout, p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() || isLink(fi) {
		return fmt.Errorf("%s is not a trusted directory", p)
	}
	if p == lay.State {
		return trustState(p)
	}
	return rootOnly(p)
}

// rootChain checks every existing directory from p up to /. A symlink on the
// way is trusted only when root owns it and where it leads passes the same
// check: macOS's /etc is one, into /private.
func rootChain(p string) error { return chain(p, rootOnly) }

// chain checks p with self and every existing directory above it with
// rootAncestor (rootOnly on unix). A link (a symlink; on Windows any reparse
// point) is trusted only when rootLink passes it and where it leads passes
// the same walk; one that leads to itself is judged as the link alone.
func chain(p string, self func(string) error) error {
	for q := p; ; q = filepath.Dir(q) {
		check := rootAncestor
		if q == p {
			check = self
		}
		if fi, err := os.Lstat(q); err == nil && isLink(fi) {
			if err := rootLink(q); err != nil {
				return err
			}
			target, err := filepath.EvalSymlinks(q)
			if err != nil {
				return err
			}
			if target != q {
				if err := chain(target, check); err != nil {
					return err
				}
			}
		} else if exists(q) {
			if err := check(q); err != nil {
				return err
			}
		}
		if q == filepath.Dir(q) {
			return nil
		}
	}
}

// prepareDirs makes the directories the service lives in, root's on a real
// machine. Their ancestors were checked before anything was made. Those in
// aside are moved out of the way first and made afresh; a directory made
// afresh where the layout moves directories aside must still be empty once
// secured, or someone put something in it while it was being made.
func prepareDirs(lay Layout, aside []string) ([]Moved, error) {
	var moved []Moved
	for _, p := range aside {
		to, err := moveAside(p, time.Now())
		if err != nil {
			return moved, err
		}
		moved = append(moved, Moved{From: p, To: to})
	}
	type dir struct {
		path string
		mode os.FileMode
	}
	dirs := []dir{{lay.Libexec, 0o755}}
	if lay.Plist != "" {
		dirs = append(dirs, dir{filepath.Dir(lay.Plist), 0o755})
	}
	dirs = append(dirs, dir{lay.State, 0o700})
	if lay.Newsyslog != "" {
		dirs = append(dirs, dir{filepath.Dir(lay.Newsyslog), 0o755})
	}
	for _, d := range dirs {
		if lay.SkipOwnerCheck {
			if err := os.MkdirAll(d.path, d.mode); err != nil {
				return moved, err
			}
			continue
		}
		if lay.MoveAside {
			quarantined, err := prepareManagedDir(d.path,
				func(p string) error { return createManagedDir(lay, p) },
				func(p string) error {
					if p == d.path {
						return leafTrust(lay, p)
					}
					return rootOnly(p)
				},
				func(p string) error { return secureDir(lay, p, d.mode) })
			moved = append(moved, quarantined...)
			if err != nil {
				return moved, err
			}
			if err := leafTrust(lay, d.path); err != nil {
				return moved, err
			}
		} else if err := secureDir(lay, d.path, d.mode); err != nil {
			return moved, err
		}
	}
	return moved, nil
}

// prepareManagedDir makes a directory of a layout that moves things aside
// (review H5). checkOwnership looked at the path earlier, and a directory that
// was missing then may have been made by someone since: so the directory is
// created exclusively, and one that is there after all is judged by trust
// before its descriptor is touched, then either secured or moved aside and
// made afresh. Securing a directory replaces its own descriptor but leaves the
// owner and explicit entries of what is already inside, so each immediate
// child is judged too and moved aside unless trust accepts it: the broker
// would otherwise read a journal someone else wrote. Something already set
// aside (".untrusted-" in its name) is left where it is; nothing reads it.
func prepareManagedDir(path string, create, trust, secure func(string) error) ([]Moved, error) {
	var moved []Moved
	quarantine := func(p string) error {
		to, err := moveAside(p, time.Now())
		if err == nil {
			moved = append(moved, Moved{From: p, To: to})
		}
		return err
	}
	err := create(path)
	if errors.Is(err, fs.ErrExist) {
		if trust(path) != nil {
			if err := quarantine(path); err != nil {
				return moved, err
			}
			// If something claims the name again, fail without granting trust.
			err = create(path)
		} else {
			err = secure(path)
		}
	}
	if err != nil {
		return moved, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return moved, err
	}
	for _, entry := range entries {
		p := filepath.Join(path, entry.Name())
		if strings.Contains(entry.Name(), untrustedMark) {
			continue
		}
		if trust(p) != nil {
			if err := quarantine(p); err != nil {
				return moved, err
			}
		}
	}
	return moved, nil
}

// untrustedMark is what moveAside puts in the name of what it sets aside.
const untrustedMark = ".untrusted-"

// moveAside renames an untrusted directory to <dir>.untrusted-<UTC time>. A
// rename moves a link or a junction itself, never what it leads to.
func moveAside(p string, now time.Time) (string, error) {
	to := p + untrustedMark + now.UTC().Format("20060102T150405Z")
	if err := os.Rename(p, to); err != nil {
		return "", fmt.Errorf("moving the untrusted %s aside: %w", p, err)
	}
	return to, nil
}

func emptyDir(p string) bool {
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) == 0
}

// placeVersion makes the version directory from copies of the sources, or
// keeps the one already there when it holds exactly these files. madeDir says
// whether a rollback should remove it.
func placeVersion(lay Layout, dir, broker, core, brokerSum, coreSum string) (madeDir bool, err error) {
	if exists(dir) {
		if !lay.MoveAside || lay.SkipOwnerCheck || trustedDir(lay, dir) {
			b, _ := fileSHA(lay.BrokerIn(dir))
			c, _ := fileSHA(lay.CoreIn(dir))
			if b == brokerSum && c == coreSum && (lay.SkipOwnerCheck || trustedDir(lay, dir)) {
				if lay.MoveAside && !lay.SkipOwnerCheck {
					return false, secureCore(lay.CoreIn(dir))
				}
				return false, nil
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			return false, err
		}
	}
	stage, err := os.MkdirTemp(lay.Libexec, ".staging-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(stage)
	if !lay.SkipOwnerCheck {
		if err := ownByAdmin(stage); err != nil {
			return false, err
		}
	}
	for src, dst := range map[string]string{broker: lay.BrokerIn(stage), core: lay.CoreIn(stage)} {
		if err := copyFile(src, dst, lay.SkipOwnerCheck); err != nil {
			return false, err
		}
	}
	if lay.MoveAside && !lay.SkipOwnerCheck {
		if err := secureCore(lay.CoreIn(stage)); err != nil {
			return false, err
		}
	}
	// The digest the service will demand is the copy's, not the source's: the
	// source sat where its owner could change it after it was read.
	if c, err := fileSHA(lay.CoreIn(stage)); err != nil || c != coreSum {
		return false, fmt.Errorf("the capture core changed while it was copied")
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return false, err
	}
	// Windows: an antivirus may still be reading the copies, and a directory
	// with an open file in it does not move; ReplaceFile waits for that.
	if err := runtimefs.ReplaceFile(stage, dir); err != nil {
		return false, err
	}
	return true, nil
}

// trustedDir reports whether a version directory and its files are root's alone.
func trustedDir(lay Layout, dir string) bool {
	for _, p := range []string{dir, lay.BrokerIn(dir), lay.CoreIn(dir)} {
		if rootOnly(p) != nil {
			return false
		}
	}
	return true
}

func copyFile(src, dst string, skipOwner bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if !skipOwner {
		if err := ownByAdmin(dst); err != nil {
			return err
		}
	}
	return os.Chmod(dst, 0o755)
}

// placeUnblock refreshes the emergency unblock's copy of the broker, beside
// the version directories (Windows only: UnblockCommandFor names it). It is a
// stable path, not the current version's, so the command a user is told stays
// right across upgrades; it is refreshed only after an install stood, so a
// failed upgrade leaves the copy of the build still running. Any build's
// unblock does the same thing, so an older copy is never wrong.
func placeUnblock(lay Layout, dir string) error {
	if lay.Exe == "" {
		return nil
	}
	dst := unblockPath(lay)
	if sum, err := fileSHA(dst); err == nil {
		if cur, _ := fileSHA(lay.BrokerIn(dir)); cur == sum {
			return nil
		}
	}
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	if err := copyFile(lay.BrokerIn(dir), tmp, lay.SkipOwnerCheck); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// A rename over a copy that is running at this moment fails; that copy
	// still unblocks, and the next install refreshes it.
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// unblockPath is where placeUnblock keeps its copy; on a real machine,
// the path UnblockCommandFor("windows") names.
func unblockPath(lay Layout) string { return filepath.Join(lay.Libexec, "noctis-broker"+lay.Exe) }

// killCommand is how a user stops a broker found running outside the service manager.
func killCommand(lay Layout, pid int) string {
	if lay.Exe != "" {
		return fmt.Sprintf("taskkill /F /PID %d", pid)
	}
	return fmt.Sprintf("sudo kill %d", pid)
}

// prune removes every version directory but keep, and staging left by a crash.
func prune(lay Layout, keep string) {
	entries, _ := os.ReadDir(lay.Libexec)
	for _, e := range entries {
		p := filepath.Join(lay.Libexec, e.Name())
		if e.IsDir() && p != keep && (!lay.MoveAside || !strings.Contains(e.Name(), untrustedMark)) {
			_ = os.RemoveAll(p)
		}
	}
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return !errors.Is(err, fs.ErrNotExist)
}
