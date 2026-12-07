package service

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The macOS platform runs exactly the commands the installer ran before the
// service manager moved behind an interface.
func TestDarwinPlatformCommands(t *testing.T) {
	p := DarwinPlatform{}
	plist := "/Library/LaunchDaemons/" + Label + ".plist"
	lay := Layout{Plist: plist}
	svc := "system/" + Label

	t.Run("Loaded", func(t *testing.T) {
		f := newFake()
		f.on("launchctl print "+svc, "", nil)
		if !p.Loaded(f) || !reflect.DeepEqual(f.calls, [][]string{{"launchctl", "print", svc}}) {
			t.Fatalf("calls = %q", f.calls)
		}
		f = newFake()
		f.on("launchctl print "+svc, "", errors.New("Could not find service"))
		if p.Loaded(f) {
			t.Fatal("a missing service read as loaded")
		}
	})
	t.Run("Start", func(t *testing.T) {
		f := newFake()
		f.on("launchctl enable "+svc, "", nil)
		f.on("launchctl bootstrap system "+plist, "", nil)
		if err := p.Start(f, lay); err != nil {
			t.Fatal(err)
		}
		want := [][]string{{"launchctl", "enable", svc}, {"launchctl", "bootstrap", "system", plist}}
		if !reflect.DeepEqual(f.calls, want) {
			t.Fatalf("calls = %q", f.calls)
		}
		f = newFake()
		f.on("launchctl enable "+svc, "", errors.New("boom"))
		if err := p.Start(f, lay); err == nil || len(f.calls) != 1 {
			t.Fatalf("a failed enable went on: %v %q", err, f.calls)
		}
	})
	t.Run("Stop", func(t *testing.T) {
		f := newFake()
		f.on("launchctl bootout "+svc, "", nil)
		f.on("launchctl print "+svc, "", errors.New("gone"))
		if err := p.Stop(f); err != nil {
			t.Fatal(err)
		}
		want := [][]string{{"launchctl", "bootout", svc}, {"launchctl", "print", svc}}
		if !reflect.DeepEqual(f.calls, want) {
			t.Fatalf("calls = %q", f.calls)
		}
		f = newFake()
		f.on("launchctl bootout "+svc, "", errors.New("boom"))
		if err := p.Stop(f); err == nil || len(f.calls) != 1 {
			t.Fatalf("a failed bootout went on: %v %q", err, f.calls)
		}
	})
	t.Run("Stop that never ends", func(t *testing.T) {
		old, oldPoll := waitExit, pollEvery
		waitExit, pollEvery = 0, 0
		defer func() { waitExit, pollEvery = old, oldPoll }()
		f := newFake()
		f.on("launchctl bootout "+svc, "", nil)
		f.on("launchctl print "+svc, "", nil)
		if err := p.Stop(f); err == nil || !strings.Contains(err.Error(), "did not stop within") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("Restart", func(t *testing.T) {
		f := newFake()
		f.on("launchctl kickstart -k "+svc, "", nil)
		if err := p.Restart(f); err != nil || !f.ran("launchctl", "kickstart", "-k", svc) || len(f.calls) != 1 {
			t.Fatalf("%v %q", err, f.calls)
		}
	})
	t.Run("PlaceDefinition", func(t *testing.T) {
		dir := t.TempDir()
		l := Layout{Plist: dir + "/x.plist"}
		f := newFake()
		f.on("plutil -lint "+l.Plist+".new", "", nil)
		if err := p.PlaceDefinition(f, l, "text"); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(l.Plist); string(b) != "text" || len(f.calls) != 1 {
			t.Fatalf("plist %q calls %q", b, f.calls)
		}
	})
	t.Run("ReadArgs", func(t *testing.T) {
		f := newFake()
		f.on("plutil -extract ProgramArguments json -o - "+plist, `["/p/noctis-broker","--endpoint","/e"]`, nil)
		a, err := p.ReadArgs(f, lay)
		if err != nil || a.Program != "/p/noctis-broker" || a.Endpoint != "/e" || len(f.calls) != 1 {
			t.Fatalf("%+v %v %q", a, err, f.calls)
		}
	})
	t.Run("EnsureAccount", func(t *testing.T) {
		f := newFake()
		f.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "PrimaryGroupID: 381\n", nil)
		acc, err := p.EnsureAccount(f)
		if err != nil || acc != (Account{UID: 0, GID: 381, Created: false}) {
			t.Fatalf("%+v %v", acc, err)
		}
	})
	t.Run("AccountInUse", func(t *testing.T) {
		f := newFake()
		f.on("dscl . -read /Groups/noctis-gw GroupMembership", "GroupMembership: someone\n", nil)
		if !p.AccountInUse(f) {
			t.Fatal("a group with members read as free")
		}
		f = newFake()
		f.on("dscl . -read /Groups/noctis-gw GroupMembership", "", errors.New("No such key: GroupMembership"))
		if p.AccountInUse(f) {
			t.Fatal("a group with no members read as in use")
		}
		if len(f.calls) != 1 || f.ranPrefix("dscl", ".", "-delete") {
			t.Fatalf("calls = %q", f.calls)
		}
	})
	t.Run("DeleteAccount", func(t *testing.T) {
		f := newFake()
		f.on("dscl . -delete /Groups/noctis-gw", "", nil)
		if err := p.DeleteAccount(f); err != nil || !reflect.DeepEqual(f.calls, [][]string{{"dscl", ".", "-delete", "/Groups/noctis-gw"}}) {
			t.Fatalf("%v %q", err, f.calls)
		}
	})
}

func TestInstallWithoutPlatformTouchesNothing(t *testing.T) {
	m := newMachine(t)
	in := m.input(501)
	in.Platform = nil
	if _, err := Install(m, m.lay, in); err == nil || !strings.Contains(err.Error(), "no platform") {
		t.Fatalf("err = %v", err)
	}
	if len(m.calls) != 0 {
		t.Fatalf("commands ran: %q", m.calls)
	}
	if _, err := Uninstall(m, m.lay, UninstallInput{}); err == nil || len(m.calls) != 0 {
		t.Fatalf("uninstall: %v %q", err, m.calls)
	}
}
