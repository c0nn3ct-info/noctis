package compile

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"noctis/internal/domain"
)

// mihomo (Clash.Meta): YAML, one proxy, flat rules.

type mihomoConfig struct {
	LogLevel string `yaml:"log-level"`
	AllowLAN bool   `yaml:"allow-lan"`
	// GEOIP rules resolve against geoip.dat, the file the installers ship.
	// Left on the default, mihomo wants a database nobody installed and
	// downloads one at startup, over the connection being established.
	GeodataMode        bool             `yaml:"geodata-mode"`
	Mode               string           `yaml:"mode"`
	InterfaceName      string           `yaml:"interface-name,omitempty"`
	ExternalController string           `yaml:"external-controller,omitempty"`
	Secret             string           `yaml:"secret,omitempty"`
	Listeners          []map[string]any `yaml:"listeners"`
	Proxies            []map[string]any `yaml:"proxies"`
	Rules              []string         `yaml:"rules"`
}

func (b *builder) mihomo(s *domain.Server) ([]byte, error) {
	b.noteLosses(s)
	proxy, err := b.mihomoProxy(s)
	if err != nil {
		return nil, err
	}
	var rules []string
	switch b.opts.Mode {
	case domain.RoutingRules:
		if b.opts.Routing != nil {
			rules = append(rules, mihomoRules(b.opts.Routing)...)
		}
		rules = append(rules, "MATCH,DIRECT")
	case domain.RoutingDirect:
		rules = []string{"MATCH,DIRECT"}
	default:
		rules = []string{"MATCH," + ProxyTag}
	}
	listeners := make([]map[string]any, 0, len(b.opts.Endpoints))
	for _, e := range b.opts.Endpoints {
		listeners = append(listeners, map[string]any{"name": e.Tag, "type": string(e.Kind), "listen": e.Listen, "port": e.Port, "udp": true})
	}
	cfg := mihomoConfig{
		LogLevel: mapLogLevel(b.opts.LogLevel), AllowLAN: false, GeodataMode: true, Mode: "rule",
		InterfaceName: b.opts.BindInterface, Listeners: listeners, Proxies: []map[string]any{proxy}, Rules: rules,
	}
	if api := b.opts.ClashAPI; api != nil {
		cfg.ExternalController, cfg.Secret = api.Addr, api.Secret
	}
	return yaml.Marshal(cfg)
}

// mihomoTransport writes the stream layer onto the proxy.
func mihomoTransport(p map[string]any, t *domain.Transport) error {
	if t == nil {
		p["network"] = "tcp"
		return nil
	}
	switch t.Kind {
	case domain.TransportTCP:
		p["network"] = "tcp"
	case domain.TransportWS:
		ws := map[string]any{"path": t.Path}
		if h := t.FirstHost(); h != "" {
			ws["headers"] = map[string]any{"Host": h}
		}
		p["network"], p["ws-opts"] = "ws", ws
	case domain.TransportGRPC:
		p["network"], p["grpc-opts"] = "grpc", map[string]any{"grpc-service-name": t.ServiceName}
	case domain.TransportHTTPUpgrade:
		ws := map[string]any{"path": t.Path, "v2ray-http-upgrade": true}
		if h := t.FirstHost(); h != "" {
			ws["headers"] = map[string]any{"Host": h}
		}
		p["network"], p["ws-opts"] = "ws", ws
	case domain.TransportHTTP:
		h2 := map[string]any{}
		if t.Path != "" {
			h2["path"] = t.Path
		}
		if len(t.Host) > 0 {
			h2["host"] = t.Host
		}
		p["network"], p["h2-opts"] = "h2", h2
	default:
		return fmt.Errorf("%w: transport %q", ErrUnsupported, t.Type)
	}
	return nil
}

// mihomoSecurity writes the TLS layer. The vless/vmess family says `tls: true`
// and `servername`; the QUIC family and trojan are TLS by definition and say
// `sni`.
func mihomoSecurity(p map[string]any, sec *domain.Security, host, sniKey string, tlsFlag bool) error {
	if sec == nil || sec.Kind == domain.SecurityNone {
		return nil
	}
	if sec.Kind == domain.SecurityUnsupported {
		return fmt.Errorf("%w: security %q", ErrUnsupported, sec.Type)
	}
	if tlsFlag {
		p["tls"] = true
	}
	if sni := serverNameOr(sec, host); sni != "" {
		p[sniKey] = sni
	}
	p["client-fingerprint"] = fingerprintOr(sec)
	if sec.Kind == domain.SecurityTLS {
		if len(sec.ALPN) > 0 {
			p["alpn"] = sec.ALPN
		}
		if sec.AllowInsecure {
			p["skip-cert-verify"] = true
		}
		return nil
	}
	ro := map[string]any{"public-key": sec.PublicKey}
	if sec.ShortID != "" {
		ro["short-id"] = sec.ShortID
	}
	p["reality-opts"] = ro
	return nil
}

func mbps(n int) string { return fmt.Sprintf("%d Mbps", n) }

func (b *builder) mihomoProxy(s *domain.Server) (map[string]any, error) {
	p := map[string]any{"name": ProxyTag, "type": string(s.Protocol), "server": s.Host, "port": s.Port, "udp": true}
	sec := effectiveSecurity(s)
	switch s.Protocol {
	case domain.VLESS:
		p["uuid"] = s.UUID
		if err := mihomoTransport(p, s.Transport); err != nil {
			return nil, err
		}
		if s.Flow != "" {
			p["flow"] = s.Flow
		}
		if err := mihomoSecurity(p, sec, s.Host, "servername", true); err != nil {
			return nil, err
		}
	case domain.VMess:
		p["uuid"], p["alterId"], p["cipher"] = s.UUID, s.AlterID, orDefault(s.Cipher, "auto")
		p["packet-encoding"] = orDefault(s.PacketEncoding, "xudp")
		if err := mihomoTransport(p, s.Transport); err != nil {
			return nil, err
		}
		if err := mihomoSecurity(p, sec, s.Host, "servername", true); err != nil {
			return nil, err
		}
	case domain.Trojan:
		p["password"] = s.Password
		if err := mihomoTransport(p, s.Transport); err != nil {
			return nil, err
		}
		// trojan is always TLS in mihomo; it uses sni, not a tls flag.
		if sec == nil {
			sec = &domain.Security{Kind: domain.SecurityTLS}
		}
		if err := mihomoSecurity(p, sec, s.Host, "sni", false); err != nil {
			return nil, err
		}
	case domain.Shadowsocks:
		p["type"], p["cipher"], p["password"] = "ss", s.Method, s.Password
		if s.Plugin != "" {
			p["plugin"] = s.Plugin
			if s.PluginOpts != "" {
				p["plugin-opts"] = s.PluginOpts
			}
		}
	case domain.SSR:
		p["type"], p["cipher"], p["password"] = "ssr", s.Method, s.Password
		p["obfs"], p["protocol"] = s.Obfs, s.SSRProtocol
		if s.ObfsParam != "" {
			p["obfs-param"] = s.ObfsParam
		}
		if s.SSRProtocolParam != "" {
			p["protocol-param"] = s.SSRProtocolParam
		}
	case domain.Snell:
		p["psk"] = s.PSK
		if s.Version != 0 {
			p["version"] = s.Version
		}
		// mihomo rejects `udp: true` on Snell v1/v2 ("snell version N not
		// support UDP") and treats a missing version as v1, so only v3+ keeps
		// the flag.
		if s.Version <= 2 {
			delete(p, "udp")
		}
		if s.Obfs != "" {
			opts := map[string]any{"mode": s.Obfs}
			if s.ObfsHost != "" {
				opts["host"] = s.ObfsHost
			}
			p["obfs-opts"] = opts
		}
	case domain.Mieru:
		p["username"], p["password"], p["transport"] = s.User, s.Password, s.MieruTransport
		// mihomo refuses `port` and `port-range` together; the range wins.
		if s.PortRange != "" {
			delete(p, "port")
			p["port-range"] = s.PortRange
		}
		if s.Multiplexing != "" {
			p["multiplexing"] = s.Multiplexing
		}
		if s.HandshakeMode != "" {
			p["handshake-mode"] = s.HandshakeMode
		}
		if s.TrafficPattern != "" {
			p["traffic-pattern"] = s.TrafficPattern
		}
	case domain.Hysteria2:
		p["password"] = s.Password
		if s.UpMbps != 0 {
			p["up"] = mbps(s.UpMbps)
		}
		if s.DownMbps != 0 {
			p["down"] = mbps(s.DownMbps)
		}
		if s.Obfs != "" {
			p["obfs"], p["obfs-password"] = s.Obfs, s.ObfsPassword
		}
		if err := mihomoSecurity(p, sec, s.Host, "sni", false); err != nil {
			return nil, err
		}
	case domain.Hysteria:
		if s.AuthPayload != "" {
			p["auth-str"] = s.AuthPayload
		}
		if s.Obfs != "" {
			p["obfs"] = s.Obfs
		}
		if s.UpMbps != 0 {
			p["up"] = mbps(s.UpMbps)
		}
		if s.DownMbps != 0 {
			p["down"] = mbps(s.DownMbps)
		}
		if err := mihomoSecurity(p, sec, s.Host, "sni", false); err != nil {
			return nil, err
		}
	case domain.TUIC:
		p["uuid"], p["password"] = s.UUID, s.Password
		if s.CongestionControl != "" {
			p["congestion-controller"] = s.CongestionControl
		}
		if s.UDPRelayMode != "" {
			p["udp-relay-mode"] = s.UDPRelayMode
		}
		if err := mihomoSecurity(p, sec, s.Host, "sni", false); err != nil {
			return nil, err
		}
	case domain.WireGuard:
		p["private-key"], p["public-key"] = s.PrivateKey, s.PeerPublicKey
		if s.PreSharedKey != "" {
			p["pre-shared-key"] = s.PreSharedKey
		}
		for _, a := range s.LocalAddress {
			ip := strings.SplitN(a, "/", 2)[0]
			if strings.Contains(a, ":") {
				if _, has := p["ipv6"]; !has {
					p["ipv6"] = ip
				}
			} else if _, has := p["ip"]; !has {
				p["ip"] = ip
			}
		}
		if len(s.Reserved) > 0 {
			p["reserved"] = s.Reserved
		}
		if s.MTU != 0 {
			p["mtu"] = s.MTU
		}
		if opts := domain.AmneziaOptions(s.Amnezia); opts != nil {
			p["amnezia-wg-option"] = opts
		}
	case domain.OpenVPN:
		p["proto"], p["ca"] = s.Proto, s.CA
		if s.Cipher != "" {
			p["cipher"] = s.Cipher
		}
		// OpenVPN's own default HMAC is SHA1, mihomo's SHA256. A CBC cipher
		// authenticates every packet with it, so a profile that leaves `auth`
		// out must say SHA1 or the server drops all data. AEAD ciphers (GCM,
		// ChaCha) ignore it, so nothing is written for them.
		auth := s.Auth
		if auth == "" && strings.HasSuffix(s.Cipher, "-CBC") {
			auth = "SHA1"
		}
		if auth != "" {
			p["auth"] = auth
		}
		if s.Cert != "" && s.Key != "" {
			p["cert"], p["key"] = s.Cert, s.Key
		}
		if s.TLSCrypt != "" {
			p["tls-crypt"] = s.TLSCrypt
		}
		if s.Username != "" {
			p["username"], p["password"] = s.Username, s.Password
		}
		if s.CompLZO != "" {
			p["comp-lzo"] = s.CompLZO
		}
		if s.Ping != 0 {
			p["ping"] = s.Ping
		}
		if s.PingRestart != 0 {
			p["ping-restart"] = s.PingRestart
		}
		if s.MTU != 0 {
			p["mtu"] = s.MTU
		}
	case domain.AnyTLS:
		p["password"] = s.Password
		if sec != nil && sec.Kind == domain.SecurityReality {
			return nil, fmt.Errorf("%w: anytls with REALITY", ErrUnsupported)
		}
		if err := mihomoSecurity(p, sec, s.Host, "sni", false); err != nil {
			return nil, err
		}
	case domain.SSH:
		p["username"] = s.User
		if s.Password != "" {
			p["password"] = s.Password
		}
		if s.PrivateKey != "" {
			p["private-key"] = s.PrivateKey
		}
		delete(p, "udp")
	case domain.SOCKS:
		p["type"] = "socks5"
		if s.User != "" {
			p["username"] = s.User
		}
		if s.Password != "" {
			p["password"] = s.Password
		}
	case domain.HTTP:
		if s.User != "" {
			p["username"] = s.User
		}
		if s.Password != "" {
			p["password"] = s.Password
		}
		if err := mihomoSecurity(p, s.Security, s.Host, "sni", true); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: protocol %q", ErrUnsupported, s.Protocol)
	}
	return p, nil
}

// mihomoRules renders a rule set as DOMAIN-SUFFIX / DOMAIN-REGEX / GEOSITE /
// GEOIP lines in the profile's order.
func mihomoRules(r *domain.Routing) []string {
	var rules []string
	for _, bucket := range r.Buckets() {
		target := map[domain.Direction]string{domain.DirectionDirect: "DIRECT", domain.DirectionProxy: ProxyTag, domain.DirectionBlock: "REJECT"}[bucket.Direction]
		patterns := domain.SplitDomainPatterns(bucket.Domains)
		for _, d := range patterns.Plain {
			rules = append(rules, "DOMAIN-SUFFIX,"+d+","+target)
		}
		for _, re := range patterns.Regex {
			rules = append(rules, "DOMAIN-REGEX,"+re+","+target)
		}
		for _, c := range cleanAll(bucket.Geosite) {
			rules = append(rules, "GEOSITE,"+c+","+target)
		}
		for _, c := range cleanAll(bucket.GeoIP) {
			rules = append(rules, "GEOIP,"+c+","+target)
		}
	}
	return rules
}
