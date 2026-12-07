package service

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// errStopTimeout is a service that accepted the stop and stayed. Install tells
// it from a refused stop: only after the first is the old service gone enough
// to be started again by a rollback.
type errStopTimeout struct{}

func (errStopTimeout) Error() string {
	return fmt.Sprintf("the service did not stop within %s", waitExit)
}

// DarwinPlatform is launchd, dscl and plutil. It has no build tag so its
// tests run on every machine; only the commands are macOS's.
type DarwinPlatform struct{}

func (DarwinPlatform) EnsureAccount(sys System) (Account, error) {
	gid, created, err := PickGID(sys)
	if err != nil {
		return Account{}, err
	}
	return Account{UID: 0, GID: gid, Created: created}, nil
}

func (DarwinPlatform) AccountInUse(sys System) bool { return !groupEmpty(sys) }

func (DarwinPlatform) DeleteAccount(sys System) error {
	_, err := sys.Run("dscl", ".", "-delete", "/Groups/"+GroupName)
	return err
}

// PlaceDefinition writes the definition beside its place, lints it, then moves it in.
func (DarwinPlatform) PlaceDefinition(sys System, lay Layout, text string) error {
	tmp := lay.Plist + ".new"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := sys.Run("plutil", "-lint", tmp); err != nil {
		return err
	}
	return os.Rename(tmp, lay.Plist)
}

func (DarwinPlatform) Loaded(sys System) bool {
	_, err := sys.Run("launchctl", "print", "system/"+Label)
	return err == nil
}

func (p DarwinPlatform) Stop(sys System) error {
	if _, err := sys.Run("launchctl", "bootout", "system/"+Label); err != nil {
		return err
	}
	if !p.waitGone(sys) {
		return errStopTimeout{}
	}
	return nil
}

// Start enables the label and loads the plist. Enabling comes first: launchd
// refuses to bootstrap a disabled label.
func (DarwinPlatform) Start(sys System, lay Layout) error {
	if _, err := sys.Run("launchctl", "enable", "system/"+Label); err != nil {
		return err
	}
	_, err := sys.Run("launchctl", "bootstrap", "system", lay.Plist)
	return err
}

func (DarwinPlatform) Restart(sys System) error {
	_, err := sys.Run("launchctl", "kickstart", "-k", "system/"+Label)
	return err
}

func (DarwinPlatform) ReadArgs(sys System, lay Layout) (BrokerArgs, error) {
	return ReadPlistArgs(sys, lay.Plist)
}

// waitGone waits for launchd to forget the service after a bootout.
func (p DarwinPlatform) waitGone(sys System) bool {
	for deadline := time.Now().Add(waitExit); ; time.Sleep(pollEvery) {
		if !p.Loaded(sys) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// groupEmpty reports whether nobody is a member of the gateway group. dscl
// answers a group with no members with an error naming the missing key.
func groupEmpty(sys System) bool {
	out, err := sys.Run("dscl", ".", "-read", "/Groups/"+GroupName, "GroupMembership")
	if err != nil {
		return strings.Contains(err.Error(), "No such key")
	}
	return len(strings.Fields(strings.TrimPrefix(strings.TrimSpace(string(out)), "GroupMembership:"))) == 0
}
