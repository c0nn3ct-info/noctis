package app

import "golang.org/x/sys/windows/registry"

// disabledNonTunnel is DisabledComponents' bit that switches IPv6 off on every
// non-tunnel interface; Wintun adapters are non-tunnel interfaces.
const disabledNonTunnel = 0x10

func init() { ipv6Off = windowsIPv6Off }

// windowsIPv6Off reads HKLM\SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters
// DisabledComponents, the documented switch administrators (and many prepared
// images) use to turn IPv6 off. An absent value is IPv6 on.
func windowsIPv6Off() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("DisabledComponents")
	return err == nil && v&disabledNonTunnel != 0
}
