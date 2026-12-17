package domain

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Clash / mihomo YAML: `proxies:` (or `proxy-providers:`) and `rules:`.

// clashBpsRe is bandwidth as Clash writes it: a number of Mbps, or a string
// with a unit ("30 Mbps", "1 Gbps"). Mirrors mbps in clash-yaml.ts.
var clashBpsRe = regexp.MustCompile(`(?i)^\s*(\d+(?:\.\d+)?)\s*(?:([mg])bps)?\s*$`)

// clashMbps reads a Clash bandwidth field as whole Mbps; 0 when it is not one
// or rounds to nothing. sing-box takes whole Mbps, so smaller units are left
// out rather than rounded to nothing.
func clashMbps(v any) int {
	var n float64
	if f, ok := asNum(v); ok {
		n = math.Round(f)
	} else if s, ok := v.(string); ok {
		m := clashBpsRe.FindStringSubmatch(s)
		if m == nil {
			return 0
		}
		f, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0
		}
		if strings.ToLower(m[2]) == "g" {
			f *= 1000
		}
		n = math.Round(f)
	} else {
		return 0
	}
	// Same ceiling as asInt: a bandwidth past it is not a real number of Mbps.
	if n > 0 && n <= math.MaxInt32 {
		return int(n)
	}
	return 0
}

func parseClashYAML(raw string) *Payload {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || flowTooDeep(trimmed, MaxDepth) {
		return nil
	}
	var doc any
	// yaml.v3 refuses documents with excessive aliasing on its own; a decode
	// failure of any kind is "not this format".
	if err := yaml.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil
	}
	root := asRec(doc)
	if root == nil {
		return nil
	}
	proxies, ok := root["proxies"].([]any)
	if !ok {
		proxies, ok = root["proxy-providers"].([]any)
	}
	if !ok {
		return nil
	}
	p := &Payload{Servers: []*Server{}}
	for i, raw := range proxies {
		if i >= MaxEntries {
			p.Skipped = append(p.Skipped, fmt.Sprintf("stopped after %d entries", MaxEntries))
			break
		}
		s, reason := clashProxy(asRec(raw))
		if s == nil {
			if reason != "" {
				p.Skipped = append(p.Skipped, fmt.Sprintf("proxy %d: %s", i+1, reason))
			}
			continue
		}
		p.Servers = append(p.Servers, s)
	}
	if len(p.Servers) == 0 {
		return nil
	}
	p.Routing = parseClashRules(root["rules"])
	return p
}

// clashTLS reads the flat TLS fields. nil when nothing says TLS; forced reads
// them on regardless (hysteria is TLS by definition).
func clashTLS(p map[string]any, forced bool) *Security {
	sni := nonEmpty(asStr(p["servername"]), asStr(p["sni"]))
	fp := asStr(p["client-fingerprint"])
	if !forced && !truthy(p["tls"]) && fp == "" && sni == "" {
		return nil
	}
	if reality := asRec(p["reality-opts"]); reality != nil {
		return &Security{
			Kind: SecurityReality, ServerName: sni,
			PublicKey: asStr(reality["public-key"]), ShortID: asStr(reality["short-id"]), Fingerprint: fp,
		}
	}
	return &Security{
		Kind: SecurityTLS, ServerName: sni,
		ALPN: nonEmptyList(asStrList(p["alpn"])), AllowInsecure: truthy(p["skip-cert-verify"]), Fingerprint: fp,
	}
}

func clashTransport(p map[string]any) *Transport {
	switch network := lower(orDefault(asStr(p["network"]), "tcp")); network {
	case "tcp":
		return &Transport{Kind: TransportTCP}
	case "ws":
		opts := asRec(p["ws-opts"])
		t := &Transport{Kind: TransportWS, Path: orDefault(asStr(opts["path"]), "/")}
		if h := asStr(asRec(opts["headers"])["Host"]); h != "" {
			t.Host = []string{h}
		}
		return t
	case "grpc":
		return &Transport{Kind: TransportGRPC, ServiceName: asStr(asRec(p["grpc-opts"])["grpc-service-name"])}
	case "http":
		opts := asRec(p["http-opts"])
		return &Transport{Kind: TransportHTTP, Path: asStr(opts["path"]), Host: nonEmptyList(asStrList(opts["host"]))}
	case "h2":
		return &Transport{Kind: TransportHTTP, Host: nonEmptyList(asStrList(asRec(p["h2-opts"])["host"]))}
	default:
		return &Transport{Kind: TransportUnsupported, Type: network}
	}
}

// tlsOrDefault is the security for the protocols that are TLS by definition.
func tlsOrDefault(sec *Security) *Security {
	if sec == nil {
		return &Security{Kind: SecurityTLS}
	}
	return sec
}

func clashProxy(p map[string]any) (*Server, string) {
	if p == nil {
		return nil, ""
	}
	kind := lower(asStr(p["type"]))
	host, port := asStr(p["server"]), asPort(p["port"], true)
	// A Mieru entry may give only `port-range`; its first port stands in.
	portRange, first := "", 0
	if kind == "mieru" {
		portRange, first = mieruPortRange(p["port-range"])
		if port == 0 {
			port = first
		}
	}
	if host == "" || port == 0 {
		return nil, "missing server or port"
	}
	s := &Server{Name: asStr(p["name"]), Host: host, Port: port, Raw: compactJSON(p)}
	password, uuid := asStr(p["password"]), asStr(p["uuid"])
	tls := clashTLS(p, false)
	switch kind {
	case "vless":
		if uuid == "" {
			return nil, "vless without a uuid"
		}
		s.Protocol, s.UUID, s.Flow = VLESS, uuid, asStr(p["flow"])
		s.Security, s.Transport = tls, clashTransport(p)
	case "vmess":
		if uuid == "" {
			return nil, "vmess without a uuid"
		}
		s.Protocol, s.UUID = VMess, uuid
		s.AlterID, _ = asInt(p["alterId"], true)
		s.Security, s.Transport = tls, clashTransport(p)
	case "trojan":
		if password == "" {
			return nil, "trojan without a password"
		}
		s.Protocol, s.Password = Trojan, password
		s.Security, s.Transport = tlsOrDefault(tls), clashTransport(p)
	case "ss", "shadowsocks":
		method := asStr(p["cipher"])
		if password == "" || method == "" {
			return nil, "shadowsocks without a cipher or password"
		}
		s.Protocol, s.Method, s.Password, s.Plugin = Shadowsocks, method, password, asStr(p["plugin"])
		if opts := asRec(p["plugin-opts"]); len(opts) > 0 {
			keys := make([]string, 0, len(opts))
			for k := range opts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				v, ok := opts[k].(string)
				if !ok {
					v = compactJSON(opts[k])
				}
				parts = append(parts, k+"="+v)
			}
			s.PluginOpts = strings.Join(parts, ";")
		}
	case "ssr":
		method := asStr(p["cipher"])
		if password == "" || method == "" {
			return nil, "ssr without a cipher or password"
		}
		s.Protocol, s.Method, s.Password = SSR, method, password
		// Like the extension's `str(p.obfs) ?? 'plain'`: only an absent or
		// non-string value takes the default; an explicit string is kept.
		if v, ok := p["obfs"].(string); ok {
			s.Obfs = v
		} else {
			s.Obfs = "plain"
		}
		if v, ok := p["protocol"].(string); ok {
			s.SSRProtocol = v
		} else {
			s.SSRProtocol = "origin"
		}
		s.ObfsParam = asStr(p["obfs-param"])
		s.SSRProtocolParam = asStr(p["protocol-param"])
	case "snell":
		psk := asStr(p["psk"])
		if psk == "" {
			return nil, "snell without a psk"
		}
		s.Protocol, s.PSK = Snell, psk
		s.Version, _ = asInt(p["version"], true)
		if opts := asRec(p["obfs-opts"]); opts != nil {
			if mode := asStr(opts["mode"]); mode == "http" || mode == "tls" {
				s.Obfs = mode
				s.ObfsHost = asStr(opts["host"])
			}
		}
	case "mieru":
		user, carrier := asStr(p["username"]), strings.ToUpper(asStr(p["transport"]))
		if user == "" || password == "" || (carrier != "TCP" && carrier != "UDP") {
			return nil, "mieru without a username, password or TCP/UDP transport"
		}
		s.Protocol, s.User, s.Password, s.MieruTransport, s.PortRange = Mieru, user, password, carrier, portRange
		s.Multiplexing = asStr(p["multiplexing"])
		s.HandshakeMode = asStr(p["handshake-mode"])
		s.TrafficPattern = asStr(p["traffic-pattern"])
	case "hysteria2":
		password = nonEmpty(password, asStr(p["auth"]))
		if password == "" {
			return nil, "hysteria2 without a password"
		}
		s.Protocol, s.Password = Hysteria2, password
		if asStr(p["obfs"]) == "salamander" && asStr(p["obfs-password"]) != "" {
			s.Obfs, s.ObfsPassword = "salamander", asStr(p["obfs-password"])
		}
		s.UpMbps, s.DownMbps = clashMbps(p["up"]), clashMbps(p["down"])
		s.Security = tlsOrDefault(tls)
	case "hysteria":
		s.Protocol = Hysteria
		s.AuthPayload = nonEmpty(asStr(p["auth-str"]), asStr(p["auth_str"]))
		s.Obfs = asStr(p["obfs"])
		s.UpMbps, s.DownMbps = clashMbps(p["up"]), clashMbps(p["down"])
		// Hysteria always runs over TLS: sni, alpn and skip-cert-verify apply
		// without a `tls: true` to switch them on.
		s.Security = clashTLS(p, true)
		// No config builder passes `protocol` on, so a server that expects
		// faketcp or wechat-video never answers the plain UDP dial. It is
		// recorded as an unsupported transport: Unsupported itself is derived
		// (Identify recomputes it), so a reason set here would not survive.
		if over := lower(asStr(p["protocol"])); over != "" && over != "udp" {
			s.Transport = &Transport{Kind: TransportUnsupported, Type: over}
		}
	case "tuic":
		if uuid == "" || password == "" {
			return nil, "tuic without a uuid or password"
		}
		s.Protocol, s.UUID, s.Password = TUIC, uuid, password
		s.CongestionControl = asStr(p["congestion-controller"])
		if m := asStr(p["udp-relay-mode"]); m == "native" || m == "quic" {
			s.UDPRelayMode = m
		}
		s.Security = tlsOrDefault(tls)
	case "wireguard":
		s.Protocol = WireGuard
		s.PrivateKey = nonEmpty(asStr(p["private-key"]), asStr(p["privateKey"]))
		s.PeerPublicKey = nonEmpty(asStr(p["public-key"]), asStr(p["publicKey"]))
		for _, k := range []string{"ip", "ipv6"} {
			if v := asStr(p[k]); v != "" {
				s.LocalAddress = append(s.LocalAddress, v)
			}
		}
		if s.PrivateKey == "" || s.PeerPublicKey == "" || len(s.LocalAddress) == 0 {
			return nil, "wireguard without keys or an address"
		}
		s.PreSharedKey = asStr(p["preshared-key"])
		s.MTU, _ = asInt(p["mtu"], true)
		if awg := asRec(p["amnezia-wg-option"]); awg != nil {
			s.Amnezia = parseAmneziaMap(awg)
		}
	case "openvpn":
		ca := strings.TrimSpace(asStr(p["ca"]))
		if ca == "" {
			return nil, "openvpn without a ca certificate"
		}
		clashOpenVPN(s, p, ca)
	case "ssh":
		user := asStr(p["username"])
		if user == "" {
			return nil, "ssh without a username"
		}
		s.Protocol, s.User, s.Password = SSH, user, password
		s.PrivateKey = asStr(p["private-key"])
	case "socks5":
		s.Protocol, s.SocksVersion = SOCKS, "5"
		s.User, s.Password = asStr(p["username"]), password
	case "http", "https":
		s.Protocol = HTTP
		s.User, s.Password = asStr(p["username"]), password
		if kind == "https" || truthy(p["tls"]) {
			s.Security = &Security{Kind: SecurityTLS}
		}
	default:
		if kind == "" {
			return nil, "missing type"
		}
		return nil, fmt.Sprintf("type %q is not supported", kind)
	}
	return s, ""
}

// parseClashRules reads `rules:` — `KIND,value,ACTION` strings — into the
// three-bucket model. nil when there is no rule list.
func parseClashRules(v any) *Routing {
	rules, ok := v.([]any)
	if !ok {
		return nil
	}
	b := newBuckets()
	var mode RoutingMode
	for _, raw := range rules {
		rule, ok := raw.(string)
		if !ok {
			continue
		}
		parts := strings.Split(rule, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		kind := strings.ToUpper(parts[0])
		value, action := "", ""
		if len(parts) > 1 {
			value = parts[1]
		}
		if len(parts) > 2 {
			action = strings.ToUpper(parts[2])
		}
		dir := toProxy
		switch action {
		case "DIRECT":
			dir = toDirect
		case "REJECT", "BLOCK":
			dir = toBlock
		}
		switch kind {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
			b.domains[dir].add(value)
		case "GEOSITE":
			b.geosite[dir].add(strings.ToLower(value))
		case "GEOIP":
			b.geoip[dir].add(strings.ToLower(value))
		case "MATCH", "FINAL":
			if action == "DIRECT" {
				mode = RoutingRules
			} else {
				mode = RoutingGlobal
			}
		}
	}
	r := b.routing()
	r.Mode = mode
	return r
}

// clashOpenVPN fills an OpenVPN server from a Clash entry, which carries
// mihomo's option names. It mirrors the openvpn case of clash-yaml.ts.
func clashOpenVPN(s *Server, p map[string]any, ca string) {
	s.Protocol, s.CA = OpenVPN, ca
	s.Proto = "udp"
	if ovpnTCPRe.MatchString(asStr(p["proto"])) {
		s.Proto = "tcp"
	}
	text := func(key string) string { return strings.TrimSpace(asStr(p[key])) }
	positive := func(key string) int {
		if n, ok := asInt(p[key], true); ok && n > 0 {
			return n
		}
		return 0
	}
	// YAML reads `password: 1234` as a number; it is still the login.
	login := func(key string) string {
		if f, ok := asNum(p[key]); ok {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return asStr(p[key])
	}
	if c := asStr(p["cipher"]); c != "" {
		s.Cipher = normaliseOvpnCipher(c)
	}
	if a := asStr(p["auth"]); a != "" {
		s.Auth = normaliseOvpnDigest(a)
	}
	// YAML may write `yes` as a boolean.
	lzo := strings.ToLower(asStr(p["comp-lzo"]))
	if p["comp-lzo"] == true {
		lzo = "yes"
	}
	if lzo == "yes" || lzo == "adaptive" {
		s.CompLZO = lzo
	}
	s.Cert, s.Key, s.TLSCrypt = text("cert"), text("key"), text("tls-crypt")
	s.Username, s.Password = login("username"), login("password")
	s.Ping, s.PingRestart, s.MTU = positive("ping"), positive("ping-restart"), positive("mtu")
	s.Raw = serializeOpenVPN(s)
}
