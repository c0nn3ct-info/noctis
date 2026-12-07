package service

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const gwEntry = "noctis-gw:x:960:959::/nonexistent:/usr/sbin/nologin\n"

var useraddArgv = []string{"useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", "noctis-gw"}

func TestLinuxEnsureAccountExisting(t *testing.T) {
	f := newFake()
	f.on("getent passwd noctis-gw", gwEntry, nil)
	acc, err := LinuxPlatform{}.EnsureAccount(f)
	if err != nil || acc != (Account{UID: 960, GID: 959, Created: false}) {
		t.Fatalf("%+v %v", acc, err)
	}
	if f.ranPrefix("useradd") {
		t.Fatalf("useradd ran: %q", f.calls)
	}
}

func TestLinuxEnsureAccountCreates(t *testing.T) {
	f := newFake()
	made := false
	f.handle = func(argv []string) (string, error, bool) {
		switch strings.Join(argv, " ") {
		case "getent passwd noctis-gw":
			if !made {
				return "", errors.New("exit status 2"), true
			}
			return gwEntry, nil, true
		case strings.Join(useraddArgv, " "):
			made = true
			return "", nil, true
		}
		return "", nil, false
	}
	acc, err := LinuxPlatform{}.EnsureAccount(f)
	if err != nil || acc != (Account{UID: 960, GID: 959, Created: true}) {
		t.Fatalf("%+v %v", acc, err)
	}
	want := [][]string{{"getent", "passwd", "noctis-gw"}, useraddArgv, {"getent", "passwd", "noctis-gw"}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls = %q", f.calls)
	}
}

func TestLinuxEnsureAccountRefusesRoot(t *testing.T) {
	for _, entry := range []string{"noctis-gw:x:0:959::/:/bin/sh\n", "noctis-gw:x:960:0::/:/bin/sh\n"} {
		f := newFake()
		f.on("getent passwd noctis-gw", entry, nil)
		if _, err := (LinuxPlatform{}).EnsureAccount(f); err == nil {
			t.Fatalf("%q accepted", entry)
		}
	}
}

func TestLinuxAccountInUse(t *testing.T) {
	p := LinuxPlatform{}
	for _, c := range []struct {
		out  string
		err  error
		want bool
	}{
		{"noctis-gw:x:959:\n", nil, false},
		{"noctis-gw:x:959:alice\n", nil, true},
		{"", errors.New("boom"), true},
	} {
		f := newFake()
		f.on("getent group noctis-gw", c.out, c.err)
		if got := p.AccountInUse(f); got != c.want {
			t.Errorf("%q %v: got %v", c.out, c.err, got)
		}
	}
}

func TestLinuxDeleteAccount(t *testing.T) {
	p := LinuxPlatform{}
	f := newFake()
	f.on("userdel noctis-gw", "", nil)
	f.on("getent group noctis-gw", "", errors.New("exit status 2"))
	if err := p.DeleteAccount(f); err != nil || f.ranPrefix("groupdel") {
		t.Fatalf("%v %q", err, f.calls)
	}
	f = newFake()
	f.on("userdel noctis-gw", "", nil)
	f.on("getent group noctis-gw", "noctis-gw:x:959:\n", nil)
	f.on("groupdel noctis-gw", "", nil)
	if err := p.DeleteAccount(f); err != nil || !f.ran("groupdel", "noctis-gw") {
		t.Fatalf("%v %q", err, f.calls)
	}
	f = newFake()
	f.on("userdel noctis-gw", "", errors.New("boom"))
	if err := p.DeleteAccount(f); err == nil {
		t.Fatal("a failed userdel passed")
	}
}

func TestLinuxServiceCommands(t *testing.T) {
	p := LinuxPlatform{}
	unit := Label + ".service"
	show := "systemctl show --property=LoadState --value " + unit

	f := newFake()
	f.on(show, "loaded\n", nil)
	if !p.Loaded(f) {
		t.Fatal("loaded read as not loaded")
	}
	f = newFake()
	f.on(show, "not-found\n", nil)
	if p.Loaded(f) {
		t.Fatal("not-found read as loaded")
	}

	f = newFake()
	f.on("systemctl daemon-reload", "", nil)
	f.on("systemctl enable --now "+unit, "", nil)
	if err := p.Start(f, Layout{}); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"systemctl", "daemon-reload"}, {"systemctl", "enable", "--now", unit}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls = %q", f.calls)
	}

	f = newFake()
	f.on("systemctl restart "+unit, "", nil)
	if err := p.Restart(f); err != nil || len(f.calls) != 1 {
		t.Fatalf("%v %q", err, f.calls)
	}

	f = newFake()
	f.on("systemctl disable --now "+unit, "", nil)
	f.on("systemctl is-active "+unit, "inactive\n", errors.New("exit status 3"))
	if err := p.Stop(f); err != nil {
		t.Fatal(err)
	}
	f = newFake()
	f.on("systemctl disable --now "+unit, "", errors.New("boom"))
	if err := p.Stop(f); err == nil || len(f.calls) != 1 {
		t.Fatalf("%v %q", err, f.calls)
	}

	old, oldPoll := waitExit, pollEvery
	waitExit, pollEvery = 0, 0
	defer func() { waitExit, pollEvery = old, oldPoll }()
	f = newFake()
	f.on("systemctl disable --now "+unit, "", nil)
	f.on("systemctl is-active "+unit, "active\n", nil)
	var late errStopTimeout
	if err := p.Stop(f); !errors.As(err, &late) {
		t.Fatalf("err = %v", err)
	}
}

func TestSplitExecStart(t *testing.T) {
	got, err := splitExecStart("/usr/local/libexec/noctis/1-x/noctis-broker --state /var/lib/noctis --owner 1000")
	if err != nil || len(got) != 5 || got[4] != "1000" {
		t.Fatalf("%q %v", got, err)
	}
	got, err = splitExecStart(`"/opt/my dir/noctis-broker" --x "a\"b" "c\\d"`)
	want := []string{"/opt/my dir/noctis-broker", "--x", `a"b`, `c\d`}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := splitExecStart(`"unterminated`); err == nil {
		t.Fatal("unterminated quote accepted")
	}
}

func TestLinuxReadArgs(t *testing.T) {
	dir := t.TempDir()
	lay := Layout{Plist: filepath.Join(dir, "x.service")}
	unit := "[Unit]\nDescription=x\n\n[Service]\nExecStart=\"/opt/n d/noctis-broker\" --endpoint /run/noctis/broker.sock --state /var/lib/noctis " +
		"--capture-core /opt/n/sing-box --capture-digest abc --owner 1000 --owner 1001 --capture-uid 960 --gateway-gid 959\nRestart=on-failure\n"
	if err := os.WriteFile(lay.Plist, []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newFake()
	a, err := LinuxPlatform{}.ReadArgs(f, lay)
	want := BrokerArgs{Program: "/opt/n d/noctis-broker", Endpoint: "/run/noctis/broker.sock", State: "/var/lib/noctis",
		Owners: []string{"1000", "1001"}, GID: 959, CaptureUID: 960, Core: "/opt/n/sing-box", Digest: "abc"}
	if err != nil || !reflect.DeepEqual(a, want) {
		t.Fatalf("%+v %v", a, err)
	}
	if err := os.WriteFile(lay.Plist, []byte("[Service]\nRestart=no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (LinuxPlatform{}).ReadArgs(f, lay); err == nil {
		t.Fatal("a unit without ExecStart passed")
	}
}

func TestLinuxPlaceDefinition(t *testing.T) {
	lay := Layout{Plist: filepath.Join(t.TempDir(), "x.service")}
	f := newFake()
	if err := (LinuxPlatform{}).PlaceDefinition(f, lay, "unit"); err != nil || len(f.calls) != 0 {
		t.Fatalf("%v %q", err, f.calls)
	}
	if read(t, lay.Plist) != "unit" || exists(lay.Plist+".new") {
		t.Fatal("unit not placed cleanly")
	}
}

func TestLayoutFor(t *testing.T) {
	lay, err := LayoutFor("linux", "/r")
	if err != nil {
		t.Fatal(err)
	}
	lay = slashed(lay)
	if lay.Libexec != "/r/usr/local/libexec/noctis" || lay.Receipt != "/r/usr/local/libexec/noctis/install.json" ||
		lay.Plist != "/r/etc/systemd/system/"+Label+".service" || lay.Newsyslog != "" || lay.Log != "" ||
		lay.State != "/r/var/lib/noctis" || lay.Endpoint != "/r/run/noctis/broker.sock" {
		t.Fatalf("%+v", lay)
	}
	if d, err := LayoutFor("darwin", "/r"); err != nil || d.Newsyslog == "" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := LayoutFor("freebsd", "/r"); !errors.Is(err, ErrUnsupportedSystem) {
		t.Fatalf("err = %v", err)
	}
	if p, err := PlatformFor("linux"); err != nil || p != (LinuxPlatform{}) {
		t.Fatalf("%v %v", p, err)
	}
	if p, err := PlatformFor("darwin"); err != nil || p != (DarwinPlatform{}) {
		t.Fatalf("%v %v", p, err)
	}
	if _, err := PlatformFor("freebsd"); !errors.Is(err, ErrUnsupportedSystem) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallOnLinuxSkipsNewsyslog(t *testing.T) {
	root := t.TempDir()
	lay := LinuxLayout(root)
	lay.SkipOwnerCheck = true
	src := t.TempDir()
	broker, core := filepath.Join(src, "noctis-broker"), filepath.Join(src, "sing-box")
	_ = os.WriteFile(broker, []byte("b"), 0o755)
	_ = os.WriteFile(core, []byte("c"), 0o755)

	f := newFake()
	loaded := false
	f.handle = func(argv []string) (string, error, bool) {
		switch strings.Join(argv, " ") {
		case "getent passwd noctis-gw":
			return gwEntry, nil, true
		case "systemctl show --property=LoadState --value " + Label + ".service":
			if loaded {
				return "loaded\n", nil, true
			}
			return "not-found\n", nil, true
		case "systemctl daemon-reload":
			return "", nil, true
		case "systemctl enable --now " + Label + ".service":
			loaded = true
			return "", nil, true
		}
		return "", nil, false
	}
	var got BrokerArgs
	res, err := Install(f, lay, InstallInput{
		Platform: LinuxPlatform{}, Version: "1.7.0", BrokerSrc: broker, CoreSrc: core, CoreVersion: "1.13.13", Owner: "1000",
		Render: func(a BrokerArgs) string { got = a; return "[Service]\nExecStart=x\n" },
		Live: Live{
			Busy:      func() (string, error) { return "", nil },
			Unmanaged: func() (int, error) { return 0, nil },
			Ready:     func(string, time.Duration) error { return nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Receipt.UID != 960 || res.Receipt.GID != 959 || got.CaptureUID != 960 || got.GID != 959 {
		t.Fatalf("receipt %+v args %+v", res.Receipt, got)
	}
	if !exists(lay.Plist) {
		t.Fatal("unit not placed")
	}
	filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
		if strings.Contains(p, "newsyslog") || strings.HasSuffix(p, ".conf") {
			t.Errorf("a newsyslog rule was written: %s", p)
		}
		return nil
	})
}

func TestLinuxStopWaitsForReallyGone(t *testing.T) {
	p := LinuxPlatform{}
	unit := Label + ".service"
	scripted := func(answers ...answer) *fakeSystem {
		f := newFake()
		f.on("systemctl disable --now "+unit, "", nil)
		n := 0
		f.handle = func(argv []string) (string, error, bool) {
			if strings.Join(argv, " ") != "systemctl is-active "+unit {
				return "", nil, false
			}
			a := answers[min(n, len(answers)-1)]
			n++
			return a.out, a.err, true
		}
		return f
	}
	polls := func(f *fakeSystem) int {
		n := 0
		for _, c := range f.calls {
			if c[1] == "is-active" {
				n++
			}
		}
		return n
	}
	exit3 := errors.New("exit status 3")

	f := scripted(answer{"deactivating\n", exit3}, answer{"inactive\n", exit3})
	if err := p.Stop(f); err != nil || polls(f) != 2 {
		t.Fatalf("deactivating then inactive: %v, %d polls", err, polls(f))
	}
	for _, out := range []string{"failed\n", "unknown\n"} {
		f = scripted(answer{out, exit3})
		if err := p.Stop(f); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
	}

	old, oldPoll := waitExit, pollEvery
	waitExit, pollEvery = 0, 0
	defer func() { waitExit, pollEvery = old, oldPoll }()
	for _, a := range []answer{{"", errors.New("Failed to connect to bus")}, {"activating\n", exit3}, {"deactivating\n", exit3}} {
		var late errStopTimeout
		if err := p.Stop(scripted(a)); !errors.As(err, &late) {
			t.Fatalf("%q %v: err = %v", a.out, a.err, err)
		}
	}
}

func TestParsePasswdStrict(t *testing.T) {
	for _, line := range []string{
		"noctis-gw:x:-1:959::/:/bin/sh", "noctis-gw:x:960:-1::/:/bin/sh", "noctis-gw:x:+960:959::/:/bin/sh",
		"noctis-gw:x:abc:959::/:/bin/sh", "noctis-gw:x:960:xyz::/:/bin/sh", "alice:x:1000:1000::/home/a:/bin/sh",
	} {
		if _, err := parsePasswd(line, false); err == nil {
			t.Errorf("%q accepted", line)
		}
	}
	if _, err := parsePasswd(gwEntry, false); err != nil {
		t.Fatal(err)
	}
}

// quoteLikeShellJoin is the broker's shellJoin (cmd/noctis-broker/manifest.go) for one word.
func quoteLikeShellJoin(a string) string {
	if strings.ContainsAny(a, " \t\"") {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
	}
	return a
}

func TestSplitExecStartRoundTrip(t *testing.T) {
	words := []string{`/opt/my dir/x`, `a\b`, `a b\c`, `a"b`, `--k`, `plain`, `tab	x`, `end\`, `sp ace\`}
	var parts []string
	for _, w := range words {
		parts = append(parts, quoteLikeShellJoin(w))
	}
	got, err := splitExecStart(strings.Join(parts, " "))
	if err != nil || !reflect.DeepEqual(got, words) {
		t.Fatalf("%q %v", got, err)
	}
}
