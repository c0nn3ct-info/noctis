package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var sample = manifestInput{
	Program:  "/usr/local/libexec/noctis-broker",
	Endpoint: "/run/noctis/broker.sock",
	State:    "/var/lib/noctis",
	Owners:   []string{"1000", "1001"},
}

// The unit's own directives are what make the machine pass the checks the
// service and its clients apply, so they are asserted rather than eyeballed.
func TestManifestSystemdUnit(t *testing.T) {
	got, err := manifest("systemd", sample)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`[Unit]
Description=noctis privileged component
DefaultDependencies=no
After=local-fs.target sysinit.target nftables.service
Before=network-pre.target shutdown.target
Wants=network-pre.target
Conflicts=shutdown.target

[Service]
Type=notify
NotifyAccess=main
TimeoutStartSec=60
`, "[Install]",
		"ExecStart=/usr/local/libexec/noctis-broker --endpoint /run/noctis/broker.sock --state /var/lib/noctis --owner 1000 --owner 1001",
		// RuntimeDirectory makes /run/noctis root's and unwritable by others,
		// which is exactly what a client's endpoint check demands; StateDirectory
		// does the same for the journal the startup check reads.
		"RuntimeDirectory=noctis", "RuntimeDirectoryMode=0755",
		"StateDirectory=noctis", "StateDirectoryMode=0700",
		"RuntimeDirectoryPreserve=restart\n",
		"CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW CAP_SETUID CAP_SETGID CAP_SETPCAP CAP_CHOWN CAP_FOWNER CAP_DAC_OVERRIDE CAP_KILL\n",
		"NoNewPrivileges=yes",
		"Restart=on-failure\nRestartSec=2\nKillMode=process\n", "WantedBy=multi-user.target",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit is missing %q:\n%s", want, got)
		}
	}
	// It runs as root. A dedicated service user would own the socket, and every
	// client would then refuse it.
	if strings.Contains(got, "AmbientCapabilities") {
		t.Errorf("the unit grants ambient capabilities:\n%s", got)
	}
	if strings.Contains(got, "User=") {
		t.Errorf("the unit names a service user:\n%s", got)
	}
	// The runtime directory the unit makes is the one the endpoint sits in.
	if !strings.HasPrefix(sample.Endpoint, "/run/noctis/") {
		t.Errorf("RuntimeDirectory=noctis does not hold %s", sample.Endpoint)
	}
}

// A path with a space in it has to survive systemd's own splitting.
func TestSystemdQuotesSpaces(t *testing.T) {
	in := sample
	in.State = "/var/lib/no ctis"
	got, err := manifest("systemd", in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `--state "/var/lib/no ctis"`) {
		t.Errorf("a path with a space was not quoted:\n%s", got)
	}
}

func TestLaunchdPlist(t *testing.T) {
	in := sample
	in.Endpoint, in.State = "/var/run/noctis/broker.sock", "/Library/Application Support/Noctis"
	got, err := manifest("launchd", in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>Label</key>", serviceLabel, "<key>RunAtLoad</key>",
		"<key>SuccessfulExit</key>", "<string>--owner</string>", "<string>1001</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plist is missing %q:\n%s", want, got)
		}
	}
	// A daemon, not an agent: the scopes it leases are the machine's, and it has
	// to be there before anyone logs in. An agent plist would have no such key,
	// so the check is that the label is not one.
	if strings.Contains(got, "LimitLoadToSessionType") {
		t.Errorf("the plist is an agent's:\n%s", got)
	}
}

// plutil is macOS's own parser. Where it exists, the plist is proved to be a
// plist and to carry the argv intended, rather than merely to look like one.
func TestLaunchdPlistParses(t *testing.T) {
	if _, err := exec.LookPath("plutil"); err != nil {
		t.Skip("no plutil on this machine")
	}
	in := sample
	in.State = "/Library/Application Support/Noctis" // a path with a space
	text, err := manifest("launchd", in)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "broker.plist")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("plutil", "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil rejected the plist: %v\n%s\n%s", err, out, text)
	}
	out, err := exec.Command("plutil", "-extract", "ProgramArguments", "json", "-o", "-", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	if err := json.Unmarshal(out, &argv); err != nil {
		t.Fatal(err)
	}
	want := append([]string{in.Program}, in.args()...)
	if len(argv) != len(want) {
		t.Fatalf("argv = %v, want %v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Errorf("argv[%d] = %q, want %q", i, argv[i], want[i])
		}
	}
}

// An ampersand in a path would otherwise end the XML element it sits in.
func TestPlistEscapes(t *testing.T) {
	in := sample
	in.Program = "/opt/a&b/noctis-broker"
	got, err := manifest("launchd", in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "/opt/a&amp;b/noctis-broker") {
		t.Errorf("an ampersand was not escaped:\n%s", got)
	}
	if strings.Contains(got, "/opt/a&b/") {
		t.Errorf("a raw ampersand survived:\n%s", got)
	}
}

func TestManifestUnknownKind(t *testing.T) {
	if _, err := manifest("upstart", sample); err == nil {
		t.Error("an unknown manifest kind was rendered")
	}
}

// The command takes the target platform's paths, not the host's, so a manifest
// can be generated from any machine for any of them.
func TestManifestCommandUsesTheTargetsPaths(t *testing.T) {
	pinDarwinBroker(t)
	var out, errw strings.Builder
	if err := run([]string{"--manifest", "systemd", "--owner", "1000"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "/run/noctis/broker.sock") || !strings.Contains(out.String(), "/var/lib/noctis") {
		t.Errorf("a systemd manifest did not take linux paths:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"--manifest", "launchd", "--owner", "501"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "/var/run/noctis/broker.sock") || !strings.Contains(out.String(), "/Library/Application Support/Noctis") {
		t.Errorf("a launchd manifest did not take darwin paths:\n%s", out.String())
	}
	// An explicit path is honoured over the target's default.
	out.Reset()
	if err := run([]string{"--manifest", "systemd", "--owner", "1000", "--state", "/srv/noctis", "--endpoint", "/tmp/b.sock", "--program", "/opt/nb"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/srv/noctis", "/tmp/b.sock", "/opt/nb"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("an explicit %q was not used:\n%s", want, out.String())
		}
	}
}

// A manifest describes a machine not yet set up, so it checks no paths — but it
// must still name who may drive the service, and a kind it knows.
func TestManifestCommandRefusals(t *testing.T) {
	var out, errw strings.Builder
	if err := run([]string{"--manifest", "systemd"}, &out, &errw); err == nil || !strings.Contains(err.Error(), "no --owner") {
		t.Errorf("a manifest with no owner: %v", err)
	}
	if err := run([]string{"--manifest", "sysvinit", "--owner", "0"}, &out, &errw); err == nil || !strings.Contains(err.Error(), "not launchd, systemd or windows-service") {
		t.Errorf("an unknown kind: %v", err)
	}
	// The state directory is not checked: it is what the installer will create.
	out.Reset()
	if err := run([]string{"--manifest", "systemd", "--owner", "1000", "--state", "/does/not/exist"}, &out, &errw); err != nil {
		t.Errorf("a manifest checked a path it only names: %v", err)
	}
}

// The capture core's uid is part of the command line on linux, and absent where
// there is none.
func TestManifestCarriesCaptureUID(t *testing.T) {
	in := sample
	in.TUN = tunFlags{GID: 959, UID: 960, Core: "/opt/n/sing-box", Digest: digest}
	unit, err := manifest("systemd", in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unit, "--capture-digest "+digest+" --capture-uid 960\n") {
		t.Errorf("unit:\n%s", unit)
	}
	in.TUN.UID = 0
	plist, _ := manifest("launchd", in)
	if strings.Contains(plist, "--capture-uid") {
		t.Errorf("plist names a capture uid:\n%s", plist)
	}
}
