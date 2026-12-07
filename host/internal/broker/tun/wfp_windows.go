package tun

import (
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"

	"noctis/internal/wf"
)

// NewWFP is the Windows filter: the persistent WFP provider, sublayer and
// filters of design §4.1, letting out the capture core at corePath. The path
// is only needed to render; Flush, Rules and Hooked work without one.
func NewWFP(corePath string) PF {
	return newWFPWith(newWFAPI(wfpProviderID, wfpSublayerID, "Noctis"), winNet{}, corePath, wfpProviderID, wfpSublayerID)
}

// The FWP_E codes the engine answers with for what is absent or present
// already.
const (
	fwpEFilterNotFound   = syscall.Errno(0x80320003)
	fwpEProviderNotFound = syscall.Errno(0x80320005)
	fwpESublayerNotFound = syscall.Errno(0x80320007)
	fwpEAlreadyExists    = syscall.Errno(0x80320009)
)

// wfAPI is wfpAPI over noctis/internal/wf (a copy of github.com/tailscale/wf
// with transactions and provider-scoped enumeration). The session is kept open
// between calls and opened again after any error, so a restart of the engine
// costs one failed call. It is a standard (not dynamic) session: a persistent
// object may not be made in a dynamic one, and nothing it adds is to die with
// the broker.
type wfAPI struct {
	mu       sync.Mutex
	s        *wf.Session
	provider wf.ProviderID
	sublayer wf.SublayerID
	name     string
}

func newWFAPI(provider, sublayer wfpGUID, name string) *wfAPI {
	return &wfAPI{provider: wf.ProviderID(provider), sublayer: wf.SublayerID(sublayer), name: name}
}

// do runs f on the open session. After an error or a panic the session is
// closed, which also aborts a transaction left open.
func (a *wfAPI) do(f func(*wf.Session) error) (err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.s == nil {
		s, err := wf.New(&wf.Options{Name: a.name, Description: "noctis mode 3 fail-closed filter"})
		if err != nil {
			return fmt.Errorf("opening the filter engine: %w", err)
		}
		a.s = s
	}
	ok := false
	defer func() {
		if !ok || err != nil {
			_ = a.s.Close()
			a.s = nil
		}
	}()
	err = f(a.s)
	ok = true
	return err
}

func (a *wfAPI) Open() error { return a.do(func(*wf.Session) error { return nil }) }

// close ends the session, for a caller that opened one only to look.
func (a *wfAPI) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.s != nil {
		_ = a.s.Close()
		a.s = nil
	}
}

// CountWFPFilters is how many filters the Noctis sublayer holds, for doctor.
// It reads through a session of its own and changes nothing; an engine that
// refuses the listing (it needs an administrator) is ErrWFPDenied.
func CountWFPFilters() (int, error) {
	a := newWFAPI(wfpProviderID, wfpSublayerID, "Noctis")
	defer a.close()
	fs, err := a.Filters()
	if wfpDenied(err) {
		return 0, fmt.Errorf("%w: %v", ErrWFPDenied, err)
	}
	return len(fs), err
}

// Running asks the service manager for BFE's state; it takes no privilege, so
// it also answers when the engine refuses a session.
func (a *wfAPI) Running() (bool, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, fmt.Errorf("opening the service manager: %w", err)
	}
	defer windows.CloseServiceHandle(m)
	name, _ := windows.UTF16PtrFromString("BFE")
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false, fmt.Errorf("opening the BFE service: %w", err)
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(s, &st); err != nil {
		return false, fmt.Errorf("querying the BFE service: %w", err)
	}
	return st.CurrentState == windows.SERVICE_RUNNING, nil
}

func (a *wfAPI) Objects() (provider, sublayer bool, err error) {
	err = a.do(func(s *wf.Session) error {
		var err error
		provider, sublayer, err = wfSession{a, s}.Objects()
		return err
	})
	return provider, sublayer, err
}

func (a *wfAPI) Filters() ([]wfpFilter, error) {
	var out []wfpFilter
	err := a.do(func(s *wf.Session) error {
		var err error
		out, err = wfSession{a, s}.Filters()
		return err
	})
	return out, err
}

func (a *wfAPI) Transaction(f func(wfpTxn) error) error {
	return a.do(func(s *wf.Session) error {
		return s.Transaction(func() error { return f(wfSession{a, s}) })
	})
}

// AppID is FwpmGetAppIdFromFileName0: the file's path in device form, which is
// what ALE_APP_ID holds and what reads back.
func (a *wfAPI) AppID(path string) (string, error) { return wf.AppID(path) }

// wfSession is the engine on one open session, inside a transaction or not;
// wfAPI holds its lock while one is in use.
type wfSession struct {
	a *wfAPI
	s *wf.Session
}

// Objects fails for a provider or sublayer of ours that is not persistent: it
// would vanish with the engine, and only something else could have made it.
func (w wfSession) Objects() (provider, sublayer bool, err error) {
	ps, err := w.s.Providers()
	if err != nil {
		return false, false, err
	}
	for _, p := range ps {
		if p.ID == w.a.provider {
			if !p.Persistent {
				return false, false, fmt.Errorf("wfp: the provider %s is not persistent", wfpGUID(w.a.provider))
			}
			provider = true
		}
	}
	sls, err := w.s.Sublayers()
	if err != nil {
		return false, false, err
	}
	for _, sl := range sls {
		if sl.ID == w.a.sublayer {
			if !sl.Persistent {
				return false, false, fmt.Errorf("wfp: the sublayer %s is not persistent", wfpGUID(w.a.sublayer))
			}
			sublayer = true
		}
	}
	return provider, sublayer, nil
}

func ignore(err error, code syscall.Errno) error {
	if errors.Is(err, code) {
		return nil
	}
	return err
}

// AddProvider makes the provider. It has no ServiceName: with one, its
// persistent filters would load only while that service is set to start
// automatically.
func (w wfSession) AddProvider() error {
	return ignore(w.s.AddProvider(&wf.Provider{ID: w.a.provider, Name: w.a.name,
		Description: "noctis mode 3: the machine leaves only through the capture", Persistent: true}), fwpEAlreadyExists)
}

// AddSublayer makes the sublayer at the highest weight, as WireGuard and
// Mullvad do. Across sublayers a block overrides a permit, so the weight only
// orders evaluation; it is what lets our hard permit be seen first.
func (w wfSession) AddSublayer() error {
	return ignore(w.s.AddSublayer(&wf.Sublayer{ID: w.a.sublayer, Name: w.a.name,
		Description: "noctis mode 3 filters", Persistent: true, Provider: w.a.provider, Weight: 0xFFFF}), fwpEAlreadyExists)
}

// wfpLayers are the layers the filter uses: the connect layer for what this
// machine sends, the forward layer for what it routes.
var wfpLayers = []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6, wf.LayerIPForwardV4, wf.LayerIPForwardV6}

// Filters reads the provider's filters in the layers it uses, through the
// provider's enumeration template: foreign filters are never parsed, so one the
// library cannot read elsewhere on the system cannot fail the guard (W4 risk).
// A filter of ours in another sublayer reads back marked, so it never verifies.
func (w wfSession) Filters() ([]wfpFilter, error) {
	rs, err := w.s.RulesFor(w.a.provider, wfpLayers...)
	if err != nil {
		return nil, err
	}
	out := make([]wfpFilter, 0, len(rs))
	for _, r := range rs {
		out = append(out, fromRule(r, w.a.sublayer))
	}
	return out, nil
}

func (w wfSession) AddFilter(f wfpFilter) error {
	r, err := toRule(f)
	if err != nil {
		return err
	}
	r.Sublayer, r.Provider = w.a.sublayer, w.a.provider
	r.Name = w.a.name
	r.Description = formatWFPFilter(f)
	return w.s.AddRule(r)
}

func (w wfSession) DeleteFilter(k wfpGUID) error {
	return ignore(w.s.DeleteRule(wf.RuleID(k)), fwpEFilterNotFound)
}

func (w wfSession) DeleteSublayer() error {
	return ignore(w.s.DeleteSublayer(w.a.sublayer), fwpESublayerNotFound)
}

func (w wfSession) DeleteProvider() error {
	return ignore(w.s.DeleteProvider(w.a.provider), fwpEProviderNotFound)
}

// knownSDs are the condition values of wfpSystemSDDL and wfpDHCPSDDL, each
// with the SDDL Windows writes for it, which a descriptor read back is
// compared with: the engine hands back a descriptor, and its SDDL need not be
// spelled as the constant is.
var knownSDs = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, c := range []string{wfpSystemSDDL, wfpDHCPSDDL} {
		if sd, err := windows.SecurityDescriptorFromString(c); err == nil {
			out[sd.String()] = c
		}
	}
	return out
})

// sddl is a read-back descriptor's SDDL, the constant's own spelling when it
// is one of the known descriptors.
func sddl(sd *windows.SECURITY_DESCRIPTOR) string {
	s := sd.String()
	if c, ok := knownSDs()[s]; ok && s != "" {
		return c
	}
	return s
}

// toRule is the library's form of a filter. A port range or ICMP type range
// takes the range match; the addresses are prefixes matched for equality, as
// WFP compares an FWP_V4/V6_ADDR_MASK.
func toRule(f wfpFilter) (*wf.Rule, error) {
	r := &wf.Rule{ID: wf.RuleID(f.Key), Weight: f.Weight, HardAction: f.Hard,
		Persistent: f.Persistent, BootTime: f.Boot, Action: wf.ActionBlock}
	switch {
	case f.Fwd && f.V6:
		r.Layer = wf.LayerIPForwardV6
	case f.Fwd:
		r.Layer = wf.LayerIPForwardV4
	case f.V6:
		r.Layer = wf.LayerALEAuthConnectV6
	default:
		r.Layer = wf.LayerALEAuthConnectV4
	}
	if f.Action == wfpPermit {
		r.Action = wf.ActionPermit
	}
	for _, m := range f.Matches {
		var c *wf.Match
		switch m.Field {
		case wfpApp:
			c = &wf.Match{Field: wf.FieldALEAppID, Op: wf.MatchTypeEqual, Value: m.Str}
		case wfpUser:
			// FWP_SECURITY_DESCRIPTOR_TYPE, matched FWP_MATCH_EQUAL, as
			// WireGuard's service permit does.
			sd, err := windows.SecurityDescriptorFromString(m.Str)
			if err != nil {
				return nil, fmt.Errorf("the user condition %q: %w", m.Str, err)
			}
			c = &wf.Match{Field: wf.FieldALEUserID, Op: wf.MatchTypeEqual, Value: sd}
		case wfpLoopback:
			c = &wf.Match{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsAllSet, Value: wf.ConditionFlagIsLoopback}
		case wfpIface:
			c = &wf.Match{Field: wf.FieldIPLocalInterface, Op: wf.MatchTypeEqual, Value: m.Lo}
		case wfpOutIface:
			c = &wf.Match{Field: wf.FieldIPForwardInterface, Op: wf.MatchTypeEqual, Value: m.Lo}
		case wfpProto:
			c = &wf.Match{Field: wf.FieldIPProtocol, Op: wf.MatchTypeEqual, Value: uint8(m.Lo)}
		case wfpLocalPort, wfpRemotePort:
			// FWPM_CONDITION_ICMP_TYPE and _CODE are these two fields.
			field := wf.FieldIPLocalPort
			if m.Field == wfpRemotePort {
				field = wf.FieldIPRemotePort
			}
			c = &wf.Match{Field: field, Op: wf.MatchTypeEqual, Value: uint16(m.Lo)}
			if m.Range {
				c.Op, c.Value = wf.MatchTypeRange, wf.Range{From: uint16(m.Lo), To: uint16(m.Hi)}
			}
		case wfpRemote:
			c = &wf.Match{Field: wf.FieldIPRemoteAddress, Op: wf.MatchTypeEqual, Value: m.Prefix}
		case wfpDest:
			c = &wf.Match{Field: wf.FieldIPDestinationAddress, Op: wf.MatchTypeEqual, Value: m.Prefix}
		default:
			return nil, fmt.Errorf("wfp: no condition for field %d", m.Field)
		}
		r.Conditions = append(r.Conditions, c)
	}
	return r, nil
}

// fromRule reads a filter back into the line grammar. Anything the grammar has
// no word for (a foreign layer, action or condition, another sublayer, a value
// the library could not read) makes the filter "unknown", which never
// verifies.
func fromRule(r *wf.Rule, sublayer wf.SublayerID) wfpFilter {
	f := wfpFilter{Key: wfpGUID(r.ID), Weight: r.Weight, Hard: r.HardAction, Persistent: r.Persistent, Boot: r.BootTime}
	var odd []string
	switch r.Layer {
	case wf.LayerALEAuthConnectV4:
	case wf.LayerALEAuthConnectV6:
		f.V6 = true
	case wf.LayerIPForwardV4:
		f.Fwd = true
	case wf.LayerIPForwardV6:
		f.V6, f.Fwd = true, true
	default:
		odd = append(odd, "layer "+r.Layer.String())
	}
	if r.Sublayer != sublayer {
		odd = append(odd, "sublayer "+r.Sublayer.String())
	}
	switch r.Action {
	case wf.ActionBlock:
		f.Action = wfpBlock
	case wf.ActionPermit:
		f.Action = wfpPermit
	default:
		f.Action = wfpActionOther
		odd = append(odd, fmt.Sprintf("action %#x", uint32(r.Action)))
	}
	if r.BootTime && r.Persistent {
		odd = append(odd, "boot-time and persistent")
	}
	if r.Disabled {
		odd = append(odd, "disabled")
	}
	for _, c := range r.Conditions {
		m, ok := fromMatch(c)
		if !ok {
			odd = append(odd, c.String())
			continue
		}
		f.Matches = append(f.Matches, m)
	}
	if len(odd) > 0 {
		f.Odd = fmt.Sprint(odd)
	}
	return f
}

func fromMatch(c *wf.Match) (wfpMatch, bool) {
	switch c.Field {
	case wf.FieldALEAppID:
		if s, ok := c.Value.(string); ok && c.Op == wf.MatchTypeEqual {
			return wfpMatch{Field: wfpApp, Str: s}, true
		}
	case wf.FieldALEUserID:
		if sd, ok := c.Value.(*windows.SECURITY_DESCRIPTOR); ok && sd != nil && c.Op == wf.MatchTypeEqual {
			if s := sddl(sd); s != "" {
				return wfpMatch{Field: wfpUser, Str: s}, true
			}
		}
	case wf.FieldFlags:
		if v, ok := c.Value.(uint32); ok && c.Op == wf.MatchTypeFlagsAllSet && v == uint32(wf.ConditionFlagIsLoopback) {
			return wfpMatch{Field: wfpLoopback}, true
		}
	case wf.FieldIPLocalInterface, wf.FieldIPForwardInterface:
		field := wfpIface
		if c.Field == wf.FieldIPForwardInterface {
			field = wfpOutIface
		}
		if v, ok := c.Value.(uint64); ok && c.Op == wf.MatchTypeEqual {
			return wfpMatch{Field: field, Lo: v}, true
		}
	case wf.FieldIPProtocol:
		if v, ok := c.Value.(uint8); ok && c.Op == wf.MatchTypeEqual {
			return wfpMatch{Field: wfpProto, Lo: uint64(v), Hi: uint64(v)}, true
		}
	case wf.FieldIPLocalPort, wf.FieldIPRemotePort:
		field := wfpLocalPort
		if c.Field == wf.FieldIPRemotePort {
			field = wfpRemotePort
		}
		switch v := c.Value.(type) {
		case uint16:
			if c.Op == wf.MatchTypeEqual {
				return wfpMatch{Field: field, Lo: uint64(v), Hi: uint64(v)}, true
			}
		case wf.Range:
			lo, ok1 := v.From.(uint16)
			hi, ok2 := v.To.(uint16)
			if ok1 && ok2 && c.Op == wf.MatchTypeRange {
				return wfpMatch{Field: field, Lo: uint64(lo), Hi: uint64(hi), Range: true}, true
			}
		}
	case wf.FieldIPRemoteAddress, wf.FieldIPDestinationAddress:
		field := wfpRemote
		if c.Field == wf.FieldIPDestinationAddress {
			field = wfpDest
		}
		if p, ok := c.Value.(netip.Prefix); ok && c.Op == wf.MatchTypeEqual {
			return wfpMatch{Field: field, Prefix: p}, true
		}
	}
	return wfpMatch{}, false
}

// winNet is netAPI over iphlpapi (winnet_windows.go).
type winNet struct{}

func (winNet) AliasToLUID(alias string) (uint64, error) { return aliasToLUID(alias) }
func (winNet) LUIDToAlias(luid uint64) (string, error)  { return luidToAlias(luid) }
func (winNet) Adapters() ([]netAdapter, error)          { return listAdapters() }
func (winNet) TCP4() ([]tcpRow, error)                  { return tcp4Table() }
func (winNet) ResetTCP4(r tcpRow) error                 { return resetTCP4(r) }
