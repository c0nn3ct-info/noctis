//go:build !darwin && !linux && !windows

package tun

import (
	"net/netip"
	"os"
	"syscall"

	"noctis/internal/privileged"
)

// NewCapture has no capture core to run off darwin: Start reports
// ErrUnsupported and nothing is executed.
func NewCapture(string, string, int, int, string, RouteProbe, Starter) Capture {
	return unsupportedCapture{}
}

// No interface is the capture off darwin and linux.
var captureIfaceName = func(string) bool { return false }

// There is no capture core to sweep off darwin.
func psRunner() Runner { return nil }

// There is no ACL to read off darwin: VerifyCore refuses before it asks.
var lsRun Runner

// aclCheck still refuses off darwin and linux, as checkACL does without ls.
var aclCheck = checkACL

var (
	killPid  = func(int) {}
	pidAlive = func(int) bool { return false }
)

// NewGatewayPin has nothing to pin off darwin; nil pins none.
func NewGatewayPin() (PinFunc, UnpinFunc) { return nil, nil }

// NewGatewayRoute has no route to put back off darwin; nil does nothing.
func NewGatewayRoute() (FindGatewayRouteFunc, RestoreGatewayRouteFunc) { return nil, nil }

// NewResolverReader has no resolver list to read off darwin; nil reads none.
func NewResolverReader() func() ([]netip.Addr, error) { return nil }

// NewDNSOverrider has no system DNS to override off darwin; nil is none.
func NewDNSOverrider() (DNSApplyFunc, DNSRestoreFunc) { return nil, nil }

// NewDNSWanter is nil: there is no overrider off darwin and linux.
func NewDNSWanter() func() (DNSOverride, error) { return nil }

// NewDNSFlusher has no resolver cache to flush off darwin; nil is no flush.
func NewDNSFlusher() func() error { return nil }

// NewRouteProbe has no routing table to read off darwin.
func NewRouteProbe() RouteProbe { return unsupportedProbe{} }

// The sweep's reader is ps's form, unused: psRunner is nil here.
var (
	psArgs    = unixPSArgs
	orphansIn = psOrphans
)

// procAlive is whether the process still answers signal 0.
func procAlive(p *os.Process) bool { return p.Signal(syscall.Signal(0)) == nil }

// signalGroup signals the process alone; the group form is darwin's.
func signalGroup(p *os.Process, sig syscall.Signal) { _ = p.Signal(sig) }

// sweepGroup has no group to sweep off darwin.
func sweepGroup(*os.Process) {}

func lstatCore(string) (CoreInfo, error) { return CoreInfo{}, privileged.ErrUnsupported }

func fstatCore(*os.File) (CoreInfo, error) { return CoreInfo{}, privileged.ErrUnsupported }

func openNoFollow(string) (*os.File, error) { return nil, privileged.ErrUnsupported }

// EnsureCaptureDir has no capture directory to prepare off darwin and linux.
func EnsureCaptureDir(string, int) error { return privileged.ErrUnsupported }

// NewSystemFilter is the unsupported filter off darwin and linux.
func NewSystemFilter() PF { return NewPF(nil) }

// NewSystemFilterFor ignores the core path: there is no filter to give it.
func NewSystemFilterFor(string) PF { return NewSystemFilter() }

// NewFilterWatcher is nil off darwin and linux.
func NewFilterWatcher() func(stop <-chan struct{}) <-chan struct{} { return nil }

// NewRoutesCleaner is nil off darwin and linux.
func NewRoutesCleaner() func() error { return nil }

// NewSystemReplyRule is nil off darwin and linux.
func NewSystemReplyRule() func() error { return nil }

// NewSystemConntrackKeeper is nil off darwin and linux.
func NewSystemConntrackKeeper() *ConntrackKeeper { return nil }

// NewBootID has no boot identity to read off darwin and linux, so no takeover.
func NewBootID() func() string { return nil }
