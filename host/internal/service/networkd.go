package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// networkdDropInText is what the drop-in says. networkd reads it at start only.
const networkdDropInText = `# Written by noctis service install and removed by noctis service uninstall.
# systemd-networkd removes routing policy rules it does not own whenever it
# starts or reconfigures a link (netplan apply, networkctl reconfigure, an
# upgrade of systemd), and noctis's mode 3 routes through such rules: without
# this, any of those ends a mode 3 session.
[Network]
ManageForeignRoutingPolicyRules=no
`

// Networkd is what EnsureNetworkd did.
type Networkd struct {
	// State is "" (networkd is not running: nothing written), "kept" (the drop-in
	// was already in place), "restarted" (written, and networkd restarted to read
	// it) or "written" (written; networkd reads it at its next start).
	State string
	Path  string
	// Err is a write or a restart that failed. The install itself stands: only a
	// networkd restart or reconfigure during a session is left unguarded.
	Err error
}

// EnsureNetworkd puts the drop-in in place when systemd-networkd is running,
// and restarts networkd to read it when restart is true.
func EnsureNetworkd(sys System, lay Layout, restart bool) Networkd {
	if lay.NetworkdDropIn == "" {
		return Networkd{}
	}
	out, err := sys.Run("systemctl", "is-active", "systemd-networkd")
	if err != nil || strings.TrimSpace(string(out)) != "active" {
		return Networkd{}
	}
	path := lay.NetworkdDropIn
	if cur, err := os.ReadFile(path); err == nil && string(cur) == networkdDropInText {
		return Networkd{State: "kept", Path: path}
	}
	fail := func(err error) Networkd {
		return Networkd{Path: path, Err: fmt.Errorf("writing %s: %w", path, err)}
	}
	dir := filepath.Dir(path)
	if !lay.SkipOwnerCheck {
		if err := rootChain(dir); err != nil {
			return fail(err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(err)
	}
	if !lay.SkipOwnerCheck {
		if err := os.Lchown(dir, 0, 0); err != nil {
			return fail(err)
		}
		if err := rootOnly(dir); err != nil {
			return fail(err)
		}
	}
	if err := writeAtomic(path, []byte(networkdDropInText), 0o644); err != nil {
		return fail(err)
	}
	if !restart {
		return Networkd{State: "written", Path: path}
	}
	if _, err := sys.Run("systemctl", "restart", "systemd-networkd"); err != nil {
		return Networkd{State: "written", Path: path, Err: fmt.Errorf("systemctl restart systemd-networkd: %w", err)}
	}
	return Networkd{State: "restarted", Path: path}
}
