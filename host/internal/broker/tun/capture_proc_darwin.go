package tun

import (
	"net/netip"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	routePath    = "/sbin/route"
	ifconfigPath = "/sbin/ifconfig"
	psPath       = "/bin/ps"
	lsPath       = "/bin/ls"

	dscacheutilPath = "/usr/bin/dscacheutil"
	killallPath     = "/usr/bin/killall"
	scutilPath      = "/usr/sbin/scutil"
)

// NewGatewayPin is the scoped-route pin over route(8).
func NewGatewayPin() (PinFunc, UnpinFunc) { return GatewayPin(execRunner(routePath)) }

// NewGatewayRoute reads and restores the system's route to the gateway over route(8).
func NewGatewayRoute() (FindGatewayRouteFunc, RestoreGatewayRouteFunc) {
	return SystemGatewayRoute(execRunner(routePath))
}

// NewResolverReader reads the system's resolvers with `scutil --dns`.
func NewResolverReader() func() ([]netip.Addr, error) {
	return ResolverReader(execRunner(scutilPath))
}

// NewDNSOverrider is the system DNS override over scutil.
func NewDNSOverrider() (DNSApplyFunc, DNSRestoreFunc) { return DNSOverrider(execRunner(scutilPath)) }

// NewDNSWanter is nil on darwin: the Manager's default, WantedDNSOverride.
func NewDNSWanter() func() (DNSOverride, error) { return nil }

// NewDNSFlusher is the resolver-cache flush the Manager runs with every capture.
func NewDNSFlusher() func() error {
	return dnsFlusher(execRunner(dscacheutilPath), execRunner(killallPath))
}

// psRunner lists processes for the orphan sweep.
func psRunner() Runner { return execRunner(psPath) }

// lsRun lists an entry's ACL for VerifyCore (checkACL); a seam, since a test
// cannot make root's files carry one.
var lsRun = execRunner(lsPath)

// aclCheck is what VerifyCore asks of each directory and the binary.
var aclCheck = checkACL

// NewCapture supervises the core at binary, run as root under the gateway gid
// with its config in dir, a directory under the broker's protected state directory. Start
// verifies the binary against digest (VerifyCore) immediately before it runs
// it. A nil probe is the real route and ifconfig; a nil start is
// (*exec.Cmd).Start.
//
// uid is ignored: the core runs as uid 0 with the gateway gid as its only group: pf passes
// that gid out of the physical interfaces, and NoSetGroups keeps the broker's
// own supplementary groups (root's, wheel among them) off the child. It gets a
// process group of its own, so a signal reaches whatever it spawns.
//
// That group is also why launchd does not reap the core when the broker's job
// ends: launchd kills the job's group, and the core is outside it. The broker
// stops the core itself on shutdown (Manager.Shutdown), and a restarted broker
// sweeps any core a crash left before it trusts the machine (Manager.Recover).
func NewCapture(binary, digest string, uid, gid int, dir string, probe RouteProbe, start Starter) Capture {
	if probe == nil {
		probe = NewRouteProbe()
	}
	return newCapture(binary, digest, uid, gid, dir, probe, start, func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{Uid: 0, Gid: uint32(gid), NoSetGroups: true},
			Setpgid:    true,
		}
	})
}

// captureIfaceName: the capture is a utunN.
var captureIfaceName = utunName.MatchString

// NewRouteProbe is the RouteProbe over the system's route and ifconfig.
func NewRouteProbe() RouteProbe {
	return routeProbe{route: execRunner(routePath), ifconfig: execRunner(ifconfigPath)}
}

// NewSystemFilter is the pf filter.
func NewSystemFilter() PF { return NewPF(nil) }

// NewSystemFilterFor is NewSystemFilter: pf lets the core out by its gid, not its path.
func NewSystemFilterFor(string) PF { return NewSystemFilter() }

// NewFilterWatcher is nil on darwin: pf has no change feed the Manager reads.
func NewFilterWatcher() func(stop <-chan struct{}) <-chan struct{} { return nil }

// NewRoutesCleaner is nil on darwin: the core leaves no policy rules.
func NewRoutesCleaner() func() error { return nil }

// NewSystemReplyRule is nil on darwin: pf has no reverse-path filter to satisfy.
func NewSystemReplyRule() func() error { return nil }

// NewSystemConntrackKeeper is nil on darwin: pf tracks its own states.
func NewSystemConntrackKeeper() *ConntrackKeeper { return nil }

// NewBootID reads the kernel's boot identity; "" when it cannot be read.
func NewBootID() func() string {
	return func() string {
		id, err := unix.Sysctl("kern.bootsessionuuid")
		if err != nil {
			return ""
		}
		return id
	}
}
