package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// The broker's unit starts it before network-pre.target, so on an ordinarily
// booting linux machine no interface has a route yet when it loads the filter.
// Where something configures the network earlier than that (networking in the
// initramfs is the case met: a Linode Ubuntu image's dracut runs
// systemd-networkd before the root is mounted), there is a window at boot in
// which early system services can send before the filter holds. The broker
// cannot close it; it says so in its log and in its status, so `noctis doctor`
// can tell the user.

// Seams for the boot check, so it runs on any system in tests.
var (
	bootGOOS = tunGOOS
	// systemctl answers these at once; the bound keeps a stuck one from
	// delaying the filter at boot, the start it runs in front of.
	systemState  = func() string { return systemctlOut("is-system-running") }
	unitActive   = func(unit string) bool { return systemctlOut("is-active", unit) == "active" }
	readProcFile = os.ReadFile
)

func systemctlOut(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", args...).Output()
	return strings.TrimSpace(string(out))
}

// bootNetworkNotice is "" unless the machine is still booting and already has a
// default route: then it is the one line the log and the status carry.
func bootNetworkNotice() string {
	if bootGOOS != "linux" {
		return ""
	}
	switch systemState() {
	case "initializing", "starting":
	default:
		return "" // started by an install or by hand: the network is meant to be up
	}
	// A broker restarted after a crash while a slow unit keeps the system
	// starting comes back after network-pre.target, with the network up as
	// it should be.
	if unitActive("network-pre.target") {
		return ""
	}
	iface := defaultRouteIface()
	if iface == "" {
		return ""
	}
	return fmt.Sprintf("the network was already up when the broker started (%s had a default route): "+
		"something configures it before network-pre.target, as networking in the initramfs does; until the "+
		"filter loaded, early system services could reach the network", iface)
}

// defaultRouteIface names the interface of a default route the kernel already
// holds, v4 or v6, other than the loopback; "" when there is none.
func defaultRouteIface() string {
	if raw, err := readProcFile("/proc/net/route"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			// Iface Destination Gateway Flags RefCnt Use Metric Mask ...
			if len(f) >= 8 && f[0] != "lo" && f[1] == "00000000" && f[7] == "00000000" && flagUp(f[3]) {
				return f[0]
			}
		}
	}
	if raw, err := readProcFile("/proc/net/ipv6_route"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			// dest plen src splen nexthop metric refcnt use flags iface
			if len(f) >= 10 && f[9] != "lo" && f[1] == "00" && strings.Trim(f[0], "0") == "" && flagUp(f[8]) {
				return f[9]
			}
		}
	}
	return ""
}

// flagUp reads RTF_UP from a route's hex flags.
func flagUp(hex string) bool {
	var v uint64
	if _, err := fmt.Sscanf(hex, "%x", &v); err != nil {
		return false
	}
	return v&0x1 != 0
}
