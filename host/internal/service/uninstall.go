package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"noctis/internal/broker/tun"
)

// ErrNotRestored is an uninstall that stopped because the network was not
// back: the filter or the DNS entry outlived the recovery.
var ErrNotRestored = errors.New("the machine's network was not put back")

// UninstallInput is the work an uninstall cannot do from here: asking the
// service, recovering as it would, and checking the machine afterwards.
type UninstallInput struct {
	Live Live
	// Platform is the OS's service manager and user database.
	Platform Platform
	// Recover puts back whatever the service left, waiting for no session.
	Recover func(BrokerArgs) error
	// Verify fails unless the anchor is empty and the DNS entry is gone.
	Verify func() error
	// Self is the running uninstaller's own image. On Windows the CLI runs
	// the installed broker, from a trusted path, and Windows deletes no file
	// a running program was started from: when Self lies under Libexec it is
	// moved out first and deleted at the next restart (retireSelf).
	Self string
}

// UninstallResult says what went, and what was left on purpose.
type UninstallResult struct {
	Removed   []string
	KeptState bool // the journal directory held something not finished
	GroupKept bool // the group was not ours, or someone else is in it
	// PendingDelete is the running uninstaller's file, moved out of Libexec;
	// Windows deletes it at the next restart. PendingErr says why that
	// deletion could not be scheduled, leaving the file for a person.
	PendingDelete string
	PendingErr    error
}

// Uninstall stops the service, puts the network back as it would and, only
// once the machine is shown to be back, removes the service's files.
func Uninstall(sys System, lay Layout, in UninstallInput) (UninstallResult, error) {
	if in.Platform == nil {
		return UninstallResult{}, errors.New("service: no platform")
	}
	plat := in.Platform
	if who, err := in.Live.Busy(); err != nil {
		return UninstallResult{}, fmt.Errorf("%w: cannot tell whether a session is live: %v", ErrBusy, err)
	} else if who != "" {
		return UninstallResult{}, fmt.Errorf("%w: %s; stop it, then uninstall", ErrBusy, who)
	}
	receipt, _ := LoadReceipt(lay.Receipt)
	args := serviceArgs(sys, lay, plat, receipt)
	running, err := Running(sys, plat)
	if err != nil {
		return UninstallResult{}, err
	}
	if running {
		if err := plat.Stop(sys); err != nil {
			return UninstallResult{}, err
		}
	}
	// When the network cannot be shown to be back, the service is started
	// again: it is still installed, and its own recovery at start is the next
	// thing to try. The error carries the command that needs nothing running.
	giveBack := func(cause error) (UninstallResult, error) {
		errs := []error{cause}
		if defined(sys, lay, plat) && !plat.Loaded(sys) {
			if err := start(sys, lay, plat, Live{Ready: func(string, time.Duration) error { return nil }}, ""); err != nil {
				errs = append(errs, fmt.Errorf("the service did not start again: %w", err))
			}
		}
		errs = append(errs, fmt.Errorf("if the network stays blocked, run: %s", UnblockCommandFor(runtime.GOOS)))
		return UninstallResult{}, errors.Join(errs...)
	}
	if err := in.Recover(args); err != nil {
		return giveBack(fmt.Errorf("%w: putting the network back: %v", ErrNotRestored, err))
	}
	if err := in.Verify(); err != nil {
		return giveBack(fmt.Errorf("%w: %v", ErrNotRestored, err))
	}
	var res UninstallResult
	if what, err := removeDefinition(sys, lay, plat); err != nil {
		return res, err
	} else if what != "" {
		res.Removed = append(res.Removed, what)
	}
	if to, err := retireSelf(lay, in.Self, time.Now()); err != nil {
		return res, err
	} else if to != "" {
		res.PendingDelete, res.PendingErr = to, scheduleDelete(to)
	}
	for _, p := range []string{lay.Newsyslog, lay.NetworkdDropIn, lay.Libexec, lay.RunDir} {
		if p != "" && exists(p) {
			if err := os.RemoveAll(p); err != nil {
				return res, err
			}
			res.Removed = append(res.Removed, p)
		}
	}
	res.GroupKept = true
	if receipt != nil && receipt.GroupCreated && !plat.AccountInUse(sys) {
		if err := plat.DeleteAccount(sys); err != nil {
			return res, err
		}
		res.GroupKept = false
		res.Removed = append(res.Removed, "group "+GroupName)
	}
	// On Windows the capture journals unblock set aside go too (F4 concern
	// 6): after the uninstall nothing reads them.
	setAside := lay.Exe != ""
	if stateIdle(lay.State, setAside) {
		if exists(lay.State) {
			if setAside {
				res.Removed = append(res.Removed, setAsideJournals(lay.State)...)
			}
			if err := os.RemoveAll(lay.State); err != nil {
				return res, err
			}
			res.Removed = append(res.Removed, lay.State)
		}
	} else {
		res.KeptState = true
	}
	return res, nil
}

// retireSelf moves the running uninstaller's image out of Libexec so the
// directory can go, and returns where it went ("" when there was nothing to
// move). Only a layout with executables named *.exe, Windows', needs this:
// unix unlinks a running program's file like any other. The image is renamed,
// which Windows allows for a running program where it refuses a deletion, to
// a *.pending-delete name beside Libexec: the same volume, so the rename is
// not a copy, and a directory only administrators can write to.
func retireSelf(lay Layout, self string, now time.Time) (string, error) {
	if lay.Exe == "" || self == "" || !within(lay.Libexec, self) {
		return "", nil
	}
	to := filepath.Join(filepath.Dir(lay.Libexec),
		filepath.Base(self)+"."+now.UTC().Format("20060102T150405Z")+".pending-delete")
	if err := os.Rename(self, to); err != nil {
		return "", fmt.Errorf("moving the running %s out of %s: %w", self, lay.Libexec, err)
	}
	return to, nil
}

// within reports whether p is dir or below it. filepath.Rel compares without
// regard to case on Windows, as its file system does.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Running uses the SCM's error-reporting status query when available.
func Running(sys System, plat Platform) (bool, error) {
	if p, ok := plat.(interface{ Running(System) (bool, error) }); ok {
		return p.Running(sys)
	}
	return plat.Loaded(sys), nil
}

// serviceArgs is what the service ran with: the installed definition's own arguments, else
// the receipt's record of them, else the layout's defaults. Lifting the filter
// and the DNS entry needs none of the capture's arguments, so the weakest
// source still recovers.
func serviceArgs(sys System, lay Layout, plat Platform, r *Receipt) BrokerArgs {
	if defined(sys, lay, plat) {
		if a, err := plat.ReadArgs(sys, lay); err == nil {
			return a
		}
	}
	a := BrokerArgs{Endpoint: lay.Endpoint, State: lay.State}
	if r != nil {
		a.Program = lay.BrokerIn(r.Dir)
		a.Core, a.Digest, a.GID, a.Owners = lay.CoreIn(r.Dir), r.CoreSHA256, r.GID, r.Owners
	}
	return a
}

// stateIdle reports whether the journal directory holds nothing unfinished:
// at most a finished capture journal and the capture's working directory, and
// when setAside, capture journals tun.Quarantine set aside, which nothing reads
// once the service is gone.
func stateIdle(dir string, setAside bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return os.IsNotExist(err)
	}
	for _, e := range entries {
		if setAside && setAsideName.MatchString(e.Name()) && e.Type().IsRegular() {
			continue
		}
		switch e.Name() {
		case "capture":
			continue
		case "journal":
			// The proxy journals' directory stays after its last journal goes.
			sub, err := os.ReadDir(filepath.Join(dir, e.Name()))
			if err != nil || len(sub) > 0 {
				return false
			}
		case "tun.json":
			rec, err := tun.Load(dir)
			if err != nil || (rec != nil && rec.Phase != tun.Done) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// setAsideName is a capture journal tun.Quarantine set aside, and only that.
var setAsideName = regexp.MustCompile(`^tun\.json\.corrupt-[0-9]+$`)

// setAsideJournals names the set-aside capture journals in dir.
func setAsideJournals(dir string) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if setAsideName.MatchString(e.Name()) && e.Type().IsRegular() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// StateMark describes the journals in a state directory by name, size and
// modification time: the capture journal and every proxy journal. Two marks
// taken around a service's stop differ when it journalled a session between
// them (an upgrade over a broker too old to be held, review H1). Nothing is
// parsed, so a journal the service would not trust still counts.
func StateMark(dir string) string {
	var b strings.Builder
	note := func(rel string) {
		if fi, err := os.Lstat(filepath.Join(dir, rel)); err == nil {
			fmt.Fprintf(&b, "%s %d %d\n", rel, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	note("tun.json")
	if entries, err := os.ReadDir(filepath.Join(dir, "journal")); err == nil {
		for _, e := range entries {
			note(filepath.Join("journal", e.Name()))
		}
	}
	return b.String()
}

// UnblockCommand gives the network back by hand when nothing else can: the
// capture's DNS entry first, then the filter, and the filter only once the
// entry is read back as gone (scutil exits 0 even when a removal does not
// take). It is the same command doctor prints for a stranded capture.
const UnblockCommand = `printf 'remove State:/Network/Service/NoctisTun/DNS\n' | sudo scutil; printf 'show State:/Network/Service/NoctisTun/DNS\n' | sudo scutil | grep -q 'No such key' && sudo pfctl -a com.apple/noctis -F all`

// UnblockCommandLinux gives the network back by hand on linux: the resolver settings of the capture link, every policy
// rule the capture core left pointing at its table (both families), then the fail-closed table — the table last, so
// nothing is open while the rest still points into a dead tunnel.
const UnblockCommandLinux = `sudo resolvectl revert noctis0 2>/dev/null; while sudo ip rule del table 2022 2>/dev/null; do :; done; while sudo ip -6 rule del table 2022 2>/dev/null; do :; done; sudo nft delete table inet noctis`

// UnblockCommandFor is the command for goos ("" when there is none). On
// Windows it is the broker's own unblock, run from the copy the installer keeps
// at a stable place (placeUnblock); it has to be run as administrator.
func UnblockCommandFor(goos string) string {
	switch goos {
	case "darwin":
		return UnblockCommand
	case "linux":
		return UnblockCommandLinux
	case "windows":
		return `"` + windowsLibexec(os.Getenv) + `\noctis-broker.exe" unblock`
	}
	return ""
}

// SetScheduleDeleteForTests replaces the restart-time deletion of the running
// uninstaller, so a test of the uninstall flow registers nothing with the
// machine it runs on. It returns the restore.
func SetScheduleDeleteForTests(f func(path string) error) (restore func()) {
	old := scheduleDelete
	scheduleDelete = f
	return func() { scheduleDelete = old }
}
