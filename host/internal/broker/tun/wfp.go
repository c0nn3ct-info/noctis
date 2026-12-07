package tun

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// The Windows filter (design §4.1): a persistent WFP provider, sublayer and
// filters at ALE_AUTH_CONNECT_V4/V6 and IPFORWARD_V4/V6, plus boot-time blocks,
// the analogue of the nft table a crashed broker leaves behind. Everything here
// is platform independent: the engine is reached through wfpAPI
// (wfp_windows.go over noctis/internal/wf) and the interfaces through netAPI
// (winnet_windows.go), so the logic is tested on any OS with fakes.
//
// The filter is described by a canonical text, one line per filter, which is
// what Render returns, Load applies and Rules reads back:
//
//	v4 15 permit-hard app `\device\harddiskvolume3\program files\...\sing-box.exe` user `O:SYG:SYD:(A;;CCRC;;;SY)`
//	v4 13 permit iface luid:1688849860263936 `noctis0`
//	v4 0 block all boot
//	v4 fwd 13 permit oif luid:1688849860263936 `noctis0`
//	v6 12 permit proto icmpv6 lport 133-137 remote fe80::/10,ff02::/16
//	v6 0 block all
//
// <family> [fwd] <weight> <action> then the conditions in a fixed order (app,
// user, loopback, iface, oif, proto, lport, rport, remote, dst), the values of
// one field joined by commas and sorted; "all" when there is none; "boot" last
// for a boot-time filter. "fwd" is the forward layer (IPFORWARD), whose
// conditions are the interface a packet leaves by (oif) and its destination
// (dst); a line without it is at ALE_AUTH_CONNECT. Conditions on different
// fields must all hold; values of one field are alternatives, which is how WFP
// itself combines conditions on the same field. The lines are sorted by family,
// then the connect layer before the forward one, then by weight from the
// highest, then as text, under a header naming the provider, so the same filter
// set always reads as the same text.

// wfpGUID has the layout of windows.GUID, so the Windows side converts it as is.
type wfpGUID struct {
	Data1        uint32
	Data2, Data3 uint16
	Data4        [8]byte
}

func (g wfpGUID) String() string {
	b := g.bytes()
	h := strings.ToUpper(hex.EncodeToString(b[:]))
	return "{" + h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:] + "}"
}

func (g wfpGUID) bytes() [16]byte {
	var b [16]byte
	binary.BigEndian.PutUint32(b[0:], g.Data1)
	binary.BigEndian.PutUint16(b[4:], g.Data2)
	binary.BigEndian.PutUint16(b[6:], g.Data3)
	copy(b[8:], g.Data4[:])
	return b
}

func guidFromBytes(b [16]byte) wfpGUID {
	g := wfpGUID{Data1: binary.BigEndian.Uint32(b[0:]), Data2: binary.BigEndian.Uint16(b[4:]), Data3: binary.BigEndian.Uint16(b[6:])}
	copy(g.Data4[:], b[8:])
	return g
}

func mustGUID(s string) wfpGUID {
	h := strings.ReplaceAll(s, "-", "")
	if len(h) != 32 {
		panic("wfp: bad GUID " + s)
	}
	var b [16]byte
	for i := range b {
		v, err := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		if err != nil {
			panic("wfp: bad GUID " + s)
		}
		b[i] = byte(v)
	}
	return guidFromBytes(b)
}

// The broker's provider and sublayer, generated once. They are fixed because
// they outlive the broker: a new broker, or `noctis-broker unblock`, must find
// what an earlier one left. The test objects are separate so a test run on a
// machine never touches (or collides with) a real capture's filter.
const (
	WFPProviderGUID     = "100FAAAB-8FB2-4EC5-A6CF-AD9EFC3F8254"
	WFPSublayerGUID     = "7ABF0BF3-9B41-4254-BDE2-4BF0A9F7E64A"
	wfpTestProviderGUID = "F8516216-4DEE-4690-BEC7-3D0B864FE680"
	wfpTestSublayerGUID = "07C64BDA-8D8A-4DCD-B610-129D3638CA54"
)

var (
	wfpProviderID     = mustGUID(WFPProviderGUID)
	wfpSublayerID     = mustGUID(WFPSublayerGUID)
	wfpTestProviderID = mustGUID(wfpTestProviderGUID)
	wfpTestSublayerID = mustGUID(wfpTestSublayerGUID)
)

// deriveWFPKey is a filter's GUID: a name-based (version 5) GUID of its
// canonical line in the sublayer's namespace. A filter's key therefore says what
// it is, and Load can tell what to add and what to remove from the keys alone;
// a test sublayer's keys never collide with the real one's.
func deriveWFPKey(sublayer wfpGUID, line string) wfpGUID {
	ns := sublayer.bytes()
	h := sha1.New()
	h.Write(ns[:])
	h.Write([]byte(line))
	var b [16]byte
	copy(b[:], h.Sum(nil))
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return guidFromBytes(b)
}

type wfpAction int

const (
	// wfpActionOther is anything but a plain block or permit (a callout): Load
	// never removes it, since it may block.
	wfpActionOther wfpAction = iota
	wfpBlock
	wfpPermit
)

// wfpField is a condition's field, in the order the line prints them.
type wfpField int

const (
	wfpApp        wfpField = iota // ALE_APP_ID ==
	wfpUser                       // ALE_USER_ID == a security descriptor, in SDDL
	wfpLoopback                   // FLAGS all set IS_LOOPBACK
	wfpIface                      // IP_LOCAL_INTERFACE == LUID
	wfpOutIface                   // IP_FORWARD_INTERFACE == LUID: the interface a forwarded packet leaves by
	wfpProto                      // IP_PROTOCOL ==
	wfpLocalPort                  // IP_LOCAL_PORT == or in range; for ICMP it is the type
	wfpRemotePort                 // IP_REMOTE_PORT == or in range; for ICMP it is the code
	wfpRemote                     // IP_REMOTE_ADDRESS == prefix
	wfpDest                       // IP_DESTINATION_ADDRESS == prefix: a forwarded packet's destination
)

// wfpSystemSDDL is the ALE_USER_ID value that lets the capture core out only
// when it runs as LocalSystem, as the broker service starts it (review H2): a
// standard user starting the same executable is not exempt. WFP matches the
// condition by an access check of the flow's token against this descriptor for
// FWP_ACTRL_MATCH_FILTER (0x1, "CC"), as WireGuard's service permit does; RC
// (READ_CONTROL) is harmless, and owner and group are set because an access
// check wants both.
const wfpSystemSDDL = "O:SYG:SYD:(A;;CCRC;;;SY)"

// wfpDHCPSDDL is the ALE_USER_ID value of the DHCP permits (review C3): the
// DHCP client service runs as LocalService in svchost (Dhcp's StartName is
// "NT Authority\LocalService", measured on Windows 11), and LocalSystem is
// kept for the stack's own use of the ports. An ordinary user may bind UDP 68
// or 546 on Windows; that user's flow is not the DHCP client's and is blocked.
// The destination is left open: a renewal goes unicast to the server, which
// a relay can put on any network.
const wfpDHCPSDDL = "O:SYG:SYD:(A;;CCRC;;;LS)(A;;CCRC;;;SY)"

type wfpMatch struct {
	Field wfpField
	// Lo and Hi carry the protocol, the port (or range, when Range) or the LUID.
	Lo, Hi uint64
	Range  bool
	Prefix netip.Prefix
	// Str is the app id; Alias the interface's alias, "" when no interface has
	// the LUID.
	Str, Alias string
}

type wfpFilter struct {
	Key        wfpGUID
	V6         bool
	Weight     uint64
	Action     wfpAction
	Hard       bool
	Persistent bool
	// Fwd is the forward layer (IPFORWARD_V4/V6) instead of ALE_AUTH_CONNECT.
	Fwd bool
	// Boot is a boot-time filter: enforced from the TCP/IP driver's start
	// until BFE has initialised and the persistent ones take over. WFP does not
	// allow a filter to be both.
	Boot    bool
	Matches []wfpMatch
	// Odd describes what the line grammar has no word for (a foreign layer,
	// action or condition); such a filter prints as "unknown" and never verifies.
	Odd string
}

var protoNames = map[uint64]string{1: "icmp", 6: "tcp", 17: "udp", 58: "icmpv6"}

func quoteWFP(s string) string {
	if strconv.CanBackquote(s) {
		return "`" + s + "`"
	}
	return strconv.Quote(s)
}

// formatWFPFilter is a filter's canonical line.
func formatWFPFilter(f wfpFilter) string {
	var b strings.Builder
	if f.V6 {
		b.WriteString("v6 ")
	} else {
		b.WriteString("v4 ")
	}
	if f.Fwd {
		b.WriteString("fwd ")
	}
	b.WriteString(strconv.FormatUint(f.Weight, 10))
	if f.Odd != "" {
		b.WriteString(" unknown " + quoteWFP(f.Odd))
	} else {
		switch f.Action {
		case wfpBlock:
			b.WriteString(" block")
		case wfpPermit:
			b.WriteString(" permit")
		default:
			b.WriteString(" other")
		}
		if f.Hard {
			b.WriteString("-hard")
		}
		if len(f.Matches) == 0 {
			b.WriteString(" all")
		}
		ms := append([]wfpMatch(nil), f.Matches...)
		sort.SliceStable(ms, func(i, j int) bool { return lessMatch(ms[i], ms[j]) })
		var list []string
		flush := func(word string) {
			if len(list) > 0 {
				b.WriteString(" " + word + " " + strings.Join(list, ","))
				list = nil
			}
		}
		for i, m := range ms {
			switch m.Field {
			case wfpApp:
				b.WriteString(" app " + quoteWFP(m.Str))
			case wfpUser:
				b.WriteString(" user " + quoteWFP(m.Str))
			case wfpLoopback:
				b.WriteString(" loopback")
			case wfpIface, wfpOutIface:
				alias := "(gone)"
				if m.Alias != "" {
					alias = quoteWFP(m.Alias)
				}
				word := " iface"
				if m.Field == wfpOutIface {
					word = " oif"
				}
				b.WriteString(word + " luid:" + strconv.FormatUint(m.Lo, 10) + " " + alias)
			case wfpProto:
				if n, ok := protoNames[m.Lo]; ok {
					list = append(list, n)
				} else {
					list = append(list, strconv.FormatUint(m.Lo, 10))
				}
			case wfpLocalPort, wfpRemotePort:
				s := strconv.FormatUint(m.Lo, 10)
				if m.Range {
					s += "-" + strconv.FormatUint(m.Hi, 10)
				}
				list = append(list, s)
			case wfpRemote, wfpDest:
				list = append(list, m.Prefix.String())
			}
			if i+1 == len(ms) || ms[i+1].Field != m.Field {
				flush(map[wfpField]string{wfpProto: "proto", wfpLocalPort: "lport", wfpRemotePort: "rport", wfpRemote: "remote", wfpDest: "dst"}[m.Field])
			}
		}
	}
	switch {
	case f.Boot:
		b.WriteString(" boot")
	case !f.Persistent:
		b.WriteString(" transient")
	}
	return b.String()
}

func lessMatch(a, b wfpMatch) bool {
	if a.Field != b.Field {
		return a.Field < b.Field
	}
	switch {
	case a.Str != b.Str:
		return a.Str < b.Str
	case a.Lo != b.Lo:
		return a.Lo < b.Lo
	case a.Hi != b.Hi:
		return a.Hi < b.Hi
	case a.Range != b.Range:
		return !a.Range
	}
	if c := a.Prefix.Addr().Compare(b.Prefix.Addr()); c != 0 {
		return c < 0
	}
	return a.Prefix.Bits() < b.Prefix.Bits()
}

// wfpTokens splits a line at single spaces, a quoted string being one token.
func wfpTokens(line string) ([]string, error) {
	var out []string
	for s := line; s != ""; {
		if s[0] == ' ' {
			s = s[1:]
			continue
		}
		if s[0] == '`' || s[0] == '"' {
			q, err := strconv.QuotedPrefix(s)
			if err != nil {
				return nil, fmt.Errorf("an unterminated string")
			}
			out = append(out, q)
			s = s[len(q):]
			continue
		}
		i := strings.IndexByte(s, ' ')
		if i < 0 {
			i = len(s)
		}
		out = append(out, s[:i])
		s = s[i:]
	}
	return out, nil
}

func parseWFPNumber(s string, max uint64) (uint64, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n > max {
		return 0, fmt.Errorf("%q is not a number up to %d", s, max)
	}
	return n, nil
}

// parseWFPLine reads one line Load is given. It accepts only what Render can
// produce: no unknown, transient or vanished-interface filter, no permit
// without a condition (that would open everything), no app permit that does
// not name its user, no boot-time filter but a block of everything at the
// connect layer, and only the forward layer's conditions on a forward line. The
// line must be canonical: it is what the filter's key is derived from.
func parseWFPLine(line string) (wfpFilter, error) {
	f, err := parseWFPTokens(line)
	if err == nil {
		err = checkWFPFilter(f)
	}
	if err != nil {
		return wfpFilter{}, fmt.Errorf("wfp: %q: %w", line, err)
	}
	if formatWFPFilter(f) != line {
		return wfpFilter{}, fmt.Errorf("wfp: %q is not in canonical form (%q)", line, formatWFPFilter(f))
	}
	return f, nil
}

func parseWFPTokens(line string) (wfpFilter, error) {
	t, err := wfpTokens(line)
	if err != nil {
		return wfpFilter{}, err
	}
	if len(t) < 4 {
		return wfpFilter{}, errors.New("too short")
	}
	f := wfpFilter{Persistent: true}
	switch t[0] {
	case "v4":
	case "v6":
		f.V6 = true
	default:
		return f, fmt.Errorf("unknown family %q", t[0])
	}
	if t[1] == "fwd" {
		f.Fwd = true
		t = append(t[:1:1], t[2:]...)
		if len(t) < 4 {
			return wfpFilter{}, errors.New("too short")
		}
	}
	if t[len(t)-1] == "boot" {
		f.Boot, f.Persistent = true, false
		t = t[:len(t)-1]
		if len(t) < 4 {
			return wfpFilter{}, errors.New("too short")
		}
	}
	if f.Weight, err = parseWFPNumber(t[1], 1<<64-1); err != nil {
		return f, err
	}
	switch t[2] {
	case "block":
		f.Action = wfpBlock
	case "block-hard":
		f.Action, f.Hard = wfpBlock, true
	case "permit":
		f.Action = wfpPermit
	case "permit-hard":
		f.Action, f.Hard = wfpPermit, true
	default:
		return f, fmt.Errorf("unknown action %q", t[2])
	}
	rest := t[3:]
	if len(rest) == 1 && rest[0] == "all" {
		if f.Action == wfpPermit {
			return f, errors.New("a permit of everything")
		}
		return f, nil
	}
	next := func() (string, error) {
		if len(rest) == 0 {
			return "", errors.New("a condition without its value")
		}
		v := rest[0]
		rest = rest[1:]
		return v, nil
	}
	for len(rest) > 0 {
		word, _ := next()
		switch word {
		case "app":
			v, err := next()
			if err != nil {
				return f, err
			}
			s, err := strconv.Unquote(v)
			if err != nil || v[0] == '\'' {
				return f, fmt.Errorf("app %s is not quoted", v)
			}
			f.Matches = append(f.Matches, wfpMatch{Field: wfpApp, Str: s})
		case "user":
			v, err := next()
			if err != nil {
				return f, err
			}
			s, err := strconv.Unquote(v)
			if err != nil || v[0] == '\'' || s == "" {
				return f, fmt.Errorf("user %s is not a quoted security descriptor", v)
			}
			f.Matches = append(f.Matches, wfpMatch{Field: wfpUser, Str: s})
		case "loopback":
			f.Matches = append(f.Matches, wfpMatch{Field: wfpLoopback})
		case "iface", "oif":
			field := wfpIface
			if word == "oif" {
				field = wfpOutIface
			}
			v, err := next()
			if err != nil {
				return f, err
			}
			n, ok := strings.CutPrefix(v, "luid:")
			if !ok {
				return f, fmt.Errorf("iface %s is not luid:<n>", v)
			}
			luid, err := parseWFPNumber(n, 1<<64-1)
			if err != nil {
				return f, err
			}
			a, err := next()
			if err != nil {
				return f, err
			}
			alias, err := strconv.Unquote(a)
			if err != nil || a[0] == '\'' || alias == "" {
				return f, fmt.Errorf("interface %s is gone or not quoted", a)
			}
			f.Matches = append(f.Matches, wfpMatch{Field: field, Lo: luid, Alias: alias})
		case "proto":
			v, err := next()
			if err != nil {
				return f, err
			}
			for _, p := range strings.Split(v, ",") {
				n, err := parseProto(p)
				if err != nil {
					return f, err
				}
				f.Matches = append(f.Matches, wfpMatch{Field: wfpProto, Lo: n, Hi: n})
			}
		case "lport", "rport":
			v, err := next()
			if err != nil {
				return f, err
			}
			field := wfpLocalPort
			if word == "rport" {
				field = wfpRemotePort
			}
			for _, p := range strings.Split(v, ",") {
				m := wfpMatch{Field: field}
				lo, hi, isRange := strings.Cut(p, "-")
				if m.Lo, err = parseWFPNumber(lo, 65535); err != nil {
					return f, err
				}
				m.Hi = m.Lo
				if isRange {
					if m.Hi, err = parseWFPNumber(hi, 65535); err != nil {
						return f, err
					}
					if m.Hi < m.Lo {
						return f, fmt.Errorf("an empty port range %s", p)
					}
					m.Range = true
				}
				f.Matches = append(f.Matches, m)
			}
		case "remote", "dst":
			field := wfpRemote
			if word == "dst" {
				field = wfpDest
			}
			v, err := next()
			if err != nil {
				return f, err
			}
			for _, s := range strings.Split(v, ",") {
				p, err := netip.ParsePrefix(s)
				if err != nil || p != p.Masked() || p.Addr().Is6() != f.V6 || p.Addr().Is4In6() {
					return f, fmt.Errorf("%q is not a masked %s prefix", s, t[0])
				}
				f.Matches = append(f.Matches, wfpMatch{Field: field, Prefix: p})
			}
		default:
			return f, fmt.Errorf("unknown word %q", word)
		}
	}
	return f, nil
}

// checkWFPFilter refuses what parses but Render never makes, where loading it
// would open more than the guard means to.
func checkWFPFilter(f wfpFilter) error {
	has := map[wfpField]bool{}
	for _, m := range f.Matches {
		has[m.Field] = true
	}
	// An app permit binds the app to LocalSystem: the core's path alone would
	// exempt any user running a copy of it (review H2). A user condition
	// alone would exempt everything that user runs, but for the DHCP client's
	// own exchange (review C3).
	switch {
	case has[wfpApp]:
		if !hasMatch(f, wfpMatch{Field: wfpUser, Str: wfpSystemSDDL}) {
			return errors.New("an app without LocalSystem as its user")
		}
	case has[wfpUser] && !dhcpPermit(f):
		return errors.New("a user without its app, other than the DHCP client on its ports")
	}
	// Which conditions boot-time enforcement honours is not documented, so the
	// only boot-time filter is the plain block Mullvad installs.
	if f.Boot && (f.Action != wfpBlock || len(f.Matches) > 0 || f.Fwd) {
		return errors.New("a boot-time filter other than a block of everything at the connect layer")
	}
	for field := range has {
		fwdOnly := field == wfpOutIface || field == wfpDest
		if f.Fwd != fwdOnly {
			return fmt.Errorf("a condition the %s layer has not", map[bool]string{false: "connect", true: "forward"}[f.Fwd])
		}
	}
	return nil
}

func hasMatch(f wfpFilter, want wfpMatch) bool {
	for _, m := range f.Matches {
		if m == want {
			return true
		}
	}
	return false
}

// dhcpPermit is whether f is exactly one of the DHCP permits Render makes: the
// DHCP client's user, UDP, and its family's client and server port, nothing
// more.
func dhcpPermit(f wfpFilter) bool {
	client, server := uint64(68), uint64(67)
	if f.V6 {
		client, server = 546, 547
	}
	port := func(field wfpField, n uint64) wfpMatch { return wfpMatch{Field: field, Lo: n, Hi: n} }
	want := []wfpMatch{{Field: wfpUser, Str: wfpDHCPSDDL}, port(wfpProto, 17), port(wfpLocalPort, client), port(wfpRemotePort, server)}
	if f.Fwd || f.Action != wfpPermit || f.Hard || len(f.Matches) != len(want) {
		return false
	}
	for _, m := range want {
		if !hasMatch(f, m) {
			return false
		}
	}
	return true
}

func parseProto(s string) (uint64, error) {
	for n, name := range protoNames {
		if name == s {
			return n, nil
		}
	}
	return parseWFPNumber(s, 255)
}

// wfpReader reads the provider's objects.
type wfpReader interface {
	// Objects reports whether the provider and the sublayer exist.
	Objects() (provider, sublayer bool, err error)
	// Filters lists every filter the provider owns, boot-time ones included,
	// in no particular order. Only the provider's filters are read, so a
	// foreign filter the reader cannot parse never fails the listing.
	Filters() ([]wfpFilter, error)
}

// wfpTxn is the engine inside one transaction. Every object it adds is
// persistent (a filter may instead be boot-time); deleting what is absent is
// no error.
type wfpTxn interface {
	wfpReader
	AddProvider() error
	AddSublayer() error
	AddFilter(wfpFilter) error
	DeleteFilter(wfpGUID) error
	DeleteSublayer() error
	DeleteProvider() error
}

// wfpAPI is what the filter needs of the engine. It changes the engine only
// inside a transaction (review H7): a change that fails half way leaves the
// previous filter set whole instead of, say, one family's block deleted.
type wfpAPI interface {
	// Open proves the engine answers to this process: a session opens.
	Open() error
	// Running reports whether the Base Filtering Engine service runs.
	Running() (bool, error)
	wfpReader
	// Transaction runs f inside one WFP transaction: what f changes is
	// committed together when f returns nil, and nothing is when f fails (or
	// panics) or the commit does.
	Transaction(f func(wfpTxn) error) error
	// AppID is the ALE application id of the file at path.
	AppID(path string) (string, error)
}

// netAPI is what the filter needs of the network stack.
type netAPI interface {
	// AliasToLUID and LUIDToAlias return errNoInterface for no such interface.
	AliasToLUID(alias string) (uint64, error)
	LUIDToAlias(luid uint64) (string, error)
	Adapters() ([]netAdapter, error)
	TCP4() ([]tcpRow, error)
	ResetTCP4(tcpRow) error
}

type wfpPF struct {
	api                wfpAPI
	net                netAPI
	core               string
	provider, sublayer wfpGUID
}

func newWFPWith(api wfpAPI, n netAPI, corePath string, provider, sublayer wfpGUID) *wfpPF {
	return &wfpPF{api: api, net: n, core: corePath, provider: provider, sublayer: sublayer}
}

func (p *wfpPF) header() string {
	return fmt.Sprintf("# noctis wfp filter, provider Noctis %s, sublayer %s", p.provider, p.sublayer)
}

// hyperVInternal is whether an adapter is a Hyper-V switch that stays on this
// machine: the internal and NAT switches of WSL2 and Docker Desktop have no
// default gateway, an external switch bridged to the uplink has one. As on
// Linux with the container bridges, what stays on the machine passes whatever
// the LAN policy; what the guests send further is routed into the capture.
//
// The description and the gateway are a guess at the topology: an external
// switch with a static address and no gateway passes for internal (review M1).
// Hyper-V gives an external switch's management vNIC the MAC of the physical
// NIC it is bound to, so a Hyper-V adapter whose MAC another, non-Hyper-V,
// adapter also has is that vNIC and is not internal (review C4). What is left
// is still a guess, so the permit is also scoped to the adapter's own on-link
// prefixes (onLinkPrefixes): a misclassified switch exposes its own subnet,
// never the internet.
//
// Guests bridged onto an external switch are switched below the host's IP
// stack, where these filters (ALE connect and IP forward) never see them:
// they are outside the capture, as bridged guests are on Linux, where
// br_netfilter is off. That is a stated limit, not a gap in the permits.
func hyperVInternal(a netAdapter, all []netAdapter) bool {
	if !hyperVAdapter(a) || a.Gateway {
		return false
	}
	if a.MAC == "" {
		return true
	}
	for _, o := range all {
		if !hyperVAdapter(o) && o.MAC == a.MAC {
			return false
		}
	}
	return true
}

// hyperVAdapter is a host vNIC of a Hyper-V switch.
func hyperVAdapter(a netAdapter) bool {
	return strings.HasPrefix(a.Description, "Hyper-V Virtual Ethernet Adapter")
}

// onLinkPrefixes are the subnets of the adapter's own unicast addresses of a
// family (GetAdaptersAddresses' on-link prefix lengths), masked, without
// duplicates. A /0 scopes nothing and is left out, which leaves the adapter
// unpermitted rather than open.
func onLinkPrefixes(a netAdapter, v6 bool) []netip.Prefix {
	var out []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, p := range a.Addrs {
		if !p.IsValid() || p.Addr().Is6() != v6 || p.Bits() == 0 {
			continue
		}
		p = p.Masked()
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// ifTypeSoftwareLoopback is IF_TYPE_SOFTWARE_LOOPBACK, the loopback adapter's
// IANA ifType.
const ifTypeSoftwareLoopback = 24

// lanPrefixes are what bypass lets out, as pf's and nft's LAN passes do.
var lanPrefixes = map[bool][]string{
	false: {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"},
	true:  {"fc00::/7", "fe80::/10"},
}

// lanPorts are the remote ports the LAN permits cover: all but the clear DNS
// ports (dnsBlockPorts, 53 and 853), which the capture's DNS hijack must see.
// The permit lists the ports around them, since WFP has no negated condition
// that could be combined with the addresses: values of one field are
// alternatives.
var lanPorts = [][2]uint64{{0, 52}, {54, 852}, {854, 65535}}

// Render renders the wanted filter. The gid is ignored: on Windows the core is
// let out by its path (ALE_APP_ID), the analogue of the gateway's group.
func (p *wfpPF) Render(iface string, _ int, lan string) (string, error) {
	if lan != "respect-rules" && lan != "bypass" {
		return "", fmt.Errorf("wfp: unknown lan policy %q", lan)
	}
	if iface != "" && iface != CaptureIface {
		return "", fmt.Errorf("wfp: unknown capture interface %q", iface)
	}
	if p.core == "" {
		return "", errors.New("wfp: no capture core path to let out")
	}
	app, err := p.api.AppID(p.core)
	if err != nil {
		return "", fmt.Errorf("wfp: the app id of %s: %w", p.core, err)
	}
	var tunLUID uint64
	if iface != "" {
		tunLUID, err = p.net.AliasToLUID(iface)
		if errors.Is(err, errNoInterface) {
			// Not there (yet, or any more): there is nothing to let out by it.
			tunLUID, err = 0, nil
		}
		if err != nil {
			return "", fmt.Errorf("wfp: looking up %s: %w", iface, err)
		}
	}
	adapters, err := p.net.Adapters()
	if err != nil {
		return "", fmt.Errorf("wfp: listing the adapters: %w", err)
	}
	var loLUID uint64
	for _, a := range adapters {
		if a.Type == ifTypeSoftwareLoopback {
			loLUID = a.LUID
		}
	}
	var fs []wfpFilter
	for _, v6 := range []bool{false, true} {
		add := func(fwd bool, weight uint64, ms ...wfpMatch) {
			fs = append(fs, wfpFilter{V6: v6, Fwd: fwd, Weight: weight, Action: wfpPermit, Persistent: true, Matches: ms})
		}
		permit := func(weight uint64, ms ...wfpMatch) { add(false, weight, ms...) }
		forward := func(weight uint64, ms ...wfpMatch) { add(true, weight, ms...) }
		// Hard: no other sublayer's block may stop the one process that is
		// meant to leave by the physical interfaces. Bound to LocalSystem as
		// well as to the path (review H2), so a standard user's copy of the
		// same executable is not exempt.
		fs = append(fs, wfpFilter{V6: v6, Weight: 15, Action: wfpPermit, Hard: true, Persistent: true,
			Matches: []wfpMatch{{Field: wfpApp, Str: app}, {Field: wfpUser, Str: wfpSystemSDDL}}})
		permit(14, wfpMatch{Field: wfpLoopback})
		if tunLUID != 0 {
			permit(13, wfpMatch{Field: wfpIface, Lo: tunLUID})
		}
		port := func(f wfpField, n uint64) wfpMatch { return wfpMatch{Field: f, Lo: n, Hi: n} }
		dhcp := wfpMatch{Field: wfpUser, Str: wfpDHCPSDDL}
		if !v6 {
			permit(12, dhcp, port(wfpProto, 17), port(wfpLocalPort, 68), port(wfpRemotePort, 67))
		} else {
			permit(12, dhcp, port(wfpProto, 17), port(wfpLocalPort, 546), port(wfpRemotePort, 547))
			// NDP (router and neighbour solicitation and advertisement, redirect),
			// only on the link. At this layer the ICMP type is the local port field.
			permit(12, port(wfpProto, 58), wfpMatch{Field: wfpLocalPort, Lo: 133, Hi: 137, Range: true},
				wfpMatch{Field: wfpRemote, Prefix: netip.MustParsePrefix("fe80::/10")},
				wfpMatch{Field: wfpRemote, Prefix: netip.MustParsePrefix("ff02::/16")})
		}
		for _, a := range adapters {
			if !hyperVInternal(a, adapters) {
				continue
			}
			ps := onLinkPrefixes(a, v6)
			if len(ps) == 0 {
				continue
			}
			local := []wfpMatch{{Field: wfpIface, Lo: a.LUID}}
			fwd := []wfpMatch{{Field: wfpOutIface, Lo: a.LUID}}
			for _, p := range ps {
				local = append(local, wfpMatch{Field: wfpRemote, Prefix: p})
				fwd = append(fwd, wfpMatch{Field: wfpDest, Prefix: p})
			}
			permit(11, local...)
			forward(11, fwd...)
		}
		if lan == "bypass" {
			var ms, dst []wfpMatch
			for _, s := range lanPrefixes[v6] {
				ms = append(ms, wfpMatch{Field: wfpRemote, Prefix: netip.MustParsePrefix(s)})
				dst = append(dst, wfpMatch{Field: wfpDest, Prefix: netip.MustParsePrefix(s)})
			}
			for _, r := range lanPorts {
				ms = append(ms, wfpMatch{Field: wfpRemotePort, Lo: r[0], Hi: r[1], Range: true})
			}
			permit(10, ms...)
			// nft's forward chain lets the guests reach the LAN under bypass too.
			// The forward layer has no ports, and the DNS the guests send is not
			// the host's to hijack, so the whole LAN goes.
			forward(10, dst...)
		}
		fs = append(fs, wfpFilter{V6: v6, Weight: 0, Action: wfpBlock, Persistent: true})
		// The persistent block is loaded when BFE starts; from the TCP/IP
		// driver's start until then only boot-time filters are enforced (review
		// H4). WFP does not let one filter be both, so the block is there twice,
		// as Mullvad installs it. Only the block: whether boot-time enforcement
		// honours a permit's conditions is not documented, and DHCP may wait the
		// few seconds until BFE is up.
		fs = append(fs, wfpFilter{V6: v6, Weight: 0, Action: wfpBlock, Boot: true})

		// The forward layer (review H6): with IP forwarding on (Hyper-V's NAT,
		// ICS, a routing setup), packets of guests and other hosts are routed
		// through this machine without ever passing ALE_AUTH_CONNECT. As in
		// nft's forward chain they may go into the capture or stay local (a
		// local Hyper-V switch, loopback), nowhere else. IP_FORWARD_INTERFACE
		// is the LUID of the interface the packet leaves by ("the network
		// interface on which the packet being forwarded is to be sent out",
		// FWP_UINT64), the same identity the connect layer's permits use;
		// DESTINATION_INTERFACE_INDEX would be an index, which a recreated
		// interface may reuse. The layer is not stateful: a reply forwarded
		// out of the physical interface is blocked like any other packet.
		if tunLUID != 0 {
			forward(13, wfpMatch{Field: wfpOutIface, Lo: tunLUID})
		}
		if loLUID != 0 {
			forward(14, wfpMatch{Field: wfpOutIface, Lo: loLUID})
		}
		fs = append(fs, wfpFilter{V6: v6, Fwd: true, Weight: 0, Action: wfpBlock, Persistent: true})
	}
	return p.text(fs)
}

// text is the canonical text of a filter set, the interfaces named as they are
// named now.
func (p *wfpPF) text(fs []wfpFilter) (string, error) {
	type entry struct {
		v6, fwd bool
		weight  uint64
		line    string
	}
	var es []entry
	for _, f := range fs {
		f.Matches = append([]wfpMatch(nil), f.Matches...)
		for i, m := range f.Matches {
			if m.Field != wfpIface && m.Field != wfpOutIface {
				continue
			}
			alias, err := p.net.LUIDToAlias(m.Lo)
			if errors.Is(err, errNoInterface) {
				alias, err = "", nil
			}
			if err != nil {
				return "", fmt.Errorf("wfp: naming interface %d: %w", m.Lo, err)
			}
			f.Matches[i].Alias = alias
		}
		es = append(es, entry{f.V6, f.Fwd, f.Weight, formatWFPFilter(f)})
	}
	sort.Slice(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.v6 != b.v6 {
			return !a.v6
		}
		if a.fwd != b.fwd {
			return !a.fwd
		}
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		return a.line < b.line
	})
	var b strings.Builder
	b.WriteString(p.header() + "\n")
	for _, e := range es {
		b.WriteString(e.line + "\n")
	}
	return b.String(), nil
}

// parse reads a rendered filter: the header, then canonical lines, with every
// block of everything (per family: the persistent and the boot-time one at the
// connect layer, the persistent one at the forward layer) and no line twice.
// The keys are set.
func (p *wfpPF) parse(text string) ([]wfpFilter, error) {
	lines := wfpLines(text)
	if len(lines) == 0 || lines[0] != p.header() {
		return nil, errors.New("wfp: refusing a filter without this provider's header")
	}
	var fs []wfpFilter
	type blockKind struct{ v6, fwd, boot bool }
	seen := map[wfpGUID]bool{}
	blocks := map[blockKind]bool{}
	for _, l := range lines[1:] {
		f, err := parseWFPLine(l)
		if err != nil {
			return nil, err
		}
		f.Key = deriveWFPKey(p.sublayer, l)
		if seen[f.Key] {
			return nil, fmt.Errorf("wfp: %q twice", l)
		}
		seen[f.Key] = true
		if f.Action == wfpBlock && len(f.Matches) == 0 {
			blocks[blockKind{f.V6, f.Fwd, f.Boot}] = true
		}
		fs = append(fs, f)
	}
	for _, v6 := range []bool{false, true} {
		for _, k := range []blockKind{{v6, false, false}, {v6, false, true}, {v6, true, false}} {
			if !blocks[k] {
				return nil, errors.New("wfp: refusing a filter without its blocks of everything")
			}
		}
	}
	return fs, nil
}

func wfpLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Verify compares the rendered text with the one read back, line for line:
// both are canonical, so any difference is a filter that is missing, extra or
// not what was asked for.
func (p *wfpPF) Verify(rendered, readBack string) error {
	if _, err := p.parse(rendered); err != nil {
		return fmt.Errorf("wfp: unrecognized rendered filter: %w", err)
	}
	want, got := wfpLines(rendered), wfpLines(readBack)
	for i := 0; i < len(want) || i < len(got); i++ {
		switch {
		case i >= len(got):
			return fmt.Errorf("wfp: line %d was not read back: %s", i+1, want[i])
		case i >= len(want):
			return fmt.Errorf("wfp: line %d was read back but not rendered: %s", i+1, got[i])
		case want[i] != got[i]:
			return fmt.Errorf("wfp: line %d differs: read back [%s], rendered [%s]", i+1, got[i], want[i])
		}
	}
	return nil
}

// Enable opens a session: it proves the engine runs and answers this process
// (which takes an administrator). There is no switch to turn on.
func (p *wfpPF) Enable() (string, error) {
	if err := p.api.Open(); err != nil {
		return "", fmt.Errorf("wfp: opening the filter engine: %w", err)
	}
	return "wfp", nil
}

// Release does nothing: WFP has no enable references.
func (p *wfpPF) Release(string) error { return nil }

// Enabled is whether the Base Filtering Engine runs: with it stopped no filter
// is evaluated (and the machine has no firewall at all).
func (p *wfpPF) Enabled() (bool, error) { return p.api.Running() }

// Hooked fails unless the provider and the sublayer exist. A filter in the
// sublayer is always evaluated; there is no main ruleset to attach it to.
func (p *wfpPF) Hooked() error {
	prov, sub, err := p.api.Objects()
	if err != nil {
		return err
	}
	if !prov || !sub {
		return fmt.Errorf("wfp: the provider %s or the sublayer %s is missing", p.provider, p.sublayer)
	}
	return nil
}

// Load makes the engine hold exactly the rendered filters, in one transaction
// (review H7): if anything fails, the engine keeps the filter it had. The order
// inside it is still the one that keeps the machine closed at every instant
// were the change not atomic: every missing filter is added first (the blocks
// of everything before any permit), and only then are the stale ones deleted.
// A block is never deleted here (only Flush removes one): a stale block only
// closes more, and the guard reports it.
func (p *wfpPF) Load(anchor, rules string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	want, err := p.parse(rules)
	if err != nil {
		return err
	}
	sort.SliceStable(want, func(i, j int) bool {
		a, b := want[i], want[j]
		if (a.Action == wfpBlock) != (b.Action == wfpBlock) {
			return a.Action == wfpBlock
		}
		return a.Weight > b.Weight
	})
	return p.api.Transaction(func(tx wfpTxn) error {
		prov, sub, err := tx.Objects()
		if err != nil {
			return err
		}
		if !prov {
			if err := tx.AddProvider(); err != nil {
				return fmt.Errorf("wfp: adding the provider: %w", err)
			}
		}
		if !sub {
			if err := tx.AddSublayer(); err != nil {
				return fmt.Errorf("wfp: adding the sublayer: %w", err)
			}
		}
		have, err := tx.Filters()
		if err != nil {
			return err
		}
		present := map[wfpGUID]bool{}
		for _, f := range have {
			present[f.Key] = true
		}
		wanted := map[wfpGUID]bool{}
		for _, f := range want {
			wanted[f.Key] = true
			if present[f.Key] {
				continue
			}
			if err := tx.AddFilter(f); err != nil {
				return fmt.Errorf("wfp: adding %s: %w", formatWFPFilter(f), err)
			}
		}
		// In the text's order, so what a change deletes reads the same way
		// every time.
		sortWFPFilters(have)
		for _, f := range have {
			if wanted[f.Key] || f.Action != wfpPermit {
				continue
			}
			if err := tx.DeleteFilter(f.Key); err != nil {
				return fmt.Errorf("wfp: deleting a stale filter: %w", err)
			}
		}
		return nil
	})
}

// sortWFPFilters puts filters in the canonical text's order: family, connect
// before forward, weight from the highest, then the line.
func sortWFPFilters(fs []wfpFilter) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.V6 != b.V6 {
			return !a.V6
		}
		if a.Fwd != b.Fwd {
			return !a.Fwd
		}
		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}
		return formatWFPFilter(a) < formatWFPFilter(b)
	})
}

// Rules reads the provider's filters back as canonical text; "" when there is
// none.
func (p *wfpPF) Rules(anchor string) (string, error) {
	if err := ownAnchor(anchor); err != nil {
		return "", err
	}
	fs, err := p.api.Filters()
	if err != nil || len(fs) == 0 {
		return "", err
	}
	return p.text(fs)
}

// Flush removes every filter of the provider, whatever it is (permits first,
// the blocks, boot-time ones included, last), then the sublayer and the
// provider, in one transaction (review H7): a teardown that fails half way
// keeps the whole guard, never one family's block without the other's. What is
// already gone is fine: this is also the emergency unblock.
func (p *wfpPF) Flush(anchor string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	return p.api.Transaction(func(tx wfpTxn) error {
		fs, err := tx.Filters()
		if err != nil {
			return err
		}
		sortWFPFilters(fs)
		sort.SliceStable(fs, func(i, j int) bool { return fs[i].Action != wfpBlock && fs[j].Action == wfpBlock })
		for _, f := range fs {
			if err := tx.DeleteFilter(f.Key); err != nil {
				return fmt.Errorf("wfp: deleting filter %s: %w", f.Key, err)
			}
		}
		if err := tx.DeleteSublayer(); err != nil {
			return fmt.Errorf("wfp: deleting the sublayer: %w", err)
		}
		if err := tx.DeleteProvider(); err != nil {
			return fmt.Errorf("wfp: deleting the provider: %w", err)
		}
		return nil
	})
}

// KillStates("foreign") resets the established IPv4 TCP connections that would
// outlive the block: ALE authorises a flow when it starts, so one opened before
// the filter goes on. Run before the capture core starts, it keeps loopback, the
// capture's own subnet and inbound connections (RDP or SSH into this machine),
// the analogue of nft's `ct direction reply`.
//
// IPv6 is left alone: there is no TCB-delete call for it (SetTcpEntry is IPv4
// only). Whether ALE re-authorises such flows when the filter is added is
// measured on a live machine.
func (p *wfpPF) KillStates(policy string) error {
	if policy != "foreign" {
		return fmt.Errorf("wfp: unknown state policy %q", policy)
	}
	rows, err := p.net.TCP4()
	if err != nil {
		return fmt.Errorf("wfp: reading the TCP table: %w", err)
	}
	var errs []error
	for _, r := range foreignTCP(rows) {
		if err := p.net.ResetTCP4(r); err != nil {
			errs = append(errs, fmt.Errorf("wfp: resetting %s -> %s: %w", r.Local, r.Remote, err))
		}
	}
	return errors.Join(errs...)
}

// foreignTCP selects the established connections KillStates resets: neither on
// loopback nor on the capture's subnet, and not accepted by a listener on their
// local address and port (a wildcard listener included).
func foreignTCP(rows []tcpRow) []tcpRow {
	capture := netip.MustParsePrefix(captureInet4).Masked()
	listening := map[netip.AddrPort]bool{}
	for _, r := range rows {
		if r.State == tcpListen {
			listening[r.Local] = true
		}
	}
	var out []tcpRow
	for _, r := range rows {
		a := r.Local.Addr()
		switch {
		case r.State != tcpEstablished, a.IsLoopback(), capture.Contains(a),
			listening[r.Local], listening[netip.AddrPortFrom(netip.IPv4Unspecified(), r.Local.Port())]:
			continue
		}
		out = append(out, r)
	}
	return out
}
