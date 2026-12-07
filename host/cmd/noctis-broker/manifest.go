package main

import (
	"fmt"
	"strconv"
	"strings"

	"noctis/internal/service"
)

// The service definitions an installer places. Generating them is this
// program's job because it is the thing being described: the arguments below
// are the ones it will actually be started with, so a manifest cannot drift
// from the flags it names.
//
// Placing the file, loading it and starting the service still need root and a
// real machine; what is settled here is only the text.

// manifestInput is everything a definition needs to name.
type manifestInput struct {
	// Program is where the installer puts this binary. It is absolute in both
	// forms: launchd and systemd both resolve nothing for a system service.
	Program  string
	Endpoint string
	State    string
	// Owners are uids for launchd and systemd, SIDs for a Windows service.
	Owners []string
	// TUN is mode 3's flags, written only when the installer gives them.
	TUN tunFlags
}

// manifestKinds are the definitions that can be generated, and the OS each is
// for, so a manifest cross-generated from another machine gets that platform's
// paths rather than the host's.
var manifestKinds = map[string]string{"launchd": "darwin", "systemd": "linux", "windows-service": "windows"}

// serviceLabel is the reverse-DNS name launchd knows the service by, and the
// stem of the systemd unit.
const serviceLabel = service.Label

// manifest renders one service definition.
func manifest(kind string, in manifestInput) (string, error) {
	switch kind {
	case "launchd":
		return launchdPlist(in), nil
	case "systemd":
		return systemdUnit(in), nil
	case "windows-service":
		return windowsService(in) + "\n", nil
	}
	return "", fmt.Errorf("manifest %q is not launchd, systemd or windows-service", kind)
}

// args is the command line the definition starts this program with.
func (in manifestInput) args() []string {
	out := []string{"--endpoint", in.Endpoint, "--state", in.State}
	for _, o := range in.Owners {
		out = append(out, "--owner", o)
	}
	if in.TUN.enabled() {
		// Windows has no gateway gid (tunFlags.validate).
		if in.TUN.GID != 0 {
			out = append(out, "--gateway-gid", strconv.Itoa(in.TUN.GID))
		}
		out = append(out, "--capture-core", in.TUN.Core, "--capture-digest", in.TUN.Digest)
		if in.TUN.UID > 0 {
			out = append(out, "--capture-uid", strconv.Itoa(in.TUN.UID))
		}
	}
	return out
}

// launchdPlist is a root-owned LaunchDaemon. It is a daemon and not an agent
// because the scopes it leases are the machine's, not one login session's, and
// it must be there before anyone logs in.
func launchdPlist(in manifestInput) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>" + serviceLabel + "</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{in.Program}, in.args()...) {
		b.WriteString("\t\t<string>" + plistEscape(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	// Restart unless it exited cleanly: a service that refused its own state
	// directory would otherwise be restarted forever against a problem no
	// restart fixes.
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	b.WriteString("\t<key>ProcessType</key>\n\t<string>Background</string>\n")
	b.WriteString("\t<key>StandardOutPath</key>\n\t<string>/var/log/noctis-broker.log</string>\n")
	b.WriteString("\t<key>StandardErrorPath</key>\n\t<string>/var/log/noctis-broker.log</string>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// systemdUnit is a system unit, run as root. Not as a dedicated service user:
// every client checks that the socket and its directory belong to root before
// it will speak to them, so a service running as anyone else would be refused
// by the very clients it exists for.
//
// The directory directives are not convenience. RuntimeDirectory gives /run
// noctis owned by root and unwritable by anyone else, and StateDirectory does
// the same for the journal at 0700 — which is exactly what the endpoint check
// and the startup state check demand, so a machine set up by this unit passes
// them by construction.
func systemdUnit(in manifestInput) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=noctis privileged component\n")
	// Fail-closed boot needs the broker ahead of network setup. Drop the
	// default ordering and pull in network-pre so that ordering takes effect.
	// Wait for local state and any nftables restore before applying rules.
	// Restore the shutdown ordering normally supplied by default dependencies.
	b.WriteString("DefaultDependencies=no\n")
	b.WriteString("After=local-fs.target sysinit.target nftables.service\n")
	b.WriteString("Before=network-pre.target shutdown.target\n")
	b.WriteString("Wants=network-pre.target\n")
	b.WriteString("Conflicts=shutdown.target\n\n")

	b.WriteString("[Service]\n")
	// Hold network-pre.target until startup recovery has had a chance to
	// restore the journaled filter, even when the tools are slow at boot.
	b.WriteString("Type=notify\n")
	b.WriteString("NotifyAccess=main\n")
	// Past 60 s systemd fails the start and network-pre.target proceeds. A
	// filter that cannot be loaded cannot hold traffic anyway, so this residual
	// is accepted; the broker's log says why READY=1 was withheld.
	b.WriteString("TimeoutStartSec=60\n")
	b.WriteString("ExecStart=" + shellJoin(append([]string{in.Program}, in.args()...)) + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	// Keeps systemd from killing the capture core in the middle of the broker's
	// own orderly shutdown or recovery. The broker's Shutdown stops the core; a
	// core a crashed broker left is swept at the next start.
	b.WriteString("KillMode=process\n\n")

	b.WriteString("RuntimeDirectory=noctis\n")
	b.WriteString("RuntimeDirectoryMode=0755\n")
	// The capture directory lives in /run/noctis and must survive a broker
	// restart: the next start sweeps a core a crashed broker left from it.
	b.WriteString("RuntimeDirectoryPreserve=restart\n")
	b.WriteString("StateDirectory=noctis\n")
	b.WriteString("StateDirectoryMode=0700\n\n")

	// The narrowest set the work is known to need, checked against a real
	// machine in Task 13; anything beyond it is added only against a test that
	// fails without it (§4.4). The broker is root, so the bounding set is what
	// limits it and no ambient set is granted. NET_ADMIN and NET_RAW: nft,
	// routes and the core's own ambient set. SETUID, SETGID and SETPCAP: start
	// the core as noctis-gw with ambient capabilities. CHOWN and FOWNER: hand it
	// the capture directory. DAC_OVERRIDE: root writes and removes the capture
	// config in the directory it handed to the core's user (measured on Arch
	// 2026-12-05). KILL: sweep a left-over core of another uid.
	b.WriteString("CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW CAP_SETUID CAP_SETGID CAP_SETPCAP CAP_CHOWN CAP_FOWNER CAP_DAC_OVERRIDE CAP_KILL\n")
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("ProtectSystem=strict\n")
	b.WriteString("ProtectHome=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	b.WriteString("ProtectKernelModules=yes\n")
	b.WriteString("RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6\n\n")

	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// windowsService is the command line the SCM starts the service with: the
// definition the installer places, and the whole of it, since the SCM keeps a
// service's program and arguments as one string. The rest of the service's
// configuration (start at boot, LocalSystem, recovery) is the installer's
// (service.WindowsPlatform). Each word is quoted as windows.EscapeArg does, so
// the process splits it back into exactly these arguments.
func windowsService(in manifestInput) string {
	return service.WindowsCommandLine(append([]string{in.Program}, in.args()...))
}

// plistEscape makes a string safe inside a plist element. Paths are the only
// values that reach it, but a path may hold an ampersand.
func plistEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// shellJoin renders an ExecStart line. systemd splits on whitespace unless a
// word is quoted, so a path with a space in it has to be.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"") {
			a = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
