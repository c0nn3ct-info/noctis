package service

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// LinuxPlatform is systemd, useradd and getent. Like DarwinPlatform it has no
// build tag: everything goes through System, so its tests run on every machine.
type LinuxPlatform struct{}

// PlatformFor is the platform of the named OS (a runtime.GOOS value).
func PlatformFor(goos string) (Platform, error) {
	switch goos {
	case "darwin":
		return DarwinPlatform{}, nil
	case "linux":
		return LinuxPlatform{}, nil
	case "windows":
		return WindowsPlatform{}, nil
	}
	return nil, ErrUnsupportedSystem
}

func unitName() string { return Label + ".service" }

// EnsureAccount finds the gateway user or makes it, with a group of its own.
func (LinuxPlatform) EnsureAccount(sys System) (Account, error) {
	if out, err := sys.Run("getent", "passwd", GroupName); err == nil {
		return parsePasswd(string(out), false)
	}
	if _, err := sys.Run("useradd", "--system", "--user-group", "--no-create-home",
		"--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", GroupName); err != nil {
		return Account{}, err
	}
	out, err := sys.Run("getent", "passwd", GroupName)
	if err != nil {
		return Account{}, err
	}
	return parsePasswd(string(out), true)
}

// parsePasswd reads name:x:UID:GID:... Root's identity is never the gateway's:
// the filter lets the core out by its identity, and root's would let everything out.
func parsePasswd(line string, created bool) (Account, error) {
	f := strings.Split(strings.TrimSpace(line), ":")
	if len(f) < 4 {
		return Account{}, fmt.Errorf("unexpected passwd entry %q", strings.TrimSpace(line))
	}
	if f[0] != GroupName {
		return Account{}, fmt.Errorf("unexpected passwd entry %q", strings.TrimSpace(line))
	}
	uid, err1 := atoiDigits(f[2])
	gid, err2 := atoiDigits(f[3])
	if err1 != nil || err2 != nil {
		return Account{}, fmt.Errorf("unexpected passwd entry %q", strings.TrimSpace(line))
	}
	if uid <= 0 || gid <= 0 {
		return Account{}, fmt.Errorf("the %s user has uid %d, gid %d; it must be a positive id, not root's", GroupName, uid, gid)
	}
	return Account{UID: uid, GID: gid, Created: created}, nil
}

// atoiDigits is Atoi without the sign Atoi allows.
func atoiDigits(s string) (int, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return strconv.Atoi(s)
}

// AccountInUse reports a member in the gateway group. A group that cannot be
// read counts as in use, so nothing is deleted on a guess.
func (LinuxPlatform) AccountInUse(sys System) bool {
	out, err := sys.Run("getent", "group", GroupName)
	if err != nil {
		return true
	}
	f := strings.Split(strings.TrimSpace(string(out)), ":")
	return len(f) < 4 || strings.TrimSpace(f[3]) != ""
}

// DeleteAccount removes the user; userdel takes the user's own group with it
// unless the group is shared, so what is left is removed explicitly.
func (LinuxPlatform) DeleteAccount(sys System) error {
	if _, err := sys.Run("userdel", GroupName); err != nil {
		return err
	}
	if _, err := sys.Run("getent", "group", GroupName); err == nil {
		_, err := sys.Run("groupdel", GroupName)
		return err
	}
	return nil
}

func (LinuxPlatform) PlaceDefinition(_ System, lay Layout, text string) error {
	return writeAtomic(lay.Plist, []byte(text), 0o644)
}

func (LinuxPlatform) Loaded(sys System) bool {
	out, err := sys.Run("systemctl", "show", "--property=LoadState", "--value", unitName())
	return err == nil && strings.TrimSpace(string(out)) == "loaded"
}

// Stop disables and stops the unit, then waits until systemd reports it gone.
// Callers gate on Loaded, so a unit that is already gone is not passed in;
// disable --now on a vanished unit returns its error unchanged.
//
// is-active exits non-zero for deactivating, activating, failed and an unknown
// unit alike, so the exit status says nothing; only the answer does. Anything
// but inactive, failed or unknown (a bus failure answers nothing) is not gone.
func (LinuxPlatform) Stop(sys System) error {
	if _, err := sys.Run("systemctl", "disable", "--now", unitName()); err != nil {
		return err
	}
	for deadline := time.Now().Add(waitExit); ; time.Sleep(pollEvery) {
		out, _ := sys.Run("systemctl", "is-active", unitName())
		switch strings.TrimSpace(string(out)) {
		case "inactive", "failed", "unknown":
			return nil
		}
		if time.Now().After(deadline) {
			return errStopTimeout{}
		}
	}
}

// Start reloads first: a unit file just written is not known to systemd until then.
func (LinuxPlatform) Start(sys System, _ Layout) error {
	if _, err := sys.Run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	_, err := sys.Run("systemctl", "enable", "--now", unitName())
	return err
}

func (LinuxPlatform) Restart(sys System) error {
	_, err := sys.Run("systemctl", "restart", unitName())
	return err
}

func (LinuxPlatform) ReadArgs(_ System, lay Layout) (BrokerArgs, error) {
	b, err := os.ReadFile(lay.Plist)
	if err != nil {
		return BrokerArgs{}, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "ExecStart="); ok {
			argv, err := splitExecStart(rest)
			if err != nil {
				return BrokerArgs{}, err
			}
			return parseBrokerArgv(argv)
		}
	}
	return BrokerArgs{}, errors.New("the service unit has no ExecStart line")
}

// splitExecStart is the inverse of the broker's shellJoin: whitespace
// separates words, and a double-quoted word may hold spaces and the escapes
// \" and \\.
func splitExecStart(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord, quoted := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quoted && c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\'):
			i++
			cur.WriteByte(s[i])
		case quoted && c == '"':
			quoted = false
		case quoted:
			cur.WriteByte(c)
		case c == '"':
			quoted, inWord = true, true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if quoted {
		return nil, errors.New("the service unit's ExecStart has an unterminated quote")
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}
