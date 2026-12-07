package service

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// slashed is a layout's paths in slash form: the unix layouts join with this
// OS's separator, which on Windows is not theirs.
func slashed(l Layout) Layout {
	for _, p := range []*string{&l.Root, &l.Libexec, &l.Receipt, &l.Plist, &l.Newsyslog, &l.NetworkdDropIn, &l.State, &l.Endpoint, &l.RunDir, &l.Log} {
		*p = filepath.ToSlash(*p)
	}
	return l
}

func TestDarwinLayoutPaths(t *testing.T) {
	l := slashed(DarwinLayout(""))
	want := Layout{
		Libexec:   "/usr/local/libexec/noctis",
		Receipt:   "/usr/local/libexec/noctis/install.json",
		Plist:     "/Library/LaunchDaemons/info.c0nn3ct.noctis.broker.plist",
		Newsyslog: "/etc/newsyslog.d/noctis-broker.conf",
		State:     "/Library/Application Support/Noctis",
		Endpoint:  "/var/run/noctis/broker.sock",
		RunDir:    "/var/run/noctis",
		Log:       "/var/log/noctis-broker.log",
	}
	if l != want {
		t.Fatalf("layout = %+v", l)
	}
	if got := filepath.ToSlash(DarwinLayout("").VersionDir("1.7.0", "ba7816bf8f01")); got != "/usr/local/libexec/noctis/1.7.0-ba7816bf8f01" {
		t.Errorf("version dir = %q", got)
	}
	r := slashed(DarwinLayout("/tmp/x"))
	if r.Root != "/tmp/x" || r.Plist != "/tmp/x/Library/LaunchDaemons/info.c0nn3ct.noctis.broker.plist" || r.State != "/tmp/x/Library/Application Support/Noctis" {
		t.Errorf("rooted layout = %+v", r)
	}
	if Label != "info.c0nn3ct.noctis.broker" {
		t.Errorf("label = %q", Label)
	}
}

func TestReceiptRoundTripAndMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "install.json")
	got, err := LoadReceipt(p)
	if err != nil || got != nil {
		t.Fatalf("missing receipt = %+v (%v)", got, err)
	}
	in := Receipt{Version: "1.7.0", Build: "ba7816bf8f01", Dir: "/usr/local/libexec/noctis/1.7.0-ba7816bf8f01",
		BrokerSHA256: "aa", CoreSHA256: "bb", CoreVersion: "1.13.13", GID: 380, GroupCreated: true,
		Owners: Owners{"501", "502"}, Installed: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)}
	if err := in.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err = LoadReceipt(p)
	if err != nil || got == nil || got.Dir != in.Dir || got.GID != 380 || !got.GroupCreated || len(got.Owners) != 2 || !got.Installed.Equal(in.Installed) {
		t.Fatalf("receipt = %+v (%v)", got, err)
	}
	fi, _ := os.Stat(p)
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 { // Windows: the libexec descriptor (winsvc_test.go)
		t.Errorf("receipt mode %v", fi.Mode().Perm())
	}
	if err := os.WriteFile(p, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReceipt(p); err == nil {
		t.Error("a broken receipt read as fine")
	}
}

func TestQualifiedCore(t *testing.T) {
	if !QualifiedCore("1.13.13") || QualifiedCore("1.13.21") || QualifiedCore("") {
		t.Error("qualified cores drifted")
	}
}

// A test binary's moved root reaches every path, once.
func TestDarwinLayoutFollowsAMovedSystemRoot(t *testing.T) {
	privileged.SetSystemRootForTests("/sandbox")
	t.Cleanup(func() { privileged.SetSystemRootForTests("") })
	lay := slashed(DarwinLayout(""))
	if lay.Plist != "/sandbox/Library/LaunchDaemons/"+Label+".plist" || lay.Endpoint != "/sandbox/var/run/noctis/broker.sock" ||
		lay.State != "/sandbox/Library/Application Support/Noctis" {
		t.Fatalf("layout = %+v", lay)
	}
	if lay = slashed(DarwinLayout("/other")); lay.Endpoint != "/other/var/run/noctis/broker.sock" {
		t.Fatalf("explicit root: %+v", lay)
	}
}

func TestNetworkdDropInIsLinuxOnly(t *testing.T) {
	if got := LinuxLayout("").NetworkdDropIn; got != "/etc/systemd/networkd.conf.d/noctis.conf" {
		t.Errorf("linux drop-in = %q", got)
	}
	if got := DarwinLayout("").NetworkdDropIn; got != "" {
		t.Errorf("darwin drop-in = %q", got)
	}
}

// The uninstall removes RunDir whole, so it must be the endpoint's own
// directory and nothing above it; a pipe lives in no directory.
func TestRunDirIsTheEndpointsDirectory(t *testing.T) {
	if got := filepath.ToSlash(LinuxLayout("").RunDir); got != "/run/noctis" {
		t.Errorf("linux run dir = %q", got)
	}
	if got := filepath.ToSlash(DarwinLayout("").RunDir); got != "/var/run/noctis" {
		t.Errorf("darwin run dir = %q", got)
	}
	if got := WindowsLayout("").RunDir; got != "" {
		t.Errorf("windows run dir = %q", got)
	}
}
