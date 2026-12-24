package tun

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// captureIfaceName: on linux the capture has the fixed name CaptureIface.
var captureIfaceName = func(n string) bool { return n == CaptureIface }

// lchown never follows a link; a seam so a test can see what it is asked.
var lchown = os.Lchown

// NewCapture supervises the core at binary, run as the system user uid with
// gid as its only group and just CAP_NET_ADMIN and CAP_NET_RAW (ambient, so
// they survive the exec): enough for the TUN, auto_route and strict_route
// without root. Start hands dir and the config to that user first, and refuses
// uid 0. The core gets a process group of its own, so a signal reaches
// whatever it spawns.
func NewCapture(binary, digest string, uid, gid int, dir string, probe RouteProbe, start Starter) Capture {
	if probe == nil {
		probe = NewRouteProbe()
	}
	c := newCapture(binary, digest, uid, gid, dir, probe, start, func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential:  &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{uint32(gid)}},
			AmbientCaps: []uintptr{unix.CAP_NET_ADMIN, unix.CAP_NET_RAW},
			Setpgid:     true,
		}
	})
	c.refuseRoot = true
	c.own = func(p string) error { return lchown(p, uid, gid) }
	return c
}

// psCandidates are where distributions put ps (procps-ng takes the same -axww -o flags as BSD ps).
var psCandidates = []string{"/usr/bin/ps", "/bin/ps"}

// psRunner lists processes for the orphan sweep.
func psRunner() Runner {
	if p := firstExecutable(psCandidates); p != "" {
		return execRunner(p)
	}
	return nil
}

// lsRun is unused on linux (checkACL is the macOS ls reader); linux reads ACLs with aclCheck.
var lsRun Runner

// lgetxattr is a seam over unix.Lgetxattr, so a test can produce the errors a filesystem gives.
var lgetxattr = unix.Lgetxattr

// aclCheck refuses path when it carries a POSIX access ACL (system.posix_acl_access): an ACL can grant a
// write the mode bits deny. A filesystem without ACL support has none to grant.
var aclCheck = xattrACL

func xattrACL(path string) error {
	n, err := lgetxattr(path, "system.posix_acl_access", nil)
	switch {
	case err == nil && n > 0:
		return fmt.Errorf("core: %s carries an access control list", path)
	case err == nil,
		errors.Is(err, unix.ENODATA),
		errors.Is(err, unix.ENOTSUP),
		errors.Is(err, unix.EOPNOTSUPP):
		return nil
	}
	return fmt.Errorf("core: reading the access control list of %s: %w", path, err)
}

// NewGatewayPin is not needed on linux (spike L2).
func NewGatewayPin() (PinFunc, UnpinFunc) { return nil, nil }

// NewGatewayRoute has no route to put back: the capture replaces none here.
func NewGatewayRoute() (FindGatewayRouteFunc, RestoreGatewayRouteFunc) { return nil, nil }

// NewResolverReader is not needed on linux (spike L2).
func NewResolverReader() func() ([]netip.Addr, error) { return nil }

// linuxResolvedEnv is the real resolvectl, systemctl and /etc/resolv.conf; a nil Runner is a tool this machine lacks.
func linuxResolvedEnv() ResolvedEnv {
	env := ResolvedEnv{Readlink: os.Readlink, ReadFile: os.ReadFile}
	if p := firstExecutable([]string{"/usr/bin/resolvectl", "/bin/resolvectl"}); p != "" {
		env.Resolvectl = execRunner(p)
	}
	if p := firstExecutable([]string{"/usr/bin/systemctl", "/bin/systemctl"}); p != "" {
		env.Systemctl = execRunner(p)
	}
	return env
}

// NewDNSOverrider points systemd-resolved's capture link at the capture.
func NewDNSOverrider() (DNSApplyFunc, DNSRestoreFunc) { return ResolvedOverrider(linuxResolvedEnv()) }

// NewDNSFlusher empties resolved's cache when it runs.
func NewDNSFlusher() func() error { return ResolvedFlusher(linuxResolvedEnv()) }

// NewDNSWanter selects the override: only when resolved runs the machine's DNS.
func NewDNSWanter() func() (DNSOverride, error) {
	return func() (DNSOverride, error) { return DetectDNS(linuxResolvedEnv()) }
}

// NewRouteProbe reads the routes through ip -j.
func NewRouteProbe() RouteProbe {
	if p := firstExecutable([]string{"/usr/sbin/ip", "/usr/bin/ip", "/sbin/ip"}); p != "" {
		return NewIPProbe(execRunner(p))
	}
	return unsupportedProbe{}
}

// NewSystemFilter is the nftables filter.
func NewSystemFilter() PF { return NewNFT(NFTRunner()) }

// NewSystemFilterFor is NewSystemFilter: nftables lets the core out by its gid, not its path.
func NewSystemFilterFor(string) PF { return NewSystemFilter() }

// NewFilterWatcher reports changes to the nft ruleset through nft monitor.
func NewFilterWatcher() func(stop <-chan struct{}) <-chan struct{} { return NewNFTWatcher(NFTMonitor) }

// NewRoutesCleaner removes the policy rules a killed core left, through ip.
func NewRoutesCleaner() func() error {
	p := firstExecutable([]string{"/usr/sbin/ip", "/usr/bin/ip", "/sbin/ip"})
	if p == "" {
		return func() error { return errors.New("ip is not installed") }
	}
	return NewRouteCleaner(execRunner(p))
}

// NewSystemReplyRule adds the IPv6 reply rule through ip.
func NewSystemReplyRule() func() error {
	p := firstExecutable([]string{"/usr/sbin/ip", "/usr/bin/ip", "/sbin/ip"})
	if p == "" {
		return func() error { return errors.New("ip is not installed") }
	}
	return NewReplyRule(execRunner(p))
}

// NewSystemConntrackKeeper keeps connection tracking on through nft while the broker runs.
func NewSystemConntrackKeeper() *ConntrackKeeper { return NewConntrackKeeper(NFTRunner()) }

// NewBootID reads the kernel's boot identity; "" when it cannot be read.
func NewBootID() func() string {
	return func() string {
		b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
}
