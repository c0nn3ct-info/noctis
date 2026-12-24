package compile

import (
	"fmt"

	"noctis/internal/domain"
)

// Xray-core: camelCase JSON, credentials under vnext/servers, the stream under
// streamSettings. xray has no `route.final`: unmatched traffic goes to the
// first outbound, which is the proxy, so global mode is no rules at all and
// the other modes end in an explicit catch-all.

type xrayConfig struct {
	Log       map[string]any   `json:"log"`
	Inbounds  []map[string]any `json:"inbounds"`
	Outbounds []map[string]any `json:"outbounds"`
	Routing   map[string]any   `json:"routing"`
}

func (b *builder) xray(s *domain.Server) ([]byte, error) {
	if b.opts.ClashAPI != nil {
		b.warn("xray has no Clash API; live stats are unavailable")
	}
	proxy, err := b.xrayOutbound(s)
	if err != nil {
		return nil, err
	}
	rest := "direct"
	if b.restProxied() {
		rest = ProxyTag
	}
	catchAll := map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": rest}
	rules := []map[string]any{}
	switch b.opts.Mode {
	case domain.RoutingRules:
		if b.opts.Routing != nil {
			rules = append(rules, xrayRules(b.opts.Routing)...)
		}
		rules = append(rules, catchAll)
	case domain.RoutingDirect:
		rules = append(rules, catchAll)
	}
	cfg := xrayConfig{
		Log:       map[string]any{"loglevel": mapLogLevel(b.opts.LogLevel)},
		Inbounds:  b.xrayInbounds(),
		Outbounds: []map[string]any{proxy, {"tag": "direct", "protocol": "freedom"}, {"tag": "block", "protocol": "blackhole"}},
		Routing:   map[string]any{"domainStrategy": "IPIfNonMatch", "rules": rules},
	}
	return marshalJSON(cfg)
}

func (b *builder) xrayInbounds() []map[string]any {
	out := make([]map[string]any, 0, len(b.opts.Endpoints))
	for _, e := range b.opts.Endpoints {
		ib := map[string]any{
			"tag": e.Tag, "listen": e.Listen, "port": e.Port, "protocol": string(e.Kind),
			"sniffing": map[string]any{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": false},
		}
		if e.Kind == EndpointSOCKS {
			ib["settings"] = map[string]any{"auth": "noauth", "udp": true}
		} else {
			ib["settings"] = map[string]any{}
		}
		out = append(out, ib)
	}
	return out
}

// kcpMasks is mKCP's finalmask.udp list. Measured against an xray v26.1.23
// server (the last that still took kcpSettings seed and header), the list is
// always, in this order:
//
//	[<header mask, if any>, <mkcp mask>]
//
// The header disguise maps through domain.KCPHeaderMasks (none: no mask; dns
// carries its domain), and the seed becomes mkcp-aes128gcm's password, or
// mkcp-original when there is none. The mkcp mask is mandatory: no finalmask, a
// header alone, the reverse order, or a mask that disagrees with the server's
// seed all start a client that the server then drops as invalid payload.
func kcpMasks(t *domain.Transport) []map[string]any {
	masks := make([]map[string]any, 0, 2)
	if t.HeaderType != "" && t.HeaderType != "none" {
		header := map[string]any{"type": domain.KCPHeaderMasks[t.HeaderType]}
		if t.HeaderType == "dns" && t.Domain != "" {
			header["settings"] = map[string]any{"domain": t.Domain}
		}
		masks = append(masks, header)
	}
	if t.Seed != "" {
		return append(masks, map[string]any{"type": "mkcp-aes128gcm", "settings": map[string]any{"password": t.Seed}})
	}
	return append(masks, map[string]any{"type": "mkcp-original"})
}

// xrayStream renders streamSettings: the transport, the TLS layer and, when
// asked, the interface binding.
func (b *builder) xrayStream(s *domain.Server) (map[string]any, error) {
	ss := map[string]any{"network": "tcp", "security": "none"}
	if t := s.Transport; t != nil {
		switch t.Kind {
		case domain.TransportTCP:
		case domain.TransportWS:
			ws := map[string]any{"path": t.Path}
			// xray moved the WS Host off headers.Host to a top-level host.
			if h := t.FirstHost(); h != "" {
				ws["host"] = h
			}
			ss["network"], ss["wsSettings"] = "ws", ws
		case domain.TransportGRPC:
			g := map[string]any{"serviceName": t.ServiceName}
			if t.Mode == "multi" {
				g["multiMode"] = true
			}
			ss["network"], ss["grpcSettings"] = "grpc", g
		case domain.TransportHTTPUpgrade:
			hu := map[string]any{"path": t.Path}
			if h := t.FirstHost(); h != "" {
				hu["host"] = h
			}
			ss["network"], ss["httpupgradeSettings"] = "httpupgrade", hu
		case domain.TransportHTTP:
			h := map[string]any{}
			if t.Path != "" {
				h["path"] = t.Path
			}
			if len(t.Host) > 0 {
				h["host"] = t.Host
			}
			ss["network"], ss["httpSettings"] = "http", h
		case domain.TransportXHTTP:
			// `extra` goes in first so the dedicated fields win over a stale
			// copy inside the blob.
			x := map[string]any{}
			for k, v := range t.Extra {
				x[k] = v
			}
			if t.Path != "" {
				x["path"] = t.Path
			}
			if h := t.FirstHost(); h != "" {
				x["host"] = h
			}
			if t.Mode != "" {
				x["mode"] = t.Mode
			}
			ss["network"], ss["xhttpSettings"] = "xhttp", x
		case domain.TransportKCP:
			// xray 26.3 takes mKCP's seed and header only as finalmask, and
			// rejects kcpSettings.seed/header outright.
			ss["network"], ss["finalmask"] = "kcp", map[string]any{"udp": kcpMasks(t)}
		default:
			return nil, fmt.Errorf("%w: transport %q", ErrUnsupported, t.Type)
		}
	}
	if sec := s.Security; sec != nil && sec.Kind != domain.SecurityNone {
		switch sec.Kind {
		case domain.SecurityTLS:
			tls := map[string]any{"fingerprint": fingerprintOr(sec)}
			if sni := serverNameOr(sec, s.Host); sni != "" {
				tls["serverName"] = sni
			}
			if len(sec.ALPN) > 0 {
				tls["alpn"] = sec.ALPN
			}
			if sec.AllowInsecure {
				tls["allowInsecure"] = true
			}
			ss["security"], ss["tlsSettings"] = "tls", tls
		case domain.SecurityReality:
			reality := map[string]any{"serverName": sec.ServerName, "publicKey": sec.PublicKey, "fingerprint": fingerprintOr(sec)}
			if sec.ShortID != "" {
				reality["shortId"] = sec.ShortID
			}
			if sec.SpiderX != "" {
				reality["spiderX"] = sec.SpiderX
			}
			ss["security"], ss["realitySettings"] = "reality", reality
		default:
			return nil, fmt.Errorf("%w: security %q", ErrUnsupported, sec.Type)
		}
	}
	if b.opts.BindInterface != "" {
		ss["sockopt"] = map[string]any{"interface": b.opts.BindInterface}
	}
	return ss, nil
}

func (b *builder) xrayOutbound(s *domain.Server) (map[string]any, error) {
	ob := map[string]any{"tag": ProxyTag, "protocol": string(s.Protocol)}
	stream := func() error {
		ss, err := b.xrayStream(s)
		if err != nil {
			return err
		}
		ob["streamSettings"] = ss
		return nil
	}
	switch s.Protocol {
	case domain.VLESS:
		user := map[string]any{"id": s.UUID, "encryption": orDefault(s.Encryption, "none")}
		if s.Flow != "" {
			user["flow"] = s.Flow
		}
		ob["settings"] = map[string]any{"vnext": []map[string]any{{"address": s.Host, "port": s.Port, "users": []map[string]any{user}}}}
		return ob, stream()
	case domain.VMess:
		user := map[string]any{"id": s.UUID, "security": orDefault(s.Cipher, "auto"), "alterId": s.AlterID}
		ob["settings"] = map[string]any{"vnext": []map[string]any{{"address": s.Host, "port": s.Port, "users": []map[string]any{user}}}}
		return ob, stream()
	case domain.Trojan:
		ob["settings"] = map[string]any{"servers": []map[string]any{{"address": s.Host, "port": s.Port, "password": s.Password}}}
		return ob, stream()
	case domain.Shadowsocks:
		ob["settings"] = map[string]any{"servers": []map[string]any{{"address": s.Host, "port": s.Port, "method": s.Method, "password": s.Password}}}
		return ob, stream()
	case domain.SOCKS, domain.HTTP:
		srv := map[string]any{"address": s.Host, "port": s.Port}
		if s.User != "" {
			srv["users"] = []map[string]any{{"user": s.User, "pass": s.Password}}
		}
		ob["settings"] = map[string]any{"servers": []map[string]any{srv}}
		if s.Protocol == domain.HTTP && s.Security != nil && s.Security.Kind != domain.SecurityNone {
			return ob, stream()
		}
		if b.opts.BindInterface != "" {
			ob["streamSettings"] = map[string]any{"sockopt": map[string]any{"interface": b.opts.BindInterface}}
		}
		return ob, nil
	case domain.WireGuard:
		peer := map[string]any{"publicKey": s.PeerPublicKey, "endpoint": domain.JoinHostPort(s.Host, s.Port)}
		if s.PreSharedKey != "" {
			peer["preSharedKey"] = s.PreSharedKey
		}
		settings := map[string]any{"secretKey": s.PrivateKey, "address": s.LocalAddress, "peers": []map[string]any{peer}}
		if s.MTU != 0 {
			settings["mtu"] = s.MTU
		}
		if len(s.Reserved) > 0 {
			settings["reserved"] = s.Reserved
		}
		ob["settings"] = settings
		if b.opts.BindInterface != "" {
			ob["streamSettings"] = map[string]any{"sockopt": map[string]any{"interface": b.opts.BindInterface}}
		}
		return ob, nil
	}
	return nil, fmt.Errorf("%w: protocol %q", ErrUnsupported, s.Protocol)
}

// xrayRules renders a rule set. Domain and geo tokens travel in separate
// rules, each with its own tag: xray names the matched rule in its log only
// when the rule carries a tag, and that name is the routing verdict the
// diagnostics report.
func xrayRules(r *domain.Routing) []map[string]any {
	var rules []map[string]any
	for _, bucket := range r.Buckets() {
		outbound := map[domain.Direction]string{domain.DirectionDirect: "direct", domain.DirectionProxy: ProxyTag, domain.DirectionBlock: "block"}[bucket.Direction]
		label := string(bucket.Direction)
		patterns := domain.SplitDomainPatterns(bucket.Domains)
		var tokens []string
		for _, d := range patterns.Plain {
			tokens = append(tokens, "domain:"+d)
		}
		for _, re := range patterns.Regex {
			tokens = append(tokens, "regexp:"+re)
		}
		if len(tokens) > 0 {
			rules = append(rules, map[string]any{"type": "field", "domain": tokens, "outboundTag": outbound, "ruleTag": "noctis:" + label + ":domain"})
		}
		var sites []string
		for _, c := range cleanAll(bucket.Geosite) {
			sites = append(sites, "geosite:"+c)
		}
		if len(sites) > 0 {
			rules = append(rules, map[string]any{"type": "field", "domain": sites, "outboundTag": outbound, "ruleTag": "noctis:" + label + ":geosite"})
		}
		var ips []string
		for _, c := range cleanAll(bucket.GeoIP) {
			ips = append(ips, "geoip:"+c)
		}
		if len(ips) > 0 {
			rules = append(rules, map[string]any{"type": "field", "ip": ips, "outboundTag": outbound, "ruleTag": "noctis:" + label + ":geoip"})
		}
	}
	return rules
}
