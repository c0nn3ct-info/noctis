package tun

import (
	"errors"
	"net/netip"
)

// What the Windows network helpers (winnet_windows.go) report, kept free of
// x/sys/windows so the logic over it is tested on any OS.

// errNoInterface is what a lookup of an interface alias or LUID returns when no
// such interface exists (any more).
var errNoInterface = errors.New("no such network interface")

// netAdapter is one adapter as GetAdaptersAddresses reports it.
type netAdapter struct {
	// Name is the adapter's GUID name; Alias is the friendly name an interface
	// is known by (ConvertInterfaceAliasToLuid's alias).
	Name, Alias, Description string
	LUID                     uint64
	// Type is the IANA ifType (24 is software loopback, 53 a virtual adapter).
	Type          uint32
	Index, Index6 uint32
	MTU           uint32
	Up            bool
	// NotPresent is OperStatus IfOperStatusNotPresent: the adapter's device
	// is not there. (A Wintun adapter whose core was killed reads as down, not
	// as this; see adapterPresent.)
	NotPresent bool
	// Gateway is whether the adapter has a default gateway: an adapter without
	// one leads nowhere past its own link.
	Gateway bool
	Addrs   []netip.Prefix
	// MAC is the adapter's physical address (PhysicalAddress) as
	// net.HardwareAddr prints it; "" when it has none.
	MAC string
}

// The MIB_TCP_STATE values KillStates reads.
const (
	tcpListen      = 2
	tcpSynSent     = 3
	tcpEstablished = 5
)

// tcpRow is one IPv4 TCP connection of the system's table.
type tcpRow struct {
	State         uint32
	Local, Remote netip.AddrPort
	PID           uint32
}
