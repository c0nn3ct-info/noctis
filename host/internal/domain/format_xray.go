package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Xray-core JSON. Panels aimed at v2rayN and Happ hand out one complete xray
// config per server — `dns`, `routing`, `inbounds`, `outbounds` and a
// `remarks` display name — instead of a URI list. Credentials sit under
// `settings.vnext` (vless/vmess) or `settings.servers` (everything else),
// transport and TLS under `streamSettings`, all camelCase.
//
// Raw is the outbound's own JSON. The extension rebuilds a share link here so
// its raw-keyed reconciliation stays stable across fetches; this library keys
// on the fingerprint, which the JSON already determines.

// xrayProxyProtocols are the protocols xray itself dials. freedom, blackhole,
// dns and loopback are plumbing every generated config carries.
var xrayProxyProtocols = map[string]Protocol{
	"vless": VLESS, "vmess": VMess, "trojan": Trojan, "shadowsocks": Shadowsocks,
	"socks": SOCKS, "http": HTTP, "wireguard": WireGuard,
}

func parseXrayJSON(raw string) *Payload {
	trimmed := strings.TrimSpace(raw)
	if (!strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{")) || jsonTooDeep(trimmed, MaxDepth) {
		return nil
	}
	var doc any
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return nil
	}
	p := &Payload{Servers: []*Server{}}
	switch d := doc.(type) {
	case []any:
		xrayCollect(d, p)
	case map[string]any:
		// A single config, or a wrapper holding the array under a key.
		var nested []any
		for _, k := range []string{"configs", "data", "servers", "items"} {
			if arr, ok := d[k].([]any); ok {
				nested = arr
				break
			}
		}
		if nested != nil {
			xrayCollect(nested, p)
		} else {
			xrayCollect([]any{d}, p)
		}
	}
	if len(p.Servers) == 0 {
		return nil
	}
	return p
}

func xrayCollect(entries []any, p *Payload) {
	for i, entry := range entries {
		if i >= MaxEntries {
			p.Skipped = append(p.Skipped, fmt.Sprintf("stopped after %d entries", MaxEntries))
			return
		}
		rec := asRec(entry)
		if rec == nil {
			continue
		}
		// A full config (has `outbounds`) or a bare outbound object.
		if outbounds, ok := rec["outbounds"].([]any); ok {
			ob := xrayPickProxy(outbounds, asRec(rec["routing"]), xrayUserInbounds(rec))
			if ob == nil {
				p.Skipped = append(p.Skipped, fmt.Sprintf("config %d: no dialable outbound", i+1))
				continue
			}
			if s := XrayOutboundToServer(ob, nonEmpty(asStr(rec["remarks"]), asStr(rec["name"]))); s != nil {
				p.Servers = append(p.Servers, s)
			} else {
				p.Skipped = append(p.Skipped, fmt.Sprintf("config %d: outbound is incomplete", i+1))
			}
			continue
		}
		if s := XrayOutboundToServer(rec, ""); s != nil {
			p.Servers = append(p.Servers, s)
		}
	}
}

func xraySecurity(ss map[string]any, fallbackSNI string) *Security {
	if ss == nil {
		return nil
	}
	kind := lower(asStr(ss["security"]))
	switch kind {
	case "reality":
		r := asRec(ss["realitySettings"])
		return &Security{
			Kind:        SecurityReality,
			ServerName:  nonEmpty(asStr(r["serverName"]), asStr(r["sni"]), fallbackSNI),
			PublicKey:   nonEmpty(asStr(r["publicKey"]), asStr(r["pbk"])),
			ShortID:     nonEmpty(asStr(r["shortId"]), asStr(r["sid"])),
			Fingerprint: nonEmpty(asStr(r["fingerprint"]), asStr(r["fp"])),
			SpiderX:     nonEmpty(asStr(r["spiderX"]), asStr(r["spx"])),
		}
	case "tls", "xtls":
		t := asRec(ss["tlsSettings"])
		if t == nil {
			t = asRec(ss["xtlsSettings"])
		}
		return &Security{
			Kind:          SecurityTLS,
			ServerName:    asStr(t["serverName"]),
			ALPN:          nonEmptyList(asStrOrList(t["alpn"])),
			Fingerprint:   asStr(t["fingerprint"]),
			AllowInsecure: truthy(t["allowInsecure"]),
		}
	case "", "none":
		return &Security{Kind: SecurityNone}
	default:
		return &Security{Kind: SecurityUnsupported, Type: kind}
	}
}

func xrayTransport(ss map[string]any) *Transport {
	if ss == nil {
		return &Transport{Kind: TransportTCP}
	}
	network := lower(orDefault(asStr(ss["network"]), "tcp"))
	switch network {
	case "tcp", "raw":
		// `raw` is xray's newer name for tcp. An http header disguise is the
		// one tcp variant the model tracks.
		settings := asRec(ss["tcpSettings"])
		if settings == nil {
			settings = asRec(ss["rawSettings"])
		}
		t := &Transport{Kind: TransportTCP}
		if asStr(asRec(settings["header"])["type"]) == "http" {
			t.HeaderType = "http"
		}
		return t
	case "ws":
		w := asRec(ss["wsSettings"])
		headers := asRec(w["headers"])
		t := &Transport{Kind: TransportWS, Path: orDefault(asStr(w["path"]), "/")}
		if h := nonEmpty(asStr(w["host"]), asStr(headers["Host"]), asStr(headers["host"])); h != "" {
			t.Host = []string{h}
		}
		return t
	case "grpc":
		g := asRec(ss["grpcSettings"])
		t := &Transport{Kind: TransportGRPC, ServiceName: asStr(g["serviceName"])}
		if truthy(g["multiMode"]) {
			t.Mode = "multi"
		}
		return t
	case "httpupgrade":
		h := asRec(ss["httpupgradeSettings"])
		t := &Transport{Kind: TransportHTTPUpgrade, Path: orDefault(asStr(h["path"]), "/")}
		if host := asStr(h["host"]); host != "" {
			t.Host = []string{host}
		}
		return t
	case "http", "h2":
		h := asRec(ss["httpSettings"])
		return &Transport{Kind: TransportHTTP, Path: asStr(h["path"]), Host: nonEmptyList(asStrOrList(h["host"]))}
	case "xhttp", "splithttp":
		x := asRec(ss["xhttpSettings"])
		if x == nil {
			x = asRec(ss["splithttpSettings"])
		}
		t := &Transport{Kind: TransportXHTTP, Path: asStr(x["path"]), Mode: asStr(x["mode"])}
		if h := asStr(x["host"]); h != "" {
			t.Host = []string{h}
		}
		// Everything beyond the three named keys (xmux, downloadSettings,
		// xPaddingBytes, headers) is kept as `extra` and merged back when the
		// xray config is built; dropping it can stall the tunnel.
		for k, v := range x {
			if k == "path" || k == "host" || k == "mode" {
				continue
			}
			if t.Extra == nil {
				t.Extra = map[string]any{}
			}
			t.Extra[k] = v
		}
		return t
	case "quic":
		q := asRec(ss["quicSettings"])
		return quicTransport(asStr(q["security"]), asStr(q["key"]), asStr(asRec(q["header"])["type"]))
	case "kcp", "mkcp":
		// finalmask is where xray 26.3 keeps the seed and header, so it wins
		// over the old kcpSettings.
		if fm := asRec(ss["finalmask"]); fm != nil {
			return kcpFromFinalmask(fm["udp"])
		}
		k := asRec(ss["kcpSettings"])
		header := asRec(k["header"])
		return kcpTransport(asStr(k["seed"]), asStr(header["type"]), asStr(header["domain"]))
	default:
		// meek: kept visible in the list, flagged.
		return &Transport{Kind: TransportUnsupported, Type: network}
	}
}

// kcpFromFinalmask is the reverse of compile's mask list: [header mask?, mkcp
// mask] only. Anything else (header-custom, two headers, a missing or misplaced
// mkcp mask, an aes mask without a password) has no field in the model, so the
// server stays listed as unsupported rather than being dialled as another tunnel.
func kcpFromFinalmask(udp any) *Transport {
	unreadable := &Transport{Kind: TransportUnsupported, Type: "kcp+finalmask"}
	list, _ := udp.([]any)
	if len(list) < 1 || len(list) > 2 {
		return unreadable
	}
	last := asRec(list[len(list)-1])
	seed := ""
	switch asStr(last["type"]) {
	case "mkcp-aes128gcm":
		if seed = asStr(asRec(last["settings"])["password"]); seed == "" {
			return unreadable
		}
	case "mkcp-original":
	default:
		return unreadable
	}
	if len(list) == 1 {
		return kcpTransport(seed, "", "")
	}
	head := asRec(list[0])
	for header, maskType := range KCPHeaderMasks {
		if asStr(head["type"]) == maskType {
			return kcpTransport(seed, header, asStr(asRec(head["settings"])["domain"]))
		}
	}
	return unreadable
}

// xrayEndpoint finds the host and port: vless/vmess under settings.vnext[0],
// everything else under settings.servers[0].
func xrayEndpoint(ob map[string]any) (rec map[string]any, host string, port int) {
	settings := asRec(ob["settings"])
	rec = firstRec(settings["vnext"])
	if rec == nil {
		rec = firstRec(settings["servers"])
	}
	if rec == nil {
		return nil, "", 0
	}
	host, port = asStr(rec["address"]), asPort(rec["port"], true)
	if host == "" || port == 0 {
		return nil, "", 0
	}
	return rec, host, port
}

func firstRec(v any) map[string]any {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	return asRec(arr[0])
}

// XrayOutboundToServer maps one xray outbound. name overrides the tag when the
// enclosing config carried `remarks`.
func XrayOutboundToServer(ob map[string]any, name string) *Server {
	protocol := lower(asStr(ob["protocol"]))
	proto, ok := xrayProxyProtocols[protocol]
	if !ok {
		return nil
	}
	settings := asRec(ob["settings"])
	stream := asRec(ob["streamSettings"])
	raw := compactJSON(ob)

	if proto == WireGuard {
		peer := firstRec(settings["peers"])
		ep := asStr(peer["endpoint"])
		at := strings.LastIndexByte(ep, ':')
		host, port := "", 0
		if at > 0 {
			host = strings.TrimSuffix(strings.TrimPrefix(ep[:at], "["), "]")
			port = asPort(ep[at+1:], true)
		}
		s := &Server{
			Protocol: WireGuard, Host: host, Port: port, Raw: raw,
			PrivateKey:    nonEmpty(asStr(settings["secretKey"]), asStr(settings["privateKey"])),
			PeerPublicKey: asStr(peer["publicKey"]),
			LocalAddress:  nonEmptyList(asStrOrList(settings["address"])),
			PreSharedKey:  asStr(peer["preSharedKey"]),
			Reserved:      asIntList(settings["reserved"]),
		}
		s.MTU, _ = asInt(settings["mtu"], false)
		if s.PrivateKey == "" || s.PeerPublicKey == "" || host == "" || port == 0 || len(s.LocalAddress) == 0 {
			return nil
		}
		s.Name = nameOr(nonEmpty(name, asStr(ob["tag"])), host, port)
		return s
	}

	rec, host, port := xrayEndpoint(ob)
	if rec == nil {
		return nil
	}
	user := firstRec(rec["users"])
	s := &Server{
		Protocol: proto, Name: nameOr(nonEmpty(name, asStr(ob["tag"])), host, port),
		Host: host, Port: port, Raw: raw,
	}
	switch proto {
	case VLESS:
		if s.UUID = asStr(user["id"]); s.UUID == "" {
			return nil
		}
		s.Flow, s.Encryption = asStr(user["flow"]), asStr(user["encryption"])
		s.Security, s.Transport = xraySecurity(stream, host), xrayTransport(stream)
	case VMess:
		if s.UUID = asStr(user["id"]); s.UUID == "" {
			return nil
		}
		if aid, ok := asInt(user["alterId"], false); ok {
			s.AlterID = aid
		} else if aid, ok := asInt(user["alterid"], false); ok {
			s.AlterID = aid
		}
		s.Cipher = normalizeCipher(asStr(user["security"]))
		s.Security, s.Transport = xraySecurity(stream, host), xrayTransport(stream)
	case Trojan:
		if s.Password = asStr(rec["password"]); s.Password == "" {
			return nil
		}
		s.Security, s.Transport = xraySecurity(stream, host), xrayTransport(stream)
	case Shadowsocks:
		s.Method, s.Password = asStr(rec["method"]), asStr(rec["password"])
		if s.Method == "" || s.Password == "" {
			return nil
		}
	case SOCKS:
		s.User, s.Password = asStr(user["user"]), asStr(user["pass"])
	case HTTP:
		s.User, s.Password = asStr(user["user"]), asStr(user["pass"])
		s.Security, s.Transport = xraySecurity(stream, host), xrayTransport(stream)
	}
	return s
}

// --- which outbound is the server -----------------------------------------
//
// Xray has no `route.final`: unmatched traffic falls to the first outbound,
// which is why outbounds[0] was the reading for years. It is the wrong one for
// a config that ends in a catch-all rule, and the panels that build a country
// as a balancer over several entry points all do — there the first outbound
// is the balancer's `fallbackTag`, dialled only when every real candidate is
// down.

// xrayRuleMatchers is everything a rule can match on. A rule carrying none of
// them matches all traffic.
var xrayRuleMatchers = []string{"domain", "ip", "port", "sourcePort", "source", "user", "protocol", "attrs"}

func hasMatcher(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case string:
		return x != ""
	}
	return true
}

// xrayUserInbounds is the set of inbound tags a user's traffic arrives on.
// `inboundTag` is the one matcher that does not narrow a rule for our purposes:
// a rule keyed on the config's own socks/http inbounds matches everything its
// user does, and that is how every panel writes its catch-all.
func xrayUserInbounds(cfg map[string]any) map[string]bool {
	out := map[string]bool{}
	inbounds, _ := cfg["inbounds"].([]any)
	for _, raw := range inbounds {
		ib := asRec(raw)
		proto := lower(asStr(ib["protocol"]))
		if tag := asStr(ib["tag"]); tag != "" && (proto == "socks" || proto == "http") {
			out[tag] = true
		}
	}
	return out
}

// xrayCatchAll is the rule that decides where general traffic goes, or nil when
// the config never says. Xray takes the first matching rule, so the first
// catch-all wins.
func xrayCatchAll(routing map[string]any, inbounds map[string]bool) map[string]any {
	rules, _ := routing["rules"].([]any)
	for _, raw := range rules {
		r := asRec(raw)
		if r == nil {
			continue
		}
		narrowed := false
		for _, k := range xrayRuleMatchers {
			if hasMatcher(r[k]) {
				narrowed = true
				break
			}
		}
		if narrowed {
			continue
		}
		// A rule listing networks is a catch-all only if TCP is among them.
		if network := asStr(r["network"]); network != "" {
			hasTCP := false
			for _, n := range strings.Split(network, ",") {
				if lower(n) == "tcp" {
					hasTCP = true
				}
			}
			if !hasTCP {
				continue
			}
		}
		// An inbound this config never defines is somebody else's traffic.
		keyed := asStrOrList(r["inboundTag"])
		if len(keyed) > 0 {
			ours := false
			for _, t := range keyed {
				if inbounds[t] {
					ours = true
				}
			}
			if !ours {
				continue
			}
		}
		return r
	}
	return nil
}

// xrayBalancerPick is the candidate a balancer would dial most of the time.
// leastLoad weighs each by a cost and prefers the cheapest; ties, and a table
// that names none of them, keep the selector's own order. Only candidates the
// config carries count.
func xrayBalancerPick(routing map[string]any, tag string, present func(string) bool) string {
	balancers, _ := routing["balancers"].([]any)
	var bal map[string]any
	for _, raw := range balancers {
		if b := asRec(raw); b != nil && asStr(b["tag"]) == tag {
			bal = b
			break
		}
	}
	if bal == nil {
		return ""
	}
	var selector []string
	for _, t := range asStrList(bal["selector"]) {
		if present(t) {
			selector = append(selector, t)
		}
	}
	if len(selector) == 0 {
		return ""
	}
	costs := map[string]float64{}
	if table, ok := asRec(asRec(bal["strategy"])["settings"])["costs"].([]any); ok {
		for _, raw := range table {
			c := asRec(raw)
			match := asStr(c["match"])
			value, ok := asNum(c["value"])
			// A regexp cost applies to whatever it happens to match; matching
			// it here would be guessing at xray's own matcher.
			if match != "" && ok && !truthy(c["regexp"]) {
				costs[match] = value
			}
		}
	}
	best := selector[0]
	for _, t := range selector {
		if costs[t] < costs[best] {
			best = t
		}
	}
	return best
}

// xrayPickProxy is the proxy outbound of one config: the one its own routing
// sends general traffic to, failing that the first dialable one, preferring the
// conventional `proxy` tag when a config ships several.
func xrayPickProxy(outbounds []any, routing map[string]any, inbounds map[string]bool) map[string]any {
	var candidates []map[string]any
	byTag := map[string]map[string]any{}
	for _, raw := range outbounds {
		o := asRec(raw)
		if o == nil {
			continue
		}
		if _, ok := xrayProxyProtocols[lower(asStr(o["protocol"]))]; !ok {
			continue
		}
		candidates = append(candidates, o)
		if tag := asStr(o["tag"]); tag != "" {
			if _, dup := byTag[tag]; !dup {
				byTag[tag] = o
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	if rule := xrayCatchAll(routing, inbounds); rule != nil {
		if named := asStr(rule["outboundTag"]); named != "" {
			if o, ok := byTag[named]; ok {
				return o
			}
		}
		if balancer := asStr(rule["balancerTag"]); balancer != "" {
			if pick := xrayBalancerPick(routing, balancer, func(t string) bool { _, ok := byTag[t]; return ok }); pick != "" {
				return byTag[pick]
			}
		}
	}
	for _, o := range candidates {
		if lower(asStr(o["tag"])) == "proxy" {
			return o
		}
	}
	return candidates[0]
}
