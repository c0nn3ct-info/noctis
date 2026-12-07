package tun

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The Windows capture's logic (design §4.2), free of x/sys/windows so it is
// tested on any OS; capture_proc_windows.go binds it to iphlpapi, the registry
// and the process list.

// namedCapture: on linux and Windows the capture has the fixed name
// CaptureIface (the TUN's interface_name; the adapter's alias on Windows).
func namedCapture(n string) bool { return n == CaptureIface }

// winProbe is the RouteProbe over the iphlpapi helpers (winnet_windows.go):
// the adapters with their aliases and addresses, and the interface the system
// would pick for an address.
type winProbe struct {
	adapters  func() ([]netAdapter, error)
	bestIndex func(dst netip.Addr) (uint32, error)
	// devnode reports whether the device instance with the given id is
	// present (adapterPresent); nil counts every adapter it is asked about
	// as present.
	devnode func(instanceID string) (bool, error)
}

// probeDst is the one address DefaultVia asks about, as the linux probe asks
// one per half. sing-tun's auto_route on Windows installs a single default
// route per family on the TUN (metric 0 on an interface of metric 0), not
// darwin's split halves, so one address answers for the whole space.
var probeDst = netip.MustParseAddr("8.8.8.8")

// requireCaptureMTU makes IsCapture insist on captureMTU. Off until the
// adapter Wintun makes is measured to report it: what it reports is not
// documented, and a probe that never recognises the capture fails every start.
var requireCaptureMTU = false

func captureMTUOK(mtu uint32) bool { return !requireCaptureMTU || mtu == captureMTU }

// DefaultVia is the alias of the interface the system routes probeDst out of.
func (p winProbe) DefaultVia() (string, error) {
	idx, err := p.bestIndex(probeDst)
	if err != nil {
		return "", fmt.Errorf("route: the best interface for %s: %w", probeDst, err)
	}
	ads, err := p.adapters()
	if err != nil {
		return "", err
	}
	for _, a := range ads {
		if a.Index == idx {
			return a.Alias, nil
		}
	}
	return "", fmt.Errorf("route: no adapter has interface index %d", idx)
}

// Interfaces lists the adapters that are present. GetAdaptersAddresses with
// GAA_FLAG_INCLUDE_ALL_INTERFACES also lists interfaces whose device is gone,
// and the capture's among them: a core that was killed leaves noctis0 behind
// as an interface that is down and bound to nothing, whose Wintun device is
// not present (measured on Windows 11), and it stays listed even once that
// device is removed. Counted, it made every later start refuse with "noctis0
// already exists" (and, past that, never see the new noctis0 as new).
func (p winProbe) Interfaces() ([]string, error) {
	ads, err := p.adapters()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ads))
	for _, a := range ads {
		if adapterPresent(a, p.devnode) {
			names = append(names, a.Alias)
		}
	}
	return names, nil
}

// adapterPresent is whether a listed adapter is one that exists now. An
// adapter Windows reports as not present is not. The capture's adapter is
// also not present when it is not up and its Wintun device (wintunPrefix and
// its GUID name) is not present: that is the interface a killed core left,
// which Windows reports as down, not as not present. An up adapter, and one
// whose device cannot be looked up, count as present, so a lookup that fails
// can only make a start refuse, never let one go ahead over a live adapter.
func adapterPresent(a netAdapter, devnode func(instanceID string) (bool, error)) bool {
	if a.NotPresent {
		return false
	}
	if a.Alias != CaptureIface || a.Up || devnode == nil {
		return true
	}
	present, err := devnode(wintunPrefix + a.Name)
	return err != nil || present
}

// wintunPrefix is how Wintun names its devices: a software device of the
// Wintun enumerator, followed by the adapter's GUID in braces.
const wintunPrefix = `SWD\WINTUN\`

// wintunInstanceID is the device instance id of the Wintun adapter sing-tun
// creates for name. sing-tun asks Wintun for a GUID it derives from the name,
// md5("wintun" + name) read as a GUID in memory order (sing-tun
// tun_windows.go generateGUIDByDeviceName), and Wintun names the device by
// that GUID; for noctis0 that is SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B},
// as measured. Only that device is ever removed: another program's Wintun
// adapters have other names, so other GUIDs.
func wintunInstanceID(name string) string {
	sum := md5.Sum([]byte("wintun" + name))
	// GUID's Data1, Data2 and Data3 are little-endian in memory; Data4 is bytes.
	return fmt.Sprintf(`%s{%02X%02X%02X%02X-%02X%02X-%02X%02X-%02X%02X-%02X%02X%02X%02X%02X%02X}`, wintunPrefix,
		sum[3], sum[2], sum[1], sum[0], sum[5], sum[4], sum[7], sum[6],
		sum[8], sum[9], sum[10], sum[11], sum[12], sum[13], sum[14], sum[15])
}

// ErrCaptureDeviceInUse is the capture's Wintun device still present: a core
// holds it, or one that just stopped is still taking it down. It is never
// removed.
var ErrCaptureDeviceInUse = errors.New("the capture's adapter is present")

// captureDeviceAPI is what the removal of the capture's stale Wintun device
// works with: whether the device with an instance id exists and is present,
// and its removal.
type captureDeviceAPI struct {
	find   func(instanceID string) (exists, present bool, err error)
	remove func(instanceID string) error
	// wait bounds how long a present device is given to go, polled every
	// poll; sleep is time.Sleep.
	wait, poll time.Duration
	sleep      func(time.Duration)
}

// clearCaptureDevice removes the Wintun device of the capture when a core
// left it behind. A core that stops politely removes its own adapter (Wintun's
// WintunCloseAdapter); one that is killed, or crashes, cannot, and the device
// stays as one that is not present (measured on Windows 11 arm64 after
// Stop-Process -Force on the core), so the machine is not as it was.
//
// A device that is not there is done. A present device is given wait to go,
// as one a core just stopped takes a moment to; a device that stays present
// is ErrCaptureDeviceInUse and is left alone, because a live core may hold it.
// Every caller runs it with no core of its own running. A device that is not
// present belongs to no running process, so removing it takes nothing from
// anyone, and it is checked again after the removal.
func clearCaptureDevice(api captureDeviceAPI) error {
	id := wintunInstanceID(CaptureIface)
	waited := time.Duration(0)
	for {
		exists, present, err := api.find(id)
		if err != nil {
			return fmt.Errorf("looking up %s's device %s: %w", CaptureIface, id, err)
		}
		if !exists {
			return nil
		}
		if !present {
			break
		}
		if waited >= api.wait {
			return fmt.Errorf("%w: %s's device %s", ErrCaptureDeviceInUse, CaptureIface, id)
		}
		api.sleep(api.poll)
		waited += api.poll
	}
	if err := api.remove(id); err != nil {
		return fmt.Errorf("removing %s's device %s, which a stopped core left: %w", CaptureIface, id, err)
	}
	exists, _, err := api.find(id)
	if err != nil {
		return fmt.Errorf("looking up %s's device %s: %w", CaptureIface, id, err)
	}
	if exists {
		return fmt.Errorf("%s's device %s is still there after its removal", CaptureIface, id)
	}
	return nil
}

func (p winProbe) Exists(iface string) bool {
	names, err := p.Interfaces()
	if err != nil {
		return false
	}
	for _, n := range names {
		if n == iface {
			return true
		}
	}
	return false
}

// IsCapture is whether the adapter aliased iface is the capture's: the name is
// CaptureIface and it carries 172.19.0.1 (and fdfe:dcba:9876::1 when wantV6).
// The name and the address together tell it from another sing-box client's
// TUN, which uses the same /30.
func (p winProbe) IsCapture(iface string, wantV6 bool) bool {
	if !namedCapture(iface) {
		return false
	}
	ads, err := p.adapters()
	if err != nil {
		return false
	}
	want4, want6 := netip.MustParseAddr(captureAddr), netip.MustParseAddr(captureAddr6)
	for _, a := range ads {
		if a.Alias != iface {
			continue
		}
		if !captureMTUOK(a.MTU) {
			return false
		}
		v4, v6 := false, !wantV6
		for _, pfx := range a.Addrs {
			switch pfx.Addr() {
			case want4:
				v4 = true
			case want6:
				v6 = true
			}
		}
		return v4 && v6
	}
	return false
}

// winRoute is one row of the system's route table, as the cleaner needs it.
type winRoute struct {
	LUID uint64
	// Dest is the destination prefix, for messages.
	Dest string
	// raw is the OS's row, handed back to the deletion as it was read.
	raw any
}

// errRouteGone is a route that was already gone when it was deleted.
var errRouteGone = errors.New("the route is gone")

// winRouteAPI is the route table the cleaner works on: the LUID the capture's
// alias resolves to (errNoInterface when there is none), whether the adapter
// with a LUID is the capture's own Wintun adapter (captureAdapterLUID), every
// route of both families, and the deletion of one.
type winRouteAPI struct {
	luid func(alias string) (uint64, error)
	ours func(luid uint64) (bool, error)
	list func() ([]winRoute, error)
	del  func(winRoute) error
}

// isCaptureAdapter is whether a is the Wintun adapter sing-tun creates for the
// capture: aliased CaptureIface and named by the GUID sing-tun derives from
// that name (wintunInstanceID), which Wintun gives the adapter as its
// interface GUID (GetAdaptersAddresses' AdapterName; measured on Windows 11
// arm64, see the F4 report). Another program's adapter that holds the alias —
// a physical NIC renamed noctis0, another VPN's TUN — has its own GUID.
func isCaptureAdapter(a netAdapter) bool {
	return a.Alias == CaptureIface && strings.EqualFold(wintunPrefix+a.Name, wintunInstanceID(CaptureIface))
}

// captureAdapterLUID answers winRouteAPI.ours over an adapter listing: the
// adapter with the LUID is the capture's (isCaptureAdapter). A LUID no adapter
// has is not the capture's.
func captureAdapterLUID(adapters func() ([]netAdapter, error)) func(uint64) (bool, error) {
	return func(luid uint64) (bool, error) {
		ads, err := adapters()
		if err != nil {
			return false, err
		}
		for _, a := range ads {
			if a.LUID == luid {
				return isCaptureAdapter(a), nil
			}
		}
		return false, nil
	}
}

// cleanWinRoutes removes every route on the capture's adapter and checks that
// none is left. A core that stops cleanly takes its routes with it; one that
// was killed can leave its default routes (0.0.0.0/0 and ::/0, metric 0) on
// noctis0 if the adapter outlives it. An absent adapter has no routes, and an
// adapter that holds the alias but is not the capture's Wintun adapter is
// another program's: none of its routes is touched (review C5). An adapter
// that cannot be identified is an error, so the teardown keeps the filter
// and is retried, rather than deleting what may not be ours.
func cleanWinRoutes(api winRouteAPI) func() error {
	return func() error {
		luid, err := api.luid(CaptureIface)
		if errors.Is(err, errNoInterface) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("finding %s: %w", CaptureIface, err)
		}
		switch ours, err := api.ours(luid); {
		case err != nil:
			return fmt.Errorf("identifying the adapter named %s: %w", CaptureIface, err)
		case !ours:
			return nil
		}
		rows, err := api.list()
		if err != nil {
			return fmt.Errorf("listing routes: %w", err)
		}
		var errs []error
		for _, r := range rows {
			if r.LUID != luid {
				continue
			}
			if err := api.del(r); err != nil && !errors.Is(err, errRouteGone) {
				errs = append(errs, fmt.Errorf("deleting the route to %s on %s: %w", r.Dest, CaptureIface, err))
			}
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		if rows, err = api.list(); err != nil {
			return fmt.Errorf("listing routes: %w", err)
		}
		left := 0
		for _, r := range rows {
			if r.LUID == luid {
				left++
			}
		}
		if left > 0 {
			return fmt.Errorf("%d route(s) of the capture are still on %s", left, CaptureIface)
		}
		return nil
	}
}

// bootIDFrom names the running boot: the kernel's BootId counter, which grows
// with every boot, when it could be read; else the boot's time (now less the
// uptime) in UTC, rounded to the minute so two reads seconds apart agree.
func bootIDFrom(id uint32, haveID bool, now time.Time, uptime time.Duration) string {
	if haveID {
		return strconv.FormatUint(uint64(id), 10)
	}
	return now.Add(-uptime).UTC().Round(time.Minute).Format(time.RFC3339)
}

// procRow is one process as Windows' PS reports it: its pid, the full path of
// its image and its command line.
type procRow struct {
	PID     int    `json:"pid"`
	Image   string `json:"image"`
	Cmdline string `json:"cmdline"`
}

// orphansFromJSON is the sweep's reader on Windows: PS prints its rows as JSON,
// so no command line, whatever it holds, can pass for a row of its own.
func orphansFromJSON(out, core, dir string, _ int) ([]int, error) {
	var rows []procRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, err
	}
	return windowsOrphans(rows, core, dir), nil
}

// windowsOrphans picks the capture cores among rows: the image is core (paths
// compare as Windows compares them, without case) and the arguments carry
// -D dir exactly. The image is the system's account of what runs, not the
// command line's first word, which a process can make anything; there is no
// uid to match, since the core runs as LocalSystem like every service. Pids 0
// and 4 are the idle process and System.
func windowsOrphans(rows []procRow, core, dir string) []int {
	var pids []int
	for _, r := range rows {
		if r.PID <= 4 || !strings.EqualFold(filepath.Clean(r.Image), filepath.Clean(core)) {
			continue
		}
		args := splitCommandLine(r.Cmdline)
		for i := 1; i+1 < len(args); i++ {
			if args[i] == "-D" && strings.EqualFold(args[i+1], dir) {
				pids = append(pids, r.PID)
				break
			}
		}
	}
	return pids
}

// splitCommandLine splits a Windows command line the way the C runtime does
// (and syscall.EscapeArg quotes for): spaces and tabs separate, double quotes
// group, 2n backslashes before a quote are n and the quote groups, 2n+1 are n
// and a literal quote, and "" inside quotes is a literal quote. It is the
// algorithm of the os package's unexported commandLineToArgv.
func splitCommandLine(cmd string) []string {
	var args []string
	for len(cmd) > 0 {
		if cmd[0] == ' ' || cmd[0] == '\t' {
			cmd = cmd[1:]
			continue
		}
		var arg []byte
		arg, cmd = readNextArg(cmd)
		args = append(args, string(arg))
	}
	return args
}

func readNextArg(cmd string) (arg []byte, rest string) {
	var b []byte
	var inquote bool
	var nslash int
	for ; len(cmd) > 0; cmd = cmd[1:] {
		c := cmd[0]
		switch c {
		case ' ', '\t':
			if !inquote {
				return appendBackslashes(b, nslash), cmd[1:]
			}
		case '"':
			b = appendBackslashes(b, nslash/2)
			if nslash%2 == 0 {
				if inquote && len(cmd) > 1 && cmd[1] == '"' {
					b = append(b, c)
					cmd = cmd[1:]
				}
				inquote = !inquote
			} else {
				b = append(b, c)
			}
			nslash = 0
			continue
		case '\\':
			nslash++
			continue
		}
		b = appendBackslashes(b, nslash)
		nslash = 0
		b = append(b, c)
	}
	return appendBackslashes(b, nslash), ""
}

func appendBackslashes(b []byte, n int) []byte {
	for ; n > 0; n-- {
		b = append(b, '\\')
	}
	return b
}

// flushDNSWith empties the resolver cache through the API, and through the
// command when the API is missing or fails; both failures are reported.
func flushDNSWith(api, command func() error) error {
	err := api()
	if err == nil {
		return nil
	}
	if cerr := command(); cerr != nil {
		return errors.Join(err, cerr)
	}
	return nil
}
