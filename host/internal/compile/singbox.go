package compile

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"noctis/internal/domain"
)

// sing-box, in both schemas. The modern one (≥ 1.12) has typed DNS servers,
// route rule actions and remote rule-sets; the legacy one has DNS addresses,
// the special block/dns outbounds and inbound sniffing. A config in the wrong
// schema does not start.

const (
	geositeRuleSetBase = "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set"
	geoipRuleSetBase   = "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set"
)

// singBoxConfig is the modern document, fields in the order a reader expects.
type singBoxConfig struct {
	Log          map[string]any   `json:"log"`
	DNS          map[string]any   `json:"dns"`
	Inbounds     []map[string]any `json:"inbounds"`
	Outbounds    []map[string]any `json:"outbounds"`
	Route        map[string]any   `json:"route"`
	Experimental map[string]any   `json:"experimental,omitempty"`
}

func (b *builder) singBox(s *domain.Server) ([]byte, error) {
	b.noteLosses(s)
	proxy, err := b.singBoxOutbound(s)
	if err != nil {
		return nil, err
	}
	// The resolver that looks the proxy server's own name up dials for itself;
	// unbound, it follows the default route into whatever VPN is there and gets
	// that VPN's answer, and in mode 3 it must leave through the gateway like
	// everything else.
	direct := b.dial(map[string]any{"tag": "dns-direct", "type": "udp", "server": b.opts.DNSDirect})
	rules := []map[string]any{
		{"action": "sniff"},
		{"protocol": "dns", "action": "hijack-dns"},
	}
	var ruleSets []map[string]any
	final := b.directTag()
	if b.opts.Mode == domain.RoutingGlobal {
		final = ProxyTag
	}
	if b.opts.Mode == domain.RoutingRules && b.opts.Routing != nil {
		imported, sets := b.singBoxRules(b.opts.Routing)
		rules = append(rules, imported...)
		ruleSets = sets
	}
	route := map[string]any{
		// The proxy server's own host is resolved by a direct public resolver:
		// not the remote one (circular: the tunnel is not up), and not the
		// `local` type, which on macOS reads a placeholder resolv.conf and
		// dials [::1]:53.
		"default_domain_resolver": map[string]any{"server": "dns-direct", "strategy": "prefer_ipv4"},
		"rules":                   rules,
		"final":                   final,
	}
	if len(ruleSets) > 0 {
		route["rule_set"] = ruleSets
	}
	cfg := singBoxConfig{
		Log: map[string]any{"level": b.opts.LogLevel},
		DNS: map[string]any{
			// The remote resolver rides the proxy even in mode 3 (the proxy itself
			// leaves through the gateway): pointing it at the gateway would leak
			// the user's DNS outside the tunnel.
			"servers": []map[string]any{typedDNSServer("remote", b.opts.DNSRemote, ProxyTag), direct},
			"final":   "remote",
		},
		Inbounds:  b.singBoxInbounds(false),
		Outbounds: []map[string]any{proxy, b.directOutbound()},
		Route:     route,
	}
	if api := b.opts.ClashAPI; api != nil {
		cfg.Experimental = map[string]any{"clash_api": map[string]any{"external_controller": api.Addr, "secret": api.Secret}}
	}
	return marshalJSON(cfg)
}

func (b *builder) singBoxLegacy(s *domain.Server) ([]byte, error) {
	b.noteLosses(s)
	if b.opts.ClashAPI != nil {
		b.warn("a sing-box older than 1.12 has no Clash API; live stats are unavailable")
	}
	proxy, err := b.singBoxOutbound(s)
	if err != nil {
		return nil, err
	}
	rules := []map[string]any{{"protocol": "dns", "outbound": "dns-out"}}
	final := "direct"
	if b.opts.Mode == domain.RoutingGlobal {
		final = ProxyTag
	}
	if b.opts.Mode == domain.RoutingRules && b.opts.Routing != nil {
		rules = append(rules, b.singBoxLegacyRules(b.opts.Routing)...)
	}
	cfg := singBoxConfig{
		Log: map[string]any{"level": b.opts.LogLevel},
		DNS: map[string]any{
			"servers": []map[string]any{
				{"tag": "remote", "address": b.opts.DNSRemote, "detour": ProxyTag},
				{"tag": "local", "address": "local", "detour": "direct"},
			},
			"rules":    []map[string]any{{"outbound": []string{"any"}, "server": "local"}},
			"strategy": "prefer_ipv4",
			"final":    "remote",
		},
		Inbounds: b.singBoxInbounds(true),
		Outbounds: []map[string]any{
			proxy, {"type": "direct", "tag": "direct"}, {"type": "block", "tag": "block"}, {"type": "dns", "tag": "dns-out"},
		},
		Route: map[string]any{"rules": rules, "final": final},
	}
	return marshalJSON(cfg)
}

// singBoxInbounds renders the endpoints. The legacy schema sniffs on the
// inbound; the modern one does it as a route action. An endpoint with users
// accepts only them: in mode 3 the upstream is on loopback, where any local
// process could otherwise hand it traffic.
func (b *builder) singBoxInbounds(legacy bool) []map[string]any {
	out := make([]map[string]any, 0, len(b.opts.Endpoints))
	for _, e := range b.opts.Endpoints {
		ib := map[string]any{"type": string(e.Kind), "tag": e.Tag, "listen": e.Listen, "listen_port": e.Port}
		if len(e.Users) > 0 {
			users := make([]map[string]any, 0, len(e.Users))
			for _, u := range e.Users {
				users = append(users, map[string]any{"username": u.Username, "password": u.Password})
			}
			ib["users"] = users
		}
		if legacy {
			ib["sniff"] = true
		}
		out = append(out, ib)
	}
	return out
}

// singBoxTUNInbound renders one tun inbound in the modern schema. The v6
// address is included only when the IPv6 policy is not "block".
func singBoxTUNInbound(e Endpoint, ipv6 string) map[string]any {
	ib := map[string]any{"type": "tun", "tag": e.Tag}
	addrs := []string{e.Inet4Address}
	if e.Inet6Address != "" && ipv6 != "block" {
		addrs = append(addrs, e.Inet6Address)
	}
	ib["address"] = addrs
	if e.MTU > 0 {
		ib["mtu"] = e.MTU
	}
	if e.Stack != "" {
		ib["stack"] = e.Stack
	}
	ib["auto_route"] = e.AutoRoute
	ib["strict_route"] = e.StrictRoute
	return ib
}

// SingBoxTUNInbound renders a tun endpoint in the modern (1.12+) schema, with
// the v6 address dropped when ipv6 is "block". It is the serialiser the broker's
// capture config uses — the only tun inbound there is: the capture always runs
// the pinned modern sing-box, so the legacy spelling is never wanted.
func SingBoxTUNInbound(e Endpoint, ipv6 string) map[string]any {
	return singBoxTUNInbound(e, ipv6)
}

// dial pins how a socket the core opens for itself leaves the machine: through
// the gateway in mode 3, else on the bound interface when one is set. A gateway
// config binds nothing — the broker is what leaves, on its own route.
func (b *builder) dial(m map[string]any) map[string]any {
	switch {
	case b.opts.Gateway != nil:
		m["detour"] = GatewayTag
	case b.opts.BindInterface != "":
		m["bind_interface"] = b.opts.BindInterface
	}
	return m
}

// directTag is the outbound "do not proxy" means. In mode 3 there is no direct
// outbound to name: the filter would block it, so direct traffic goes to the
// gateway, which leaves direct from the broker.
func (b *builder) directTag() string {
	if b.opts.Gateway != nil {
		return GatewayTag
	}
	return "direct"
}

// directOutbound is the outbound directTag names: the broker's SOCKS gateway on
// loopback in mode 3, the core's own direct dialer otherwise.
func (b *builder) directOutbound() map[string]any {
	gw := b.opts.Gateway
	if gw == nil {
		return map[string]any{"type": "direct", "tag": "direct"}
	}
	return map[string]any{
		"type": "socks", "tag": GatewayTag, "version": "5",
		"server": DefaultListen, "server_port": gw.Port,
		"username": gw.User, "password": gw.Pass,
	}
}

// marshalJSON renders a document. The values are strings, numbers, lists and
// maps of those, so the encoder cannot fail on them.
func marshalJSON(v any) ([]byte, error) {
	data, _ := json.MarshalIndent(v, "", "  ")
	return append(data, '\n'), nil
}

var dnsURLRe = regexp.MustCompile(`(?i)^([a-z0-9]+)://([^/:]+)(?::(\d+))?(/.*)?$`)

// typedDNSServer turns the remote-DNS URL a user stores (https://1.1.1.1/dns-query,
// tls://9.9.9.9, a bare host) into a 1.12 typed server.
func typedDNSServer(tag, address, detour string) map[string]any {
	out := map[string]any{"tag": tag, "detour": detour}
	m := dnsURLRe.FindStringSubmatch(address)
	if m == nil {
		out["type"], out["server"] = "udp", address
		return out
	}
	byScheme := map[string]string{"https": "https", "h3": "h3", "tls": "tls", "quic": "quic", "tcp": "tcp", "udp": "udp"}
	t := byScheme[strings.ToLower(m[1])]
	if t == "" {
		t = "https"
	}
	out["type"], out["server"] = t, m[2]
	if m[3] != "" {
		if p, err := strconv.Atoi(m[3]); err == nil {
			out["server_port"] = p
		}
	}
	// /dns-query is the DoH default path; only a different one is written.
	if m[4] != "" && m[4] != "/dns-query" && (t == "https" || t == "h3") {
		out["path"] = m[4]
	}
	return out
}

// quicALPN is what a v2ray QUIC link without an ALPN is dialled with. sing-box
// defaults to h3 alone, which a server that offers no ALPN refuses; this list
// connected to v2ray v5 and Xray 1.8.24 alike, including one that pins h3.
var quicALPN = []string{"h3", "h2", "http/1.1"}

// tlsCarrier is what the TLS layer rides on, which decides what sing-box takes.
type tlsCarrier int

const (
	// tlsOverTCP takes a uTLS fingerprint.
	tlsOverTCP tlsCarrier = iota
	// tlsOverQUIC is Hysteria, Hysteria 2 and TUIC. sing-box's QUIC client takes
	// standard TLS only: a uTLS fingerprint passes `check` and then fails every
	// connection with "unsupported usage for uTLS".
	tlsOverQUIC
	// tlsOverV2rayQUIC is the v2ray QUIC transport: standard TLS as above, plus
	// quicALPN when the server names no ALPN.
	tlsOverV2rayQUIC
)

// carrierOf picks the server's tlsCarrier.
func carrierOf(s *domain.Server) tlsCarrier {
	switch {
	case s.Transport != nil && s.Transport.Kind == domain.TransportQUIC:
		return tlsOverV2rayQUIC
	case s.Protocol == domain.Hysteria2, s.Protocol == domain.Hysteria, s.Protocol == domain.TUIC:
		return tlsOverQUIC
	}
	return tlsOverTCP
}

// singBoxTLS renders the TLS layer. nil when there is none.
func singBoxTLS(sec *domain.Security, host string, carrier tlsCarrier) map[string]any {
	if sec == nil || sec.Kind == domain.SecurityNone {
		return nil
	}
	tls := map[string]any{"enabled": true}
	if carrier == tlsOverTCP {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fingerprintOr(sec)}
	}
	if sec.Kind == domain.SecurityReality {
		tls["server_name"] = sec.ServerName
		reality := map[string]any{"enabled": true, "public_key": sec.PublicKey}
		if sec.ShortID != "" {
			reality["short_id"] = sec.ShortID
		}
		tls["reality"] = reality
		return tls
	}
	if sni := serverNameOr(sec, host); sni != "" {
		tls["server_name"] = sni
	}
	if len(sec.ALPN) > 0 {
		tls["alpn"] = sec.ALPN
	} else if carrier == tlsOverV2rayQUIC {
		tls["alpn"] = slices.Clone(quicALPN)
	}
	if sec.AllowInsecure {
		tls["insecure"] = true
	}
	return tls
}

// singBoxTransport renders the stream layer. Plain TCP is no transport block.
func singBoxTransport(t *domain.Transport) map[string]any {
	if t == nil {
		return nil
	}
	switch t.Kind {
	case domain.TransportWS:
		out := map[string]any{"type": "ws", "path": t.Path}
		if h := t.FirstHost(); h != "" {
			out["headers"] = map[string]any{"Host": h}
		}
		return out
	case domain.TransportGRPC:
		return map[string]any{"type": "grpc", "service_name": t.ServiceName}
	case domain.TransportHTTPUpgrade:
		out := map[string]any{"type": "httpupgrade", "path": t.Path}
		if h := t.FirstHost(); h != "" {
			out["host"] = h
		}
		return out
	case domain.TransportHTTP:
		out := map[string]any{"type": "http"}
		if t.Path != "" {
			out["path"] = t.Path
		}
		if len(t.Host) > 0 {
			out["host"] = t.Host
		}
		return out
	case domain.TransportQUIC:
		return map[string]any{"type": "quic"}
	}
	return nil
}

// singBoxOutbound renders the server. The support check ran before this, so an
// unsupported feature here is a programming error, reported as one.
func (b *builder) singBoxOutbound(s *domain.Server) (map[string]any, error) {
	ob := map[string]any{"type": string(s.Protocol), "tag": ProxyTag, "server": s.Host, "server_port": s.Port}
	tls := singBoxTLS(effectiveSecurity(s), s.Host, carrierOf(s))
	transport := singBoxTransport(s.Transport)
	setIf := func(k string, v string) {
		if v != "" {
			ob[k] = v
		}
	}
	setIfInt := func(k string, v int) {
		if v != 0 {
			ob[k] = v
		}
	}
	withTLS := func() {
		if tls != nil {
			ob["tls"] = tls
		}
	}
	withTransport := func() {
		if transport != nil {
			ob["transport"] = transport
		}
	}
	switch s.Protocol {
	case domain.VLESS:
		ob["uuid"], ob["packet_encoding"] = s.UUID, "xudp"
		setIf("flow", s.Flow)
		withTLS()
		withTransport()
	case domain.VMess:
		ob["uuid"], ob["security"], ob["alter_id"] = s.UUID, orDefault(s.Cipher, "auto"), s.AlterID
		ob["packet_encoding"] = orDefault(s.PacketEncoding, "xudp")
		withTLS()
		withTransport()
	case domain.Trojan:
		ob["password"] = s.Password
		withTLS()
		withTransport()
	case domain.Shadowsocks:
		ob["method"], ob["password"] = s.Method, s.Password
		setIf("plugin", s.Plugin)
		setIf("plugin_opts", s.PluginOpts)
		withTransport()
	case domain.Hysteria2:
		ob["password"], ob["tls"] = s.Password, tls
		if s.Obfs != "" {
			ob["obfs"] = map[string]any{"type": s.Obfs, "password": s.ObfsPassword}
		}
		setIfInt("up_mbps", s.UpMbps)
		setIfInt("down_mbps", s.DownMbps)
	case domain.Hysteria:
		ob["tls"] = tls
		setIf("auth_str", s.AuthPayload)
		setIf("obfs", s.Obfs)
		setIfInt("up_mbps", s.UpMbps)
		setIfInt("down_mbps", s.DownMbps)
	case domain.TUIC:
		ob["uuid"], ob["password"], ob["tls"] = s.UUID, s.Password, tls
		setIf("congestion_control", s.CongestionControl)
		setIf("udp_relay_mode", s.UDPRelayMode)
	case domain.WireGuard:
		ob["private_key"], ob["peer_public_key"], ob["local_address"] = s.PrivateKey, s.PeerPublicKey, s.LocalAddress
		setIf("pre_shared_key", s.PreSharedKey)
		setIfInt("mtu", s.MTU)
		if len(s.Reserved) > 0 {
			ob["reserved"] = s.Reserved
		}
	case domain.AnyTLS:
		ob["password"], ob["tls"] = s.Password, tls
	case domain.ShadowTLS:
		ob["password"], ob["version"], ob["tls"] = s.Password, orVersion(s.Version), tls
	case domain.SSH:
		ob["user"] = s.User
		setIf("password", s.Password)
		setIf("private_key", s.PrivateKey)
	case domain.SOCKS:
		setIf("version", s.SocksVersion)
		setIf("username", s.User)
		setIf("password", s.Password)
	case domain.HTTP:
		setIf("username", s.User)
		setIf("password", s.Password)
		withTLS()
	case domain.Naive:
		// cronet takes its TLS settings from the system, so the block carries the
		// server name and nothing else: utls and alpn are rejected, insecure is
		// refused earlier. singBoxTLS would write all three.
		ob["tls"] = map[string]any{"enabled": true, "server_name": serverNameOr(s.Security, s.Host)}
		setIf("username", s.Username)
		setIf("password", s.Password)
		if s.QUIC {
			ob["quic"] = true
		}
		if len(s.ExtraHeaders) > 0 {
			ob["extra_headers"] = s.ExtraHeaders
		}
	default:
		return nil, fmt.Errorf("%w: protocol %q", ErrUnsupported, s.Protocol)
	}
	return b.dial(ob), nil
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func orVersion(v int) int {
	if v == 0 {
		return 3
	}
	return v
}

// singBoxRules renders a rule set for the modern schema: suffix and regex
// rules for domains, remote rule-sets for the geo categories, in the profile's
// evaluation order. Unknown categories are dropped with a warning rather than
// emitted as a URL that 404s and stops the core.
func (b *builder) singBoxRules(r *domain.Routing) ([]map[string]any, []map[string]any) {
	var rules, ruleSets []map[string]any
	seen := map[string]bool{}
	addRuleSet := func(kind string, codes []string) []string {
		var tags []string
		for _, code := range codes {
			clean := domain.GeoClean(code)
			if !domain.IsKnownGeo(kind, clean) {
				b.warn("%s category %q is not published as a rule-set and was dropped", kind, clean)
				continue
			}
			tag := kind + "-" + clean
			tags = append(tags, tag)
			if !seen[tag] {
				seen[tag] = true
				base := geositeRuleSetBase
				if kind == "geoip" {
					base = geoipRuleSetBase
				}
				ruleSets = append(ruleSets, map[string]any{
					"tag": tag, "type": "remote", "format": "binary",
					"url": fmt.Sprintf("%s/%s.srs", base, tag), "download_detour": ProxyTag,
				})
			}
		}
		return tags
	}
	for _, bucket := range r.Buckets() {
		decide := func(rule map[string]any) map[string]any {
			switch bucket.Direction {
			case domain.DirectionDirect:
				rule["outbound"] = b.directTag()
			case domain.DirectionProxy:
				rule["outbound"] = ProxyTag
			default:
				rule["action"] = "reject"
			}
			return rule
		}
		patterns := domain.SplitDomainPatterns(bucket.Domains)
		if len(patterns.Plain) > 0 {
			rules = append(rules, decide(map[string]any{"domain_suffix": patterns.Plain}))
		}
		if len(patterns.Regex) > 0 {
			rules = append(rules, decide(map[string]any{"domain_regex": patterns.Regex}))
		}
		if tags := addRuleSet("geosite", bucket.Geosite); len(tags) > 0 {
			rules = append(rules, decide(map[string]any{"rule_set": tags}))
		}
		if tags := addRuleSet("geoip", bucket.GeoIP); len(tags) > 0 {
			rules = append(rules, decide(map[string]any{"rule_set": tags}))
		}
	}
	return rules, ruleSets
}

// singBoxLegacyRules renders a rule set for the pre-1.12 schema, where geo
// categories are rule fields resolved against geosite.db/geoip.db.
func (b *builder) singBoxLegacyRules(r *domain.Routing) []map[string]any {
	var rules []map[string]any
	for _, bucket := range r.Buckets() {
		outbound := map[domain.Direction]string{domain.DirectionDirect: "direct", domain.DirectionProxy: ProxyTag, domain.DirectionBlock: "block"}[bucket.Direction]
		patterns := domain.SplitDomainPatterns(bucket.Domains)
		if len(patterns.Plain) > 0 {
			rules = append(rules, map[string]any{"domain_suffix": patterns.Plain, "outbound": outbound})
		}
		if len(patterns.Regex) > 0 {
			rules = append(rules, map[string]any{"domain_regex": patterns.Regex, "outbound": outbound})
		}
		if codes := cleanAll(bucket.Geosite); len(codes) > 0 {
			rules = append(rules, map[string]any{"geosite": codes, "outbound": outbound})
		}
		if codes := cleanAll(bucket.GeoIP); len(codes) > 0 {
			rules = append(rules, map[string]any{"geoip": codes, "outbound": outbound})
		}
	}
	return rules
}

func cleanAll(codes []string) []string {
	var out []string
	for _, c := range codes {
		if clean := domain.GeoClean(c); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}
