package tun

import (
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"noctis/internal/present"
)

// The route table, the resolver cache and the boot id on Windows, bound to the
// logic in capture_win.go. Calls x/sys does not wrap are lazy procs.
var (
	procDeleteIpForwardEntry2 = modIphlpapi.NewProc("DeleteIpForwardEntry2")
	modDnsapi                 = windows.NewLazySystemDLL("dnsapi.dll")
	procDnsFlushResolverCache = modDnsapi.NewProc("DnsFlushResolverCache")
)

// NewRouteProbe is the RouteProbe over GetAdaptersAddresses and
// GetBestInterfaceEx, which leaves out an adapter whose device is gone
// (adapterPresent, over CM_Locate_DevNode).
func NewRouteProbe() RouteProbe {
	return winProbe{adapters: listAdapters, bestIndex: bestIndex, devnode: devnodePresent}
}

var (
	modCfgmgr32            = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMLocateDevNodeW   = modCfgmgr32.NewProc("CM_Locate_DevNodeW")
	guidDevclassNet        = windows.GUID{Data1: 0x4d36e972, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	captureDeviceWait      = 2 * time.Second
	captureDevicePollEvery = 50 * time.Millisecond
)

// devnodePresent is CM_Locate_DevNode with CM_LOCATE_DEVNODE_NORMAL, which
// finds only a device that is present: CR_NO_SUCH_DEVNODE is one that is not
// (not present, or not there at all).
func devnodePresent(instanceID string) (bool, error) {
	p, err := windows.UTF16PtrFromString(instanceID)
	if err != nil {
		return false, err
	}
	var inst windows.DEVINST
	r, _, _ := procCMLocateDevNodeW.Call(uintptr(unsafe.Pointer(&inst)), uintptr(unsafe.Pointer(p)), 0)
	// CONFIGRET is a DWORD; only the low 32 bits of the register are defined.
	switch cr := windows.CONFIGRET(uint32(r)); cr {
	case windows.CR_SUCCESS:
		return true, nil
	case windows.CR_NO_SUCH_DEVNODE:
		return false, nil
	default:
		return false, fmt.Errorf("CM_Locate_DevNode: %w", cr)
	}
}

// NewCaptureDeviceCleaner removes the Wintun device a killed capture core left
// (clearCaptureDevice). The removal is SetupAPI's DIF_REMOVE, called in
// process: it is what Wintun itself calls to remove an adapter, it exists on
// every Windows the broker runs on (pnputil.exe has /remove-device only from
// Windows 10 2004), and it reports a Win32 error rather than text to parse. It
// errs with ErrCaptureDeviceInUse when the device stays present.
func NewCaptureDeviceCleaner() func() error {
	return func() error {
		return clearCaptureDevice(captureDeviceAPI{
			find: findWintunDevice, remove: removeWintunDevice,
			wait: captureDeviceWait, poll: captureDevicePollEvery, sleep: time.Sleep,
		})
	}
}

// CaptureDeviceLeft names the capture's Wintun device when it is still there,
// present or not, and is "" when it is gone.
func CaptureDeviceLeft() (string, error) {
	id := wintunInstanceID(CaptureIface)
	exists, _, err := findWintunDevice(id)
	if err != nil || !exists {
		return "", err
	}
	return id, nil
}

// withWintunDevice runs fn on the network device whose instance id is id,
// present or not, and reports whether there was one. The set is the Net class
// of Wintun's enumerator, without DIGCF_PRESENT, as Wintun enumerates it for
// its own clean-up.
func withWintunDevice(id string, fn func(set windows.DevInfo, d *windows.DevInfoData) error) (bool, error) {
	set, err := windows.SetupDiGetClassDevsEx(&guidDevclassNet, `SWD\Wintun`, 0, 0, 0, "")
	if err != nil {
		return false, fmt.Errorf("SetupDiGetClassDevsEx: %w", err)
	}
	defer set.Close()
	for i := 0; ; i++ {
		d, err := set.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("SetupDiEnumDeviceInfo: %w", err)
		}
		got, err := set.DeviceInstanceID(d)
		if err != nil {
			return false, fmt.Errorf("SetupDiGetDeviceInstanceId: %w", err)
		}
		if strings.EqualFold(got, id) {
			return true, fn(set, d)
		}
	}
}

// findWintunDevice reports whether the device exists and whether it is
// present: CM_Get_DevNode_Status answers CR_NO_SUCH_DEVNODE for a device that
// is not (measured).
func findWintunDevice(id string) (exists, present bool, err error) {
	exists, err = withWintunDevice(id, func(_ windows.DevInfo, d *windows.DevInfoData) error {
		var status, problem uint32
		switch err := windows.CM_Get_DevNode_Status(&status, &problem, d.DevInst, 0); {
		case err == nil:
			present = true
		case errors.Is(err, windows.CR_NO_SUCH_DEVNODE):
		default:
			return fmt.Errorf("CM_Get_DevNode_Status: %w", err)
		}
		return nil
	})
	return exists, present, err
}

// removeWintunDevice is DIF_REMOVE, in every hardware profile, on the device:
// it takes the device node and its registry state away.
func removeWintunDevice(id string) error {
	found, err := withWintunDevice(id, func(set windows.DevInfo, d *windows.DevInfoData) error {
		params := windows.RemoveDeviceParams{
			ClassInstallHeader: *windows.MakeClassInstallHeader(windows.DIF_REMOVE),
			Scope:              windows.DI_REMOVEDEVICE_GLOBAL,
		}
		if err := set.SetClassInstallParams(d, &params.ClassInstallHeader, uint32(unsafe.Sizeof(params))); err != nil {
			return fmt.Errorf("SetupDiSetClassInstallParams: %w", err)
		}
		if err := set.CallClassInstaller(windows.DIF_REMOVE, d); err != nil {
			return fmt.Errorf("SetupDiCallClassInstaller(DIF_REMOVE): %w", err)
		}
		return nil
	})
	if err == nil && !found {
		return nil
	}
	return err
}

// bestIndex is the interface index GetBestInterfaceEx picks for dst. It only
// reads the route table; nothing is sent.
func bestIndex(dst netip.Addr) (uint32, error) {
	var sa windows.Sockaddr
	if dst.Is4() {
		sa = &windows.SockaddrInet4{Addr: dst.As4()}
	} else {
		sa = &windows.SockaddrInet6{Addr: dst.As16()}
	}
	var idx uint32
	if err := windows.GetBestInterfaceEx(sa, &idx); err != nil {
		return 0, fmt.Errorf("GetBestInterfaceEx: %w", err)
	}
	return idx, nil
}

// NewRoutesCleaner removes the routes a killed core left on noctis0, both
// families, through GetIpForwardTable2 and DeleteIpForwardEntry2, once
// GetAdaptersAddresses shows noctis0 is the capture's own Wintun adapter.
func NewRoutesCleaner() func() error {
	return cleanWinRoutes(winRouteAPI{luid: aliasToLUID, ours: captureAdapterLUID(listAdapters), list: listRoutes, del: deleteRoute})
}

func listRoutes() ([]winRoute, error) {
	var t *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_UNSPEC, &t); err != nil {
		return nil, fmt.Errorf("GetIpForwardTable2: %w", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(t))
	rows := t.Rows()
	out := make([]winRoute, 0, len(rows))
	for i := range rows {
		r := rows[i] // a copy: the table is freed on return
		out = append(out, winRoute{LUID: r.InterfaceLuid, Dest: prefixString(&r.DestinationPrefix), raw: r})
	}
	return out, nil
}

func prefixString(p *windows.IpAddressPrefix) string {
	var a netip.Addr
	switch p.Prefix.Family {
	case windows.AF_INET:
		a = netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(&p.Prefix)).Addr)
	case windows.AF_INET6:
		a = netip.AddrFrom16((*windows.RawSockaddrInet6)(unsafe.Pointer(&p.Prefix)).Addr)
	default:
		return fmt.Sprintf("(family %d)/%d", p.Prefix.Family, p.PrefixLength)
	}
	return netip.PrefixFrom(a, int(p.PrefixLength)).String()
}

// deleteRoute is DeleteIpForwardEntry2 on the row as it was listed; a route
// already gone is errRouteGone.
func deleteRoute(r winRoute) error {
	row, ok := r.raw.(windows.MibIpForwardRow2)
	if !ok {
		return fmt.Errorf("route to %s: not a route row", r.Dest)
	}
	rc, _, _ := procDeleteIpForwardEntry2.Call(uintptr(unsafe.Pointer(&row)))
	switch e := windows.Errno(rc); {
	case rc == 0:
		return nil
	case e == windows.ERROR_NOT_FOUND || e == windows.ERROR_FILE_NOT_FOUND:
		return errRouteGone
	default:
		return fmt.Errorf("DeleteIpForwardEntry2: %w", e)
	}
}

// NewDNSFlusher empties the resolver cache through dnsapi's
// DnsFlushResolverCache, exported but undocumented (sing-tun calls it too), and
// through `ipconfig /flushdns` when it is missing or fails.
func NewDNSFlusher() func() error {
	return func() error { return flushDNSWith(flushResolverCache, ipconfigFlushDNS) }
}

func flushResolverCache() error {
	if err := procDnsFlushResolverCache.Find(); err != nil {
		return fmt.Errorf("DnsFlushResolverCache: %w", err)
	}
	if r, _, err := procDnsFlushResolverCache.Call(); r == 0 {
		return fmt.Errorf("DnsFlushResolverCache: %w", err)
	}
	return nil
}

// ipconfigFlushDNS runs System32's ipconfig by its absolute path, never one a
// PATH lookup finds.
func ipconfigFlushDNS() error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("finding ipconfig: %w", err)
	}
	exe := filepath.Join(sys, "ipconfig.exe")
	cmd := exec.Command(exe, "/flushdns")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s /flushdns: %w: %s", exe, err, present.Line(strings.TrimSpace(string(out))))
	}
	return nil
}

// bootIDKey holds BootId, which the kernel raises on every boot.
const bootIDKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management\PrefetchParameters`

// NewBootID names the running boot: BootId as a decimal string, else the boot
// time (bootIDFrom).
func NewBootID() func() string {
	return func() string {
		id, ok := readBootID()
		return bootIDFrom(id, ok, time.Now(), windows.DurationSinceBoot())
	}
}

func readBootID() (uint32, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, bootIDKey, registry.QUERY_VALUE)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	v, typ, err := k.GetIntegerValue("BootId")
	if err != nil || typ != registry.DWORD {
		return 0, false
	}
	return uint32(v), true
}
