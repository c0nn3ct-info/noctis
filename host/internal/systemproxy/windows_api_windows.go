package systemproxy

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wininet        = windows.NewLazySystemDLL("wininet.dll")
	internetQuery  = wininet.NewProc("InternetQueryOptionW")
	internetSet    = wininet.NewProc("InternetSetOptionW")
	globalFree     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
	rasEnumEntries = windows.NewLazySystemDLL("rasapi32.dll").NewProc("RasEnumEntriesW")
)

type nativeWininet struct{}

func newWindowsBackend() Backend { return &windowsBackend{api: nativeWininet{}} }

const (
	perConnectionOption = 75
	perConnFlags        = 1
	perConnServer       = 2
	perConnBypass       = 3
	perConnURL          = 4
	perConnFlagsUI      = 10
	settingsChanged     = 39
	refresh             = 37
)

// INTERNET_PER_CONN_OPTIONW's union must fit a FILETIME even on 32-bit
// Windows, and must be pointer-aligned for the string alternatives.
type perConnOption struct {
	key   uint32
	value [8 / unsafe.Sizeof(uintptr(0))]uintptr
}

type perConnList struct {
	size        uint32
	conn        *uint16
	count       uint32
	optionError uint32
	options     *perConnOption
}

func optionList(conn string, opts []perConnOption) (*perConnList, error) {
	l := &perConnList{count: uint32(len(opts)), options: &opts[0]}
	l.size = uint32(unsafe.Sizeof(*l))
	if conn != "" {
		p, err := windows.UTF16PtrFromString(conn)
		if err != nil {
			return nil, err
		}
		l.conn = p
	}
	return l, nil
}

func (nativeWininet) query(conn string) (wininetRaw, error) {
	// Resolve the setters too: a successful capability probe promises that
	// this process can drive the backend. RAS is optional for LAN.
	for _, proc := range []*windows.LazyProc{internetQuery, internetSet, globalFree} {
		if err := proc.Find(); err != nil {
			return wininetRaw{}, err
		}
	}
	raw, err := queryOptions(conn, perConnFlagsUI)
	if err != nil {
		return queryOptions(conn, perConnFlags)
	}
	return raw, nil
}

func queryOptions(conn string, flagKey uint32) (wininetRaw, error) {
	opts := []perConnOption{{key: flagKey}, {key: perConnServer}, {key: perConnBypass}, {key: perConnURL}}
	list, err := optionList(conn, opts)
	if err != nil {
		return wininetRaw{}, err
	}
	size := list.size
	ok, _, callErr := internetQuery.Call(0, perConnectionOption, uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&size)))
	raw := wininetRaw{Flags: uint32(opts[0].value[0])}
	for i, dest := range []*string{&raw.Server, &raw.Bypass, &raw.URL} {
		value := &opts[i+1].value[0]
		if *value != 0 {
			if ok != 0 {
				*dest = windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(value)))
			}
			globalFree.Call(*value)
		}
	}
	if ok == 0 {
		return wininetRaw{}, fmt.Errorf("InternetQueryOptionW: %w", callErr)
	}
	return raw, nil
}

func (nativeWininet) set(conn string, raw wininetRaw) error {
	if err := internetSet.Find(); err != nil {
		return err
	}
	opts := []perConnOption{{key: perConnFlags}, {key: perConnServer}, {key: perConnBypass}, {key: perConnURL}}
	opts[0].value[0] = uintptr(raw.Flags)
	// The union holds integer bits, so retain typed references until the
	// synchronous API call has finished with all three UTF-16 strings.
	var keep [3]*uint16
	for i, s := range []string{raw.Server, raw.Bypass, raw.URL} {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return err
		}
		keep[i] = p
		opts[i+1].value[0] = uintptr(unsafe.Pointer(p))
	}
	list, err := optionList(conn, opts)
	if err != nil {
		return err
	}
	ok, _, callErr := internetSet.Call(0, perConnectionOption, uintptr(unsafe.Pointer(list)), uintptr(list.size))
	runtime.KeepAlive(keep)
	if ok == 0 {
		return fmt.Errorf("InternetSetOptionW: %w", callErr)
	}
	return nil
}

func (nativeWininet) notify() error {
	for _, option := range []uintptr{settingsChanged, refresh} {
		if ok, _, err := internetSet.Call(0, option, 0, 0); ok == 0 {
			return fmt.Errorf("InternetSetOptionW(%d): %w", option, err)
		}
	}
	return nil
}

// RASENTRYNAMEW includes the phonebook path even though WinINet uses only
// the entry name to identify the connection.
type rasEntryName struct {
	size  uint32
	name  [257]uint16
	flags uint32
	path  [windows.MAX_PATH + 1]uint16
}

func (nativeWininet) connections() ([]string, error) {
	if err := rasEnumEntries.Find(); err != nil {
		return nil, err
	}
	const entrySize = uint32(unsafe.Sizeof(rasEntryName{}))
	const bufferTooSmall = 603 // RAS error, distinct from ERROR_INSUFFICIENT_BUFFER.
	entries := make([]rasEntryName, 1)
	for {
		size := uint32(len(entries)) * entrySize
		var count uint32
		entries[0].size = entrySize
		// A NULL phonebook includes the current user's and all-users entries.
		code, _, _ := rasEnumEntries.Call(0, 0, uintptr(unsafe.Pointer(&entries[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)))
		if code == bufferTooSmall && size/entrySize > uint32(len(entries)) {
			entries = make([]rasEntryName, size/entrySize)
			continue
		}
		if code != 0 {
			return nil, fmt.Errorf("RasEnumEntriesW: %w", windows.Errno(code))
		}
		names := make([]string, 0, count)
		for i := range entries[:count] {
			names = append(names, windows.UTF16ToString(entries[i].name[:]))
		}
		return names, nil
	}
}
