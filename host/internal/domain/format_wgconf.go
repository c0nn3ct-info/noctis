package domain

import (
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// A wg-quick config, the `.conf` file WireGuard panels and providers hand out:
//
//   [Interface]                  [Peer]
//   PrivateKey = …               PublicKey = …
//   Address = 10.0.0.2/32, …     PresharedKey = …   (optional)
//   MTU = 1420   (optional)      Endpoint = host:port
//
// DNS, AllowedIPs and PersistentKeepalive have no say here: the core resolves
// through its own DNS and routes by profile, not by the peer's AllowedIPs.
// AmneziaWG's junk-packet and header fields (Jc, Jmin, S1, H1, …) are read
// too; keys are matched case-insensitively by readWGSections + parseAmnezia.
//
// This mirrors extension/src/lib/subscription-formats/wireguard-conf.ts.

type wgSections struct {
	iface map[string]any
	peer  map[string]any
	name  string
}

var (
	wgInterfaceRe = regexp.MustCompile(`(?im)^\s*\[interface\]\s*$`)
	wgPeerRe      = regexp.MustCompile(`(?im)^\s*\[peer\]\s*$`)
	wgNameRe      = regexp.MustCompile(`(?i)^#\s*name\s*=\s*(.+)$`)
	wgCommentRe   = regexp.MustCompile(`\s+#.*$`)
	wgSectionRe   = regexp.MustCompile(`^\[(\w+)\]$`)
	wgEndpointV6  = regexp.MustCompile(`^\[([^\]]+)\]:(\d+)$`)
	wgEndpoint    = regexp.MustCompile(`^([^:\s]+):(\d+)$`)
)

// isWireGuardConf recognises a wg-quick config by its two sections.
func isWireGuardConf(text string) bool {
	return wgInterfaceRe.MatchString(text) && wgPeerRe.MatchString(text)
}

func readWGSections(text string) wgSections {
	s := wgSections{iface: map[string]any{}, peer: map[string]any{}}
	var current map[string]any
	seenPeer := false
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		// Some exporters keep the tunnel's name in a leading `# Name = …` comment.
		if named := wgNameRe.FindStringSubmatch(line); named != nil && s.name == "" {
			s.name = strings.TrimSpace(named[1])
		}
		content := strings.TrimSpace(wgCommentRe.ReplaceAllString(line, ""))
		if content == "" || strings.HasPrefix(content, "#") || strings.HasPrefix(content, ";") {
			continue
		}
		if section := wgSectionRe.FindStringSubmatch(content); section != nil {
			// Only the first peer: a server is one endpoint.
			switch strings.ToLower(section[1]) {
			case "interface":
				current = s.iface
			case "peer":
				if !seenPeer {
					seenPeer = true
					current = s.peer
				} else {
					current = nil
				}
			default:
				current = nil
			}
			continue
		}
		eq := strings.IndexByte(content, '=')
		if eq == -1 || current == nil {
			continue
		}
		// Values are base64 keys that end in `=`, so split on the first `=` only.
		key := strings.ToLower(strings.TrimSpace(content[:eq]))
		current[key] = strings.TrimSpace(content[eq+1:])
	}
	return s
}

func splitWGEndpoint(raw string) (string, int, bool) {
	m := wgEndpointV6.FindStringSubmatch(raw)
	if m == nil {
		m = wgEndpoint.FindStringSubmatch(raw)
	}
	if m == nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(m[2])
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	return m[1], port, true
}

// wgText returns a section value as text, or "" when absent.
func wgText(m map[string]any, key string) string {
	v, ok := m[key].(string)
	if !ok {
		return ""
	}
	return v
}

func parseWireGuardConf(raw string) *Payload {
	if !isWireGuardConf(raw) {
		return nil
	}
	sec := readWGSections(raw)
	privateKey := wgText(sec.iface, "privatekey")
	peerPublicKey := wgText(sec.peer, "publickey")
	localAddress := splitList(wgText(sec.iface, "address"))
	host, port, ok := splitWGEndpoint(wgText(sec.peer, "endpoint"))
	if privateKey == "" || peerPublicKey == "" || len(localAddress) == 0 || !ok {
		return nil
	}
	name := sec.name
	if name == "" {
		name = host + ":" + strconv.Itoa(port)
	}
	s := &Server{
		Protocol: WireGuard, Name: name, Host: host, Port: port,
		PrivateKey: privateKey, PeerPublicKey: peerPublicKey, LocalAddress: localAddress,
	}
	if psk := wgText(sec.peer, "presharedkey"); psk != "" {
		s.PreSharedKey = psk
	}
	if mtu, ok := wgInteger(wgText(sec.iface, "mtu")); ok && mtu > 0 {
		s.MTU = mtu
	}
	s.Amnezia = parseAmneziaMap(sec.iface)
	// A share link as raw: the server then dedupes against the same server
	// pasted as a link, and the edit dialog round-trips it like any other.
	s.Raw = serializeWireGuard(s)
	return &Payload{Servers: []*Server{s}}
}

// wgInteger mirrors Number(v) for the MTU line: a number written as text,
// accepted only when it is a positive whole number.
func wgInteger(v string) (int, bool) {
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

// --- AmneziaWG fields ---------------------------------------------------------

// amneziaNumberKeys and amneziaStringKeys mirror AMNEZIA_NUMBER_KEYS and
// AMNEZIA_STRING_KEYS in the extension's uri-parsers/wireguard.ts.
var amneziaNumberKeys = map[string]bool{
	"jc": true, "jmin": true, "jmax": true, "s1": true, "s2": true, "s3": true, "s4": true, "itime": true,
}

var amneziaStringKeys = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true,
	"i1": true, "i2": true, "i3": true, "i4": true, "i5": true,
	"j1": true, "j2": true, "j3": true,
}

// amneziaKeys is the canonical order of AMNEZIA_KEYS; the share link and the
// mihomo option both iterate it.
var amneziaKeys = []string{
	"jc", "jmin", "jmax", "s1", "s2", "s3", "s4",
	"h1", "h2", "h3", "h4",
	"i1", "i2", "i3", "i4", "i5",
	"j1", "j2", "j3",
	"itime",
}

// amneziaNumber reads a numeric field: an integer ≥ 0, or a string of digits.
func amneziaNumber(v any) (int, bool) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" || !digitsRe.MatchString(s) {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}
	if s, ok := v.([]byte); ok {
		return amneziaNumber(string(s))
	}
	f, ok := asNum(v)
	if !ok || f != math.Trunc(f) || f < 0 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

// amneziaString reads a text field: a non-empty string, or a number written
// out (H1 = 1 becomes "1").
func amneziaString(v any) (string, bool) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		return s, s != ""
	}
	if s, ok := v.([]byte); ok {
		return amneziaString(string(s))
	}
	f, ok := asNum(v)
	if !ok {
		return "", false
	}
	if f == math.Trunc(f) && f >= math.MinInt64 && f <= math.MaxInt64 {
		return strconv.FormatInt(int64(f), 10), true
	}
	return strconv.FormatFloat(f, 'g', -1, 64), true
}

// parseAmneziaMap reads whatever AmneziaWG fields a .conf section or Clash
// option object carries. Unusable values are skipped; when nothing usable is
// left the result is nil so a plain WireGuard server stays plain.
func parseAmneziaMap(m map[string]any) *AmneziaWG {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := &AmneziaWG{}
	any := false
	for _, rawKey := range keys {
		rawValue := m[rawKey]
		key := strings.ToLower(rawKey)
		if amneziaNumberKeys[key] {
			if n, ok := amneziaNumber(rawValue); ok {
				setAmneziaInt(out, key, n)
				any = true
			}
		} else if amneziaStringKeys[key] {
			if s, ok := amneziaString(rawValue); ok {
				setAmneziaString(out, key, s)
				any = true
			}
		}
	}
	if !any {
		return nil
	}
	return out
}

// parseAmneziaQuery reads the lower-case AmneziaWG query parameters of a
// wireguard:// link, matching AMNEZIA_KEYS.map(k => [k, params.get(k)]).
func parseAmneziaQuery(q query) *AmneziaWG {
	out := &AmneziaWG{}
	any := false
	for _, key := range amneziaKeys {
		if !q.has(key) {
			continue
		}
		raw := q.get(key)
		if amneziaNumberKeys[key] {
			if n, ok := amneziaNumber(raw); ok {
				setAmneziaInt(out, key, n)
				any = true
			}
		} else if s, ok := amneziaString(raw); ok {
			setAmneziaString(out, key, s)
			any = true
		}
	}
	if !any {
		return nil
	}
	return out
}

func setAmneziaInt(a *AmneziaWG, key string, v int) {
	p := new(int)
	*p = v
	switch key {
	case "jc":
		a.JC = p
	case "jmin":
		a.Jmin = p
	case "jmax":
		a.Jmax = p
	case "s1":
		a.S1 = p
	case "s2":
		a.S2 = p
	case "s3":
		a.S3 = p
	case "s4":
		a.S4 = p
	case "itime":
		a.Itime = p
	}
}

func setAmneziaString(a *AmneziaWG, key, v string) {
	p := new(string)
	*p = v
	switch key {
	case "h1":
		a.H1 = p
	case "h2":
		a.H2 = p
	case "h3":
		a.H3 = p
	case "h4":
		a.H4 = p
	case "i1":
		a.I1 = p
	case "i2":
		a.I2 = p
	case "i3":
		a.I3 = p
	case "i4":
		a.I4 = p
	case "i5":
		a.I5 = p
	case "j1":
		a.J1 = p
	case "j2":
		a.J2 = p
	case "j3":
		a.J3 = p
	}
}

// amneziaEntry returns one field as the extension's AmneziaOptions carries it:
// an int or a string when set. A zero number is set, not absent.
func amneziaEntry(a *AmneziaWG, key string) (any, bool) {
	if a == nil {
		return nil, false
	}
	switch key {
	case "jc", "jmin", "jmax", "s1", "s2", "s3", "s4", "itime":
		var p *int
		switch key {
		case "jc":
			p = a.JC
		case "jmin":
			p = a.Jmin
		case "jmax":
			p = a.Jmax
		case "s1":
			p = a.S1
		case "s2":
			p = a.S2
		case "s3":
			p = a.S3
		case "s4":
			p = a.S4
		case "itime":
			p = a.Itime
		}
		if p == nil {
			return nil, false
		}
		return *p, true
	}
	var p *string
	switch key {
	case "h1":
		p = a.H1
	case "h2":
		p = a.H2
	case "h3":
		p = a.H3
	case "h4":
		p = a.H4
	case "i1":
		p = a.I1
	case "i2":
		p = a.I2
	case "i3":
		p = a.I3
	case "i4":
		p = a.I4
	case "i5":
		p = a.I5
	case "j1":
		p = a.J1
	case "j2":
		p = a.J2
	case "j3":
		p = a.J3
	}
	if p == nil {
		return nil, false
	}
	return *p, true
}

// AmneziaOptions renders the set fields for mihomo's amnezia-wg-option. nil
// when nothing is set, so no empty option block is written.
func AmneziaOptions(a *AmneziaWG) map[string]any {
	if a == nil {
		return nil
	}
	out := map[string]any{}
	for _, key := range amneziaKeys {
		if v, ok := amneziaEntry(a, key); ok {
			out[key] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// serializeWireGuard writes the share link the extension stores as a `.conf`
// server's raw, so the same tunnel pasted as a link dedupes and the edit
// dialog round-trips it.
func serializeWireGuard(s *Server) string {
	params := url.Values{}
	params.Set("publickey", s.PeerPublicKey)
	params.Set("address", strings.Join(s.LocalAddress, ","))
	if s.PreSharedKey != "" {
		params.Set("presharedkey", s.PreSharedKey)
	}
	if s.MTU != 0 {
		params.Set("mtu", strconv.Itoa(s.MTU))
	}
	if len(s.Reserved) > 0 {
		parts := make([]string, len(s.Reserved))
		for i, n := range s.Reserved {
			parts[i] = strconv.Itoa(n)
		}
		params.Set("reserved", strings.Join(parts, ","))
	}
	for _, key := range amneziaKeys {
		v, ok := amneziaEntry(s.Amnezia, key)
		if !ok {
			continue
		}
		switch x := v.(type) {
		case int:
			params.Set(key, strconv.Itoa(x))
		case string:
			params.Set(key, x)
		}
	}
	hostPort := s.Host + ":" + strconv.Itoa(s.Port)
	authority := hostPort
	if strings.Contains(s.Host, ":") {
		authority = "[" + s.Host + "]:" + strconv.Itoa(s.Port)
	}
	link := "wireguard://" + url.PathEscape(s.PrivateKey) + "@" + authority
	if q := params.Encode(); q != "" {
		link += "?" + q
	}
	if s.Name != "" && s.Name != hostPort {
		link += "#" + url.PathEscape(s.Name)
	}
	return link
}
