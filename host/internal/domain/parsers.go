package domain

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// One file for the thirteen parsers. They are variations on the same three
// steps — split the header, read the query, name the credential — and reading
// them side by side is how a spelling that one panel uses and another does not
// stays visible.

func parseVLESS(uri string) (*Server, error) {
	h, err := parseHeader(uri, "vless")
	if err != nil {
		return nil, err
	}
	uuid := h.username()
	if uuid == "" {
		return nil, parseErr("vless: missing UUID")
	}
	sec, err := parseSecurity(h.q)
	if err != nil {
		return nil, err
	}
	return &Server{
		Protocol: VLESS, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		UUID:       uuid,
		Encryption: orDefault(h.q.get("encryption"), "none"),
		Flow:       h.q.get("flow"),
		Transport:  parseTransport(h.q),
		Security:   sec,
	}, nil
}

func parseTrojan(uri string) (*Server, error) {
	h, err := parseHeader(uri, "trojan")
	if err != nil {
		return nil, err
	}
	password := h.username()
	if password == "" {
		return nil, parseErr("trojan: missing password")
	}
	sec, err := parseSecurity(h.q)
	if err != nil {
		return nil, err
	}
	// Trojan is TLS by definition. A link that omits `security` still means
	// TLS, and its sni/alpn/fp parameters still apply — reading it as plaintext
	// would produce a config that fails the handshake.
	if sec.Kind == SecurityNone && !h.q.has("security") {
		sec = tlsFrom(h.q, "sni", "peer")
	}
	return &Server{
		Protocol: Trojan, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		Password:  password,
		Transport: parseTransport(h.q),
		Security:  sec,
	}, nil
}

var vmessCiphers = map[string]bool{
	"auto": true, "none": true, "zero": true,
	"aes-128-gcm": true, "chacha20-poly1305": true, "aes-128-cfb": true,
}

// normalizeCipher keeps only the ciphers the model knows about. An unknown one
// is dropped rather than carried: the builders would emit it verbatim and the
// core would reject the config at start, which reads as "noctis is broken".
// aes-128-cfb is kept here and rejected later by the capability matrix, so the
// user is told which cipher is the problem.
func normalizeCipher(v string) string {
	v = strings.ToLower(v)
	if vmessCiphers[v] {
		return v
	}
	return ""
}

func parseVMess(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	if !strings.HasPrefix(strings.ToLower(trimmed), "vmess://") {
		return nil, parseErr("not a vmess URI")
	}
	// Two incompatible shapes share the scheme: v2rayN's base64 JSON blob and
	// a URL with userinfo. The `@` decides, because only the URL form has one.
	if strings.Contains(trimmed[len("vmess://"):], "@") {
		return parseVMessURL(trimmed)
	}
	return parseVMessV2rayN(trimmed)
}

func parseVMessURL(uri string) (*Server, error) {
	h, err := parseHeader(uri, "vmess")
	if err != nil {
		return nil, err
	}
	uuid := h.username()
	if uuid == "" {
		return nil, parseErr("vmess: missing UUID")
	}
	sec, err := parseSecurity(h.q)
	if err != nil {
		return nil, err
	}
	alterID, _ := strconv.Atoi(h.q.get("aid"))
	return &Server{
		Protocol: VMess, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		UUID:      uuid,
		Cipher:    normalizeCipher(h.q.get("scy", "encryption")),
		AlterID:   alterID,
		Transport: parseTransport(h.q),
		Security:  sec,
	}, nil
}

// v2rayNPayload is the JSON v2rayN base64-encodes. Every field is read as a
// string or a number because panels disagree about which: `port` and `aid`
// arrive quoted as often as not.
type v2rayNPayload struct {
	PS   string      `json:"ps"`
	Add  string      `json:"add"`
	Port json.Number `json:"port"`
	ID   string      `json:"id"`
	AID  json.Number `json:"aid"`
	SCY  string      `json:"scy"`
	Net  string      `json:"net"`
	Type string      `json:"type"`
	Host string      `json:"host"`
	Path string      `json:"path"`
	TLS  string      `json:"tls"`
	SNI  string      `json:"sni"`
	ALPN string      `json:"alpn"`
	FP   string      `json:"fp"`
	PBK  string      `json:"pbk"`
	SID  string      `json:"sid"`
}

func parseVMessV2rayN(uri string) (*Server, error) {
	body := uri[len("vmess://"):]
	if i := strings.IndexAny(body, "?#"); i >= 0 {
		body = body[:i]
	}
	decoded, ok := TryDecodeBase64(body)
	if !ok {
		return nil, parseErr("vmess: payload is not base64")
	}
	var p v2rayNPayload
	if err := json.Unmarshal([]byte(decoded), &p); err != nil {
		return nil, parseErr("vmess: bad JSON: %v", err)
	}
	host := strings.Trim(p.Add, "[]")
	if host == "" {
		return nil, parseErr("vmess: missing host")
	}
	port, err := strconv.Atoi(p.Port.String())
	if err != nil || port < 1 || port > 65535 {
		return nil, parseErr("vmess: invalid port")
	}
	if p.ID == "" {
		return nil, parseErr("vmess: missing UUID")
	}

	sec := &Security{Kind: SecurityNone}
	switch strings.ToLower(p.TLS) {
	case "tls":
		sec = &Security{Kind: SecurityTLS, ServerName: p.SNI, ALPN: splitList(p.ALPN), Fingerprint: p.FP}
	case "reality":
		if p.SNI == "" {
			return nil, parseErr("reality requires sni")
		}
		if p.PBK == "" {
			return nil, parseErr("reality requires pbk")
		}
		sec = &Security{Kind: SecurityReality, ServerName: p.SNI, PublicKey: p.PBK, ShortID: p.SID, Fingerprint: p.FP}
	}

	alterID, _ := strconv.Atoi(p.AID.String())
	name := p.PS
	if name == "" {
		name = JoinHostPort(host, port)
	}
	return &Server{
		Protocol: VMess, Name: name, Host: host, Port: port, Raw: strings.TrimSpace(uri),
		UUID:      p.ID,
		Cipher:    normalizeCipher(p.SCY),
		AlterID:   alterID,
		Transport: transportFromV2rayN(p.Net, p.Type, p.Host, p.Path),
		Security:  sec,
	}, nil
}

// transportFromV2rayN maps the flat net/type/host/path quartet onto the model.
// v2rayN has no query string, so grpc's service name arrives in `path` and h2's
// several hosts arrive comma-separated in `host`.
func transportFromV2rayN(net, headerType, host, path string) *Transport {
	switch strings.ToLower(orDefault(net, "tcp")) {
	case "tcp":
		t := &Transport{Kind: TransportTCP}
		if headerType == "http" {
			t.HeaderType = "http"
		}
		return t
	case "ws":
		t := &Transport{Kind: TransportWS, Path: orDefault(path, "/")}
		if host != "" {
			t.Host = []string{host}
		}
		return t
	case "grpc":
		return &Transport{Kind: TransportGRPC, ServiceName: path}
	case "httpupgrade":
		t := &Transport{Kind: TransportHTTPUpgrade, Path: orDefault(path, "/")}
		if host != "" {
			t.Host = []string{host}
		}
		return t
	case "h2", "http":
		return &Transport{Kind: TransportHTTP, Path: path, Host: splitList(host)}
	default:
		return &Transport{Kind: TransportUnsupported, Type: strings.ToLower(net)}
	}
}

var (
	ssHostPortV6 = regexp.MustCompile(`^\[([^\]]+)\]:(\d+)$`)
	ssHostPort   = regexp.MustCompile(`^([^:]+):(\d+)$`)
	ssLegacy     = regexp.MustCompile(`^([^:]+):([^@]+)@\[?([^\]]+?)\]?:(\d+)$`)
)

// parseShadowsocks handles the three shapes in the wild:
//
//	ss://method:password@host:port#name             SIP002
//	ss://<base64(method:password)>@host:port#name   SIP002 with base64 userinfo
//	ss://<base64(method:password@host:port)>#name   legacy
//
// net/url is not used: the legacy form is not a URL at all, and the SIP002 one
// puts a colon in the userinfo that url.Parse reads as a password.
func parseShadowsocks(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	if !strings.HasPrefix(strings.ToLower(trimmed), "ss://") {
		return nil, parseErr("not a ss URI")
	}
	body, rawFragment, _ := strings.Cut(trimmed[len("ss://"):], "#")
	name := cleanFragmentName(rawFragment)
	body, rawQuery, _ := strings.Cut(body, "?")

	var method, password, host string
	var port int

	if userinfoRaw, hostport, found := strings.Cut(body, "@"); found {
		userinfo := userinfoRaw
		if strings.Contains(userinfoRaw, ":") {
			userinfo = unescape(userinfoRaw)
		} else if decoded, ok := TryDecodeBase64(userinfoRaw); ok {
			userinfo = decoded
		} else {
			userinfo = unescape(userinfoRaw)
		}
		m, p, found := strings.Cut(userinfo, ":")
		if !found {
			return nil, parseErr("ss: malformed userinfo")
		}
		method, password = m, p
		g := ssHostPortV6.FindStringSubmatch(hostport)
		if g == nil {
			g = ssHostPort.FindStringSubmatch(hostport)
		}
		if g == nil {
			return nil, parseErr("ss: malformed host:port")
		}
		host = g[1]
		port, _ = strconv.Atoi(g[2])
	} else {
		decoded, ok := TryDecodeBase64(body)
		if !ok {
			return nil, parseErr("ss: payload is not base64")
		}
		g := ssLegacy.FindStringSubmatch(decoded)
		if g == nil {
			return nil, parseErr("ss: malformed legacy payload")
		}
		method, password, host = g[1], g[2], g[3]
		port, _ = strconv.Atoi(g[4])
	}

	if method == "" {
		return nil, parseErr("ss: missing method")
	}
	if password == "" {
		return nil, parseErr("ss: missing password")
	}
	if port < 1 || port > 65535 {
		return nil, parseErr("ss: invalid port")
	}
	if name == "" {
		name = JoinHostPort(host, port)
	}

	s := &Server{
		Protocol: Shadowsocks, Name: name, Host: host, Port: port, Raw: trimmed,
		Method: method, Password: password,
	}
	// `plugin=obfs-local;obfs=http` — the name is up to the first semicolon and
	// everything after it is the plugin's own option string.
	if plugin := parseQuery(rawQuery).get("plugin"); plugin != "" {
		s.Plugin, s.PluginOpts, _ = strings.Cut(plugin, ";")
	}
	return s, nil
}

func parseHysteria2(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "hysteria2://") && !strings.HasPrefix(lower, "hy2://") {
		return nil, parseErr("not a hysteria2 URI")
	}
	h, err := parseHeader(rewriteScheme(trimmed, "hy2", "hysteria2"), "")
	if err != nil {
		return nil, err
	}
	// The password may itself contain a colon, in which case the URI form puts
	// the tail in what looks like a password field. Both halves are the secret.
	password := h.username()
	if pw := h.password(); pw != "" {
		password += ":" + pw
	}
	if password == "" {
		return nil, parseErr("hysteria2: missing password")
	}
	s := &Server{
		Protocol: Hysteria2, Name: h.name, Host: h.host, Port: h.port, Raw: trimmed,
		Password: password,
		Security: tlsFrom(h.q, "sni", "peer"),
		UpMbps:   h.q.positiveInt("upmbps", "up"),
		DownMbps: h.q.positiveInt("downmbps", "down"),
	}
	// Salamander is the only obfuscation hysteria2 defines, and it is useless
	// without its password: half of it configured is a tunnel that never
	// connects, so both or neither.
	if obfs := h.q.get("obfs"); obfs == "salamander" {
		if pw := h.q.get("obfs-password", "obfsParam"); pw != "" {
			s.Obfs, s.ObfsPassword = obfs, pw
		}
	}
	return s, nil
}

func parseHysteria(uri string) (*Server, error) {
	h, err := parseHeader(uri, "hysteria")
	if err != nil {
		return nil, err
	}
	return &Server{
		Protocol: Hysteria, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		AuthPayload: h.q.get("auth", "authStr"),
		Obfs:        h.q.get("obfs", "obfsParam"),
		Security:    tlsFrom(h.q, "peer", "sni"),
		UpMbps:      h.q.positiveInt("upmbps"),
		DownMbps:    h.q.positiveInt("downmbps"),
	}, nil
}

func parseTUIC(uri string) (*Server, error) {
	h, err := parseHeader(uri, "tuic")
	if err != nil {
		return nil, err
	}
	uuid, password := h.username(), h.password()
	if uuid == "" {
		return nil, parseErr("tuic: missing uuid")
	}
	if password == "" {
		return nil, parseErr("tuic: missing password")
	}
	s := &Server{
		Protocol: TUIC, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		UUID: uuid, Password: password,
		Security:          tlsFrom(h.q, "sni"),
		CongestionControl: h.q.get("congestion_control"),
	}
	if m := h.q.get("udp_relay_mode"); m == "native" || m == "quic" {
		s.UDPRelayMode = m
	}
	return s, nil
}

func parseWireGuard(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "wireguard://") && !strings.HasPrefix(lower, "wg://") {
		return nil, parseErr("not a wireguard URI")
	}
	h, err := parseHeader(rewriteScheme(trimmed, "wg", "wireguard"), "")
	if err != nil {
		return nil, err
	}
	privateKey := h.username()
	if privateKey == "" {
		return nil, parseErr("wireguard: missing private key")
	}
	peer := h.q.get("publickey", "peer")
	if peer == "" {
		return nil, parseErr("wireguard: missing peer publickey")
	}
	// WireGuard is not a proxy protocol with a server-assigned address: the
	// tunnel interface needs its own, and a config without one does not start.
	local := splitList(h.q.get("address"))
	if len(local) == 0 {
		return nil, parseErr("wireguard: missing local address")
	}
	s := &Server{
		Protocol: WireGuard, Name: h.name, Host: h.host, Port: h.port, Raw: trimmed,
		PrivateKey:    privateKey,
		PeerPublicKey: peer,
		PreSharedKey:  h.q.get("presharedkey", "psk"),
		LocalAddress:  local,
		MTU:           h.q.positiveInt("mtu"),
	}
	for _, part := range splitList(h.q.get("reserved")) {
		if n, err := strconv.Atoi(part); err == nil {
			s.Reserved = append(s.Reserved, n)
		}
	}
	return s, nil
}

func parseAnyTLS(uri string) (*Server, error) {
	h, err := parseHeader(uri, "anytls")
	if err != nil {
		return nil, err
	}
	password := h.username()
	if password == "" {
		return nil, parseErr("anytls: missing password")
	}
	return &Server{
		Protocol: AnyTLS, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		Password: password,
		Security: tlsFrom(h.q, "sni"),
	}, nil
}

func parseShadowTLS(uri string) (*Server, error) {
	h, err := parseHeader(uri, "shadowtls")
	if err != nil {
		return nil, err
	}
	password := h.username()
	if password == "" {
		return nil, parseErr("shadowtls: missing password")
	}
	// Anything but 1 or 2 means 3: the current version is the safe default for
	// a link that does not say, and an out-of-range number is not worth
	// discarding a server over.
	version := 3
	if v, err := strconv.Atoi(h.q.get("version")); err == nil && (v == 1 || v == 2) {
		version = v
	}
	return &Server{
		Protocol: ShadowTLS, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		Password: password, Version: version,
		Security: &Security{Kind: SecurityTLS, ServerName: h.q.get("sni")},
	}, nil
}

func parseSSH(uri string) (*Server, error) {
	h, err := parseHeader(uri, "ssh")
	if err != nil {
		return nil, err
	}
	user := h.username()
	if user == "" {
		return nil, parseErr("ssh: missing user")
	}
	return &Server{
		Protocol: SSH, Name: h.name, Host: h.host, Port: h.port, Raw: h.raw,
		User:       user,
		Password:   h.password(),
		PrivateKey: h.q.get("private_key", "privateKey"),
	}, nil
}

func parseSOCKS(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	m := regexp.MustCompile(`(?i)^(socks5|socks4a|socks4|socks)://`).FindStringSubmatch(trimmed)
	if m == nil {
		return nil, parseErr("not a socks URI")
	}
	version := "5"
	switch strings.ToLower(m[1]) {
	case "socks4":
		version = "4"
	case "socks4a":
		version = "4a"
	}
	h, err := parseHeader(rewriteScheme(trimmed, strings.ToLower(m[1]), "socks"), "")
	if err != nil {
		return nil, err
	}
	return &Server{
		Protocol: SOCKS, Name: h.name, Host: h.host, Port: h.port, Raw: trimmed,
		User: h.username(), Password: h.password(), SocksVersion: version,
	}, nil
}

func parseHTTP(uri string) (*Server, error) {
	trimmed := strings.TrimSpace(uri)
	lower := strings.ToLower(trimmed)
	https := strings.HasPrefix(lower, "https://")
	if !https && !strings.HasPrefix(lower, "http://") {
		return nil, parseErr("not an http URI")
	}
	scheme := "http"
	if https {
		scheme = "https"
	}
	h, err := parseHeader(rewriteScheme(trimmed, scheme, "http"), "")
	if err != nil {
		return nil, err
	}
	s := &Server{
		Protocol: HTTP, Name: h.name, Host: h.host, Port: h.port, Raw: trimmed,
		User: h.username(), Password: h.password(),
	}
	if https {
		s.Security = &Security{Kind: SecurityTLS}
	}
	return s, nil
}

// rewriteScheme swaps an alias for the canonical scheme so one parser body
// serves both spellings. Only the prefix is touched; the rest of the URI, Raw
// included, keeps whatever the user pasted.
func rewriteScheme(uri, from, to string) string {
	if len(uri) >= len(from)+3 && strings.EqualFold(uri[:len(from)+3], from+"://") {
		return to + uri[len(from):]
	}
	return uri
}
