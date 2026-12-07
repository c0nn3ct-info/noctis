package tun

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// iphlpapi helpers the filter and the route probe share. The calls x/sys does
// not wrap are lazy procs.
var (
	modIphlpapi                     = windows.NewLazySystemDLL("iphlpapi.dll")
	procConvertInterfaceAliasToLuid = modIphlpapi.NewProc("ConvertInterfaceAliasToLuid")
	procConvertInterfaceLuidToAlias = modIphlpapi.NewProc("ConvertInterfaceLuidToAlias")
	procGetExtendedTcpTable         = modIphlpapi.NewProc("GetExtendedTcpTable")
	procSetTcpEntry                 = modIphlpapi.NewProc("SetTcpEntry")
)

// noInterface maps the codes the conversions return for an alias or LUID no
// interface has to errNoInterface. The documentation names only
// ERROR_INVALID_PARAMETER for an invalid alias or LUID; the others are what
// "not found" is elsewhere in iphlpapi.
func noInterface(code windows.Errno) error {
	switch code {
	case windows.ERROR_INVALID_PARAMETER, windows.ERROR_FILE_NOT_FOUND, windows.ERROR_NOT_FOUND:
		return errNoInterface
	}
	return code
}

// aliasToLUID is ConvertInterfaceAliasToLuid.
func aliasToLUID(alias string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(alias)
	if err != nil {
		return 0, err
	}
	var luid uint64
	r, _, _ := procConvertInterfaceAliasToLuid.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&luid)))
	if r != 0 {
		return 0, fmt.Errorf("interface %q: %w", alias, noInterface(windows.Errno(r)))
	}
	return luid, nil
}

// luidToAlias is ConvertInterfaceLuidToAlias.
func luidToAlias(luid uint64) (string, error) {
	// NDIS_IF_MAX_STRING_SIZE + 1 characters.
	var buf [257]uint16
	r, _, _ := procConvertInterfaceLuidToAlias.Call(uintptr(unsafe.Pointer(&luid)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r != 0 {
		return "", fmt.Errorf("interface %d: %w", luid, noInterface(windows.Errno(r)))
	}
	return windows.UTF16ToString(buf[:]), nil
}

// listAdapters is GetAdaptersAddresses for both families, all interfaces, with
// their gateways.
func listAdapters() ([]netAdapter, error) {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_INCLUDE_ALL_INTERFACES |
		windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(16 << 10)
	var buf []byte
	for range 4 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			return nil, fmt.Errorf("GetAdaptersAddresses: %w", err)
		}
		buf = nil
	}
	if buf == nil {
		return nil, errors.New("GetAdaptersAddresses: the table kept growing")
	}
	var out []netAdapter
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		na := netAdapter{
			Name:        windows.BytePtrToString(a.AdapterName),
			Alias:       windows.UTF16PtrToString(a.FriendlyName),
			Description: windows.UTF16PtrToString(a.Description),
			LUID:        a.Luid,
			Type:        a.IfType,
			Index:       a.IfIndex,
			Index6:      a.Ipv6IfIndex,
			MTU:         a.Mtu,
			Up:          a.OperStatus == windows.IfOperStatusUp,
			NotPresent:  a.OperStatus == windows.IfOperStatusNotPresent,
			Gateway:     a.FirstGatewayAddress != nil,
		}
		if n := a.PhysicalAddressLength; n > 0 && int(n) <= len(a.PhysicalAddress) {
			na.MAC = net.HardwareAddr(a.PhysicalAddress[:n]).String()
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			ip, ok := netip.AddrFromSlice(u.Address.IP())
			if !ok {
				continue
			}
			na.Addrs = append(na.Addrs, netip.PrefixFrom(ip.Unmap(), int(u.OnLinkPrefixLength)))
		}
		out = append(out, na)
	}
	return out, nil
}

// mibTCPRow is MIB_TCPROW: the addresses and ports are in network order in
// the low bytes of each DWORD, so they are read and written as bytes.
type mibTCPRow struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
}

func (r *mibTCPRow) addrPort(addr, port *uint32) netip.AddrPort {
	a := *(*[4]byte)(unsafe.Pointer(addr))
	p := *(*[2]byte)(unsafe.Pointer(port))
	return netip.AddrPortFrom(netip.AddrFrom4(a), uint16(p[0])<<8|uint16(p[1]))
}

func putAddrPort(addr, port *uint32, ap netip.AddrPort) {
	*(*[4]byte)(unsafe.Pointer(addr)) = ap.Addr().As4()
	*(*[2]byte)(unsafe.Pointer(port)) = [2]byte{byte(ap.Port() >> 8), byte(ap.Port())}
}

// tcp4Table is GetExtendedTcpTable(TCP_TABLE_OWNER_PID_ALL, AF_INET).
func tcp4Table() ([]tcpRow, error) {
	const tcpTableOwnerPIDAll = 5
	size := uint32(16 << 10)
	var buf []byte
	for range 4 {
		buf = make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0,
			windows.AF_INET, tcpTableOwnerPIDAll, 0)
		if r == 0 {
			break
		}
		if windows.Errno(r) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil, fmt.Errorf("GetExtendedTcpTable: %w", windows.Errno(r))
		}
		buf = nil
	}
	if buf == nil {
		return nil, errors.New("GetExtendedTcpTable: the table kept growing")
	}
	// MIB_TCPTABLE_OWNER_PID: a DWORD count, then MIB_TCPROW_OWNER_PID rows (a
	// MIB_TCPROW followed by the owning pid).
	type ownerRow struct {
		mibTCPRow
		PID uint32
	}
	n := *(*uint32)(unsafe.Pointer(&buf[0]))
	rowSize := unsafe.Sizeof(ownerRow{})
	if uintptr(n)*rowSize+4 > uintptr(len(buf)) {
		return nil, errors.New("GetExtendedTcpTable: a short table")
	}
	out := make([]tcpRow, 0, n)
	for i := uintptr(0); i < uintptr(n); i++ {
		r := (*ownerRow)(unsafe.Pointer(&buf[4+i*rowSize]))
		out = append(out, tcpRow{
			State:  r.State,
			Local:  r.addrPort(&r.LocalAddr, &r.LocalPort),
			Remote: r.addrPort(&r.RemoteAddr, &r.RemotePort),
			PID:    r.PID,
		})
	}
	return out, nil
}

// resetTCP4 deletes the connection's TCB (SetTcpEntry with
// MIB_TCP_STATE_DELETE_TCB): the stack sends a reset and forgets it. It takes an
// administrator, and exists for IPv4 only.
func resetTCP4(row tcpRow) error {
	const deleteTCB = 12
	r := mibTCPRow{State: deleteTCB}
	putAddrPort(&r.LocalAddr, &r.LocalPort, row.Local)
	putAddrPort(&r.RemoteAddr, &r.RemotePort, row.Remote)
	if rc, _, _ := procSetTcpEntry.Call(uintptr(unsafe.Pointer(&r))); rc != 0 {
		return fmt.Errorf("SetTcpEntry: %w", windows.Errno(rc))
	}
	return nil
}
