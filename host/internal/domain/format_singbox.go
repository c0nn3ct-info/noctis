package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// sing-box JSON: a config with `outbounds` in the core's own dialect
// (snake_case, `server`/`server_port`, `tls.enabled`) and an optional `route`.

func parseSingBoxJSON(raw string) *Payload {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") || jsonTooDeep(trimmed, MaxDepth) {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil
	}
	outbounds, ok := doc["outbounds"].([]any)
	if !ok {
		return nil
	}
	p := &Payload{Servers: []*Server{}}
	for i, raw := range outbounds {
		if i >= MaxEntries {
			p.Skipped = append(p.Skipped, fmt.Sprintf("stopped after %d entries", MaxEntries))
			break
		}
		ob := asRec(raw)
		s, reason := singBoxOutbound(ob)
		if s == nil {
			if reason != "" {
				p.Skipped = append(p.Skipped, fmt.Sprintf("outbound %d: %s", i+1, reason))
			}
			continue
		}
		p.Servers = append(p.Servers, s)
	}
	if len(p.Servers) == 0 {
		return nil
	}
	p.Routing = ParseSingBoxRoute(asRec(doc["route"]))
	return p
}

// singBoxTLS reads a `tls` block. nil when TLS is off.
func singBoxTLS(tls map[string]any) *Security {
	if tls == nil || !truthy(tls["enabled"]) {
		return nil
	}
	utls := asRec(tls["utls"])
	if reality := asRec(tls["reality"]); reality != nil && truthy(reality["enabled"]) {
		return &Security{
			Kind:        SecurityReality,
			ServerName:  asStr(tls["server_name"]),
			PublicKey:   asStr(reality["public_key"]),
			ShortID:     asStr(reality["short_id"]),
			Fingerprint: asStr(utls["fingerprint"]),
		}
	}
	return &Security{
		Kind:          SecurityTLS,
		ServerName:    asStr(tls["server_name"]),
		ALPN:          nonEmptyList(asStrList(tls["alpn"])),
		AllowInsecure: truthy(tls["insecure"]),
		Fingerprint:   asStr(utls["fingerprint"]),
	}
}

// singBoxTransport reads a `transport` block. Absent means plain TCP; a type
// no core we bundle implements is kept and flagged, as the URI parser does.
func singBoxTransport(t map[string]any) *Transport {
	if t == nil {
		return &Transport{Kind: TransportTCP}
	}
	switch kind := lower(asStr(t["type"])); kind {
	case "ws":
		tr := &Transport{Kind: TransportWS, Path: orDefault(asStr(t["path"]), "/")}
		if h := asStr(asRec(t["headers"])["Host"]); h != "" {
			tr.Host = []string{h}
		}
		return tr
	case "grpc":
		return &Transport{Kind: TransportGRPC, ServiceName: asStr(t["service_name"])}
	case "httpupgrade":
		tr := &Transport{Kind: TransportHTTPUpgrade, Path: orDefault(asStr(t["path"]), "/")}
		if h := asStr(t["host"]); h != "" {
			tr.Host = []string{h}
		}
		return tr
	case "http":
		return &Transport{Kind: TransportHTTP, Path: asStr(t["path"]), Host: nonEmptyList(asStrList(t["host"]))}
	case "quic":
		return &Transport{Kind: TransportQUIC}
	default:
		return &Transport{Kind: TransportUnsupported, Type: kind}
	}
}

// singBoxOutbound maps one outbound. The reason is empty for the plumbing
// outbounds (direct, block, dns, selector) that are not servers and not
// worth a line in the report.
func singBoxOutbound(ob map[string]any) (*Server, string) {
	kind := lower(asStr(ob["type"]))
	proto, known := singBoxTypes[kind]
	if !known {
		return nil, ""
	}
	host := asStr(ob["server"])
	// server_port must be a number in this dialect; a string port is somebody
	// else's format.
	port := asPort(ob["server_port"], false)
	if host == "" || port == 0 {
		return nil, "missing server or server_port"
	}
	s := &Server{
		Protocol: proto, Name: nameOr(asStr(ob["tag"]), host, port),
		Host: host, Port: port, Raw: compactJSON(ob),
		Security: singBoxTLS(asRec(ob["tls"])),
	}
	password, uuid := asStr(ob["password"]), asStr(ob["uuid"])
	switch proto {
	case VLESS:
		if uuid == "" {
			return nil, "vless without a uuid"
		}
		s.UUID, s.Flow = uuid, asStr(ob["flow"])
		s.Transport = singBoxTransport(asRec(ob["transport"]))
	case VMess:
		if uuid == "" {
			return nil, "vmess without a uuid"
		}
		s.UUID = uuid
		s.AlterID, _ = asInt(ob["alter_id"], false)
		s.Transport = singBoxTransport(asRec(ob["transport"]))
	case Trojan:
		if password == "" {
			return nil, "trojan without a password"
		}
		s.Password = password
		s.Transport = singBoxTransport(asRec(ob["transport"]))
	case Shadowsocks:
		method := asStr(ob["method"])
		if method == "" || password == "" {
			return nil, "shadowsocks without a method or password"
		}
		s.Method, s.Password = method, password
		s.Plugin, s.PluginOpts = asStr(ob["plugin"]), asStr(ob["plugin_opts"])
	case Hysteria2:
		if password == "" {
			return nil, "hysteria2 without a password"
		}
		s.Password = password
		if obfs := asRec(ob["obfs"]); asStr(obfs["type"]) == "salamander" && asStr(obfs["password"]) != "" {
			s.Obfs, s.ObfsPassword = "salamander", asStr(obfs["password"])
		}
		s.UpMbps, _ = asInt(ob["up_mbps"], false)
		s.DownMbps, _ = asInt(ob["down_mbps"], false)
	case Naive:
		s.Username, s.Password, s.QUIC = asStr(ob["username"]), password, ob["quic"] == true
		// Only strings are headers; an object with none is no headers at all.
		for name, value := range asRec(ob["extra_headers"]) {
			if v, ok := value.(string); ok {
				if s.ExtraHeaders == nil {
					s.ExtraHeaders = map[string]string{}
				}
				s.ExtraHeaders[name] = v
			}
		}
		// cronet reads no REALITY, so a block that asks for one is plain TLS
		// here. A missing block is TLS too: naive always runs over it.
		if s.Security == nil || s.Security.Kind != SecurityTLS {
			s.Security = &Security{Kind: SecurityTLS}
		}
	case Hysteria:
		s.AuthPayload, s.Obfs = asStr(ob["auth_str"]), asStr(ob["obfs"])
		s.UpMbps, _ = asInt(ob["up_mbps"], false)
		s.DownMbps, _ = asInt(ob["down_mbps"], false)
	case TUIC:
		if uuid == "" || password == "" {
			return nil, "tuic without a uuid or password"
		}
		s.UUID, s.Password = uuid, password
		s.CongestionControl = asStr(ob["congestion_control"])
		if m := asStr(ob["udp_relay_mode"]); m == "native" || m == "quic" {
			s.UDPRelayMode = m
		}
	case WireGuard:
		s.PrivateKey, s.PeerPublicKey = asStr(ob["private_key"]), asStr(ob["peer_public_key"])
		s.LocalAddress = nonEmptyList(asStrList(ob["local_address"]))
		if s.PrivateKey == "" || s.PeerPublicKey == "" || len(s.LocalAddress) == 0 {
			return nil, "wireguard without keys or a local address"
		}
		s.PreSharedKey = asStr(ob["pre_shared_key"])
		s.MTU, _ = asInt(ob["mtu"], false)
		s.Reserved = asIntList(ob["reserved"])
	case AnyTLS:
		if password == "" {
			return nil, "anytls without a password"
		}
		s.Password = password
	case ShadowTLS:
		if password == "" {
			return nil, "shadowtls without a password"
		}
		s.Password = password
		s.Version = 3
		if v, ok := asInt(ob["version"], false); ok && (v == 1 || v == 2) {
			s.Version = v
		}
	case SSH:
		user := asStr(ob["user"])
		if user == "" {
			return nil, "ssh without a user"
		}
		s.User, s.Password, s.PrivateKey = user, password, asStr(ob["private_key"])
	case SOCKS:
		if v := asStr(ob["version"]); v == "4" || v == "4a" || v == "5" {
			s.SocksVersion = v
		}
		s.User, s.Password = asStr(ob["username"]), password
	case HTTP:
		s.User, s.Password = asStr(ob["username"]), password
	}
	return s, ""
}

// singBoxTypes maps outbound types to protocols. Plumbing types are absent on
// purpose.
var singBoxTypes = map[string]Protocol{
	"vless": VLESS, "vmess": VMess, "trojan": Trojan, "shadowsocks": Shadowsocks,
	"hysteria2": Hysteria2, "hysteria": Hysteria, "tuic": TUIC, "wireguard": WireGuard,
	"anytls": AnyTLS, "shadowtls": ShadowTLS, "ssh": SSH, "socks": SOCKS, "http": HTTP, "naive": Naive,
}

// ParseSingBoxRoute reads a `route` block into the three-bucket model. nil when
// there are no rules to read.
func ParseSingBoxRoute(route map[string]any) *Routing {
	rules, ok := route["rules"].([]any)
	if route == nil || !ok {
		return nil
	}
	b := newBuckets()
	for _, raw := range rules {
		rule := asRec(raw)
		dir := toProxy
		switch asStr(rule["outbound"]) {
		case "direct":
			dir = toDirect
		case "block":
			dir = toBlock
		}
		for _, d := range asStrList(rule["domain_suffix"]) {
			b.domains[dir].add(d)
		}
		for _, d := range asStrList(rule["domain"]) {
			b.domains[dir].add(d)
		}
		for _, g := range asStrList(rule["geosite"]) {
			b.geosite[dir].add(g)
		}
		for _, g := range asStrList(rule["geoip"]) {
			b.geoip[dir].add(g)
		}
	}
	r := b.routing()
	switch final := asStr(route["final"]); {
	case final == "direct":
		r.Mode = RoutingRules
	case final != "" && final != "dns-out":
		r.Mode = RoutingGlobal
	}
	return r
}

func nonEmptyList(l []string) []string {
	if len(l) == 0 {
		return nil
	}
	return l
}
