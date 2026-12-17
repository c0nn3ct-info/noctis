// Package domain is the canonical model: what a server is, what a transport
// and a security layer are, and which core can drive which combination.
//
// It is deliberately the same model the extension parses into, because the two
// must agree. Where the Go shape differs from the TypeScript one it is because
// Go has no discriminated unions, not because the meaning changed: a per-kind
// union becomes one struct with a `kind` and the fields that kind uses.
//
// Nothing here touches a network, a file or a core binary.
package domain

// Protocol is the outbound protocol a server speaks.
type Protocol string

const (
	VLESS       Protocol = "vless"
	VMess       Protocol = "vmess"
	Trojan      Protocol = "trojan"
	Shadowsocks Protocol = "shadowsocks"
	SSR         Protocol = "ssr"
	Snell       Protocol = "snell"
	Mieru       Protocol = "mieru"
	Hysteria    Protocol = "hysteria"
	Hysteria2   Protocol = "hysteria2"
	TUIC        Protocol = "tuic"
	WireGuard   Protocol = "wireguard"
	AnyTLS      Protocol = "anytls"
	ShadowTLS   Protocol = "shadowtls"
	SSH         Protocol = "ssh"
	SOCKS       Protocol = "socks"
	HTTP        Protocol = "http"
	OpenVPN     Protocol = "openvpn"
	Naive       Protocol = "naive"
)

// TransportKind names the stream layer under the protocol.
type TransportKind string

const (
	TransportTCP         TransportKind = "tcp"
	TransportWS          TransportKind = "ws"
	TransportGRPC        TransportKind = "grpc"
	TransportHTTPUpgrade TransportKind = "httpupgrade"
	TransportHTTP        TransportKind = "http"
	TransportXHTTP       TransportKind = "xhttp"
	// TransportQUIC is the v2ray QUIC transport with its default settings (no
	// QUIC-level encryption, key or header). Only sing-box dials it.
	TransportQUIC TransportKind = "quic"
	// TransportKCP is mKCP, the UDP transport only xray dials. Its seed and
	// header disguise are the old kcpSettings options; xray 26.3 takes them as
	// finalmask entries (compile/xray.go).
	TransportKCP TransportKind = "kcp"
	// TransportUnsupported keeps a transport the parser recognised but no
	// bundled core implements (meek, kcp with a header we do not know, QUIC
	// with a key, encryption or header). The entry stays importable and
	// visible; Connect is what gets blocked.
	TransportUnsupported TransportKind = "unsupported"
)

// Transport is the stream layer. Only the fields its Kind uses are set.
type Transport struct {
	Kind TransportKind `json:"kind"`

	// HeaderType is the tcp header ("" | "none" | "http") or, for kcp, the
	// disguise: srtp, utp, wechat-video, dtls, wireguard or dns ("none" is not
	// stored).
	HeaderType string `json:"headerType,omitempty"`
	Path       string `json:"path,omitempty"` // ws, httpupgrade, http, xhttp
	// Host is a list for every kind. h2 genuinely carries several; ws and
	// httpupgrade carry one. One field beats two that mean the same thing.
	Host        []string       `json:"host,omitempty"`
	ServiceName string         `json:"serviceName,omitempty"` // grpc
	Mode        string         `json:"mode,omitempty"`        // grpc: gun|multi; xhttp: free-form
	Extra       map[string]any `json:"extra,omitempty"`       // xhttp: the rest of xhttpSettings
	Type        string         `json:"type,omitempty"`        // unsupported: the original token
	// Seed and Domain are mKCP's: the seed that encrypts the stream and the
	// domain of the dns header. The JSON keys match the extension's TransportKcp
	// so a backup crosses between the two.
	Seed   string `json:"seed,omitempty"`
	Domain string `json:"domain,omitempty"`
}

// FirstHost is the single host the one-host transports use.
func (t *Transport) FirstHost() string {
	if t == nil || len(t.Host) == 0 {
		return ""
	}
	return t.Host[0]
}

// SecurityKind names the TLS layer, if any.
type SecurityKind string

const (
	SecurityNone        SecurityKind = "none"
	SecurityTLS         SecurityKind = "tls"
	SecurityReality     SecurityKind = "reality"
	SecurityUnsupported SecurityKind = "unsupported"
)

// Security is the TLS layer. Only the fields its Kind uses are set.
type Security struct {
	Kind SecurityKind `json:"kind"`

	ServerName    string   `json:"serverName,omitempty"`
	ALPN          []string `json:"alpn,omitempty"`
	Fingerprint   string   `json:"fingerprint,omitempty"`
	AllowInsecure bool     `json:"allowInsecure,omitempty"`

	PublicKey string `json:"publicKey,omitempty"` // reality
	ShortID   string `json:"shortId,omitempty"`   // reality
	SpiderX   string `json:"spiderX,omitempty"`   // reality, xray only

	Type string `json:"type,omitempty"` // unsupported: the original token
}

// Source says where a server entry came from. It decides what an update to a
// subscription is allowed to do to it.
type Source string

const (
	SourceManual       Source = "manual"
	SourceSubscription Source = "subscription"
)

// AmneziaWG is AmneziaWG's junk-packet and header fields. It mirrors the
// extension's AmneziaOptions field for field: mihomo takes them as
// `amnezia-wg-option`, the other cores have no equivalent.
//
// Numbers and strings are pointers so "set to zero" (s1 = 0) stays distinct
// from "not set": the extension's optional properties do the same, and mihomo
// needs the zero value emitted rather than dropped.
type AmneziaWG struct {
	JC    *int    `json:"jc,omitempty"`
	Jmin  *int    `json:"jmin,omitempty"`
	Jmax  *int    `json:"jmax,omitempty"`
	S1    *int    `json:"s1,omitempty"`
	S2    *int    `json:"s2,omitempty"`
	S3    *int    `json:"s3,omitempty"`
	S4    *int    `json:"s4,omitempty"`
	H1    *string `json:"h1,omitempty"`
	H2    *string `json:"h2,omitempty"`
	H3    *string `json:"h3,omitempty"`
	H4    *string `json:"h4,omitempty"`
	I1    *string `json:"i1,omitempty"`
	I2    *string `json:"i2,omitempty"`
	I3    *string `json:"i3,omitempty"`
	I4    *string `json:"i4,omitempty"`
	I5    *string `json:"i5,omitempty"`
	J1    *string `json:"j1,omitempty"`
	J2    *string `json:"j2,omitempty"`
	J3    *string `json:"j3,omitempty"`
	Itime *int    `json:"itime,omitempty"`
}

// Server is one outbound, in the only shape the rest of noctis works with.
//
// Raw holds the URI it was parsed from, credentials and all. It is a secret:
// it does not appear in `list --json`, in diagnostics or in a status line.
type Server struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Protocol Protocol `json:"protocol"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Raw      string   `json:"raw"`

	Transport *Transport `json:"transport,omitempty"`
	Security  *Security  `json:"security,omitempty"`

	// Unsupported is non-empty when no bundled core can drive this server. The
	// entry still lists, so the user can see and remove it.
	Unsupported []string `json:"unsupported,omitempty"`

	Source Source `json:"source,omitempty"`
	// Renamed marks a name the user chose rather than the one the link or the
	// panel carried. A subscription refresh replaces everything else a panel
	// owns; the name is the one field a reader is likely to have set on purpose,
	// and taking it back on every fetch would make renaming a subscription's
	// server pointless.
	Renamed bool `json:"renamed,omitempty"`
	// Fingerprint identifies the endpoint by what it connects to rather than by
	// the exact bytes of its URI, so a subscription that reorders a query
	// string is not a new server. Computed, never parsed in.
	Fingerprint string `json:"fingerprint,omitempty"`

	// Credentials and per-protocol settings.
	UUID     string `json:"uuid,omitempty"`     // vless, vmess, tuic
	Password string `json:"password,omitempty"` // trojan, ss, ssr, hy2, tuic, anytls, shadowtls, ssh, socks, http
	User     string `json:"user,omitempty"`     // ssh, socks, http, mieru

	Encryption string `json:"encryption,omitempty"` // vless
	Flow       string `json:"flow,omitempty"`       // vless

	AlterID        int    `json:"alterId,omitempty"` // vmess
	Cipher         string `json:"cipher,omitempty"`  // vmess, openvpn
	PacketEncoding string `json:"packetEncoding,omitempty"`

	Method     string `json:"method,omitempty"` // shadowsocks, ssr
	Plugin     string `json:"plugin,omitempty"`
	PluginOpts string `json:"pluginOpts,omitempty"`

	Obfs         string `json:"obfs,omitempty"`         // hysteria: token; hysteria2: "salamander"; ssr: obfs plugin; snell: http|tls
	ObfsPassword string `json:"obfsPassword,omitempty"` // hysteria2
	// SSR fields. The JSON names match the extension's SsrServer so backups
	// cross between the two.
	SSRProtocol      string `json:"ssrProtocol,omitempty"`
	SSRProtocolParam string `json:"protocolParam,omitempty"`
	ObfsParam        string `json:"obfsParam,omitempty"`
	// Snell fields. The JSON names match the extension's SnellServer so
	// backups cross between the two.
	PSK         string `json:"psk,omitempty"`
	ObfsHost    string `json:"obfsHost,omitempty"`
	AuthPayload string `json:"authPayload,omitempty"` // hysteria
	UpMbps      int    `json:"upMbps,omitempty"`
	DownMbps    int    `json:"downMbps,omitempty"`
	// Mieru fields (the account is User and Password). The JSON names match
	// the extension's MieruServer so backups cross between the two. Transport
	// is already the stream-layer object, so Mieru's TCP/UDP carrier has its
	// own name. Port is the first port; PortRange is set when the server
	// listens on a range, and then only the range goes to mihomo.
	MieruTransport string `json:"mieruTransport,omitempty"` // TCP|UDP
	PortRange      string `json:"portRange,omitempty"`
	Multiplexing   string `json:"multiplexing,omitempty"`
	HandshakeMode  string `json:"handshakeMode,omitempty"`
	TrafficPattern string `json:"trafficPattern,omitempty"` // base64 protobuf
	Profile        string `json:"profile,omitempty"`        // the link's profile parameter

	CongestionControl string `json:"congestionControl,omitempty"` // tuic
	UDPRelayMode      string `json:"udpRelayMode,omitempty"`      // tuic: native|quic

	PrivateKey    string     `json:"privateKey,omitempty"` // wireguard, ssh
	PeerPublicKey string     `json:"peerPublicKey,omitempty"`
	PreSharedKey  string     `json:"preSharedKey,omitempty"`
	LocalAddress  []string   `json:"localAddress,omitempty"`
	MTU           int        `json:"mtu,omitempty"`
	Reserved      []int      `json:"reserved,omitempty"`
	Amnezia       *AmneziaWG `json:"amnezia,omitempty"`

	// OpenVPN fields (the cipher, MTU and password are the shared ones). The JSON
	// names match the extension's OpenVpnServer so backups cross between the
	// two. CA, Cert, Key and TLSCrypt are the PEM bodies of the .ovpn's inline
	// blocks; Unrunnable keeps the directives mihomo cannot run, verbatim, so a
	// re-read of the saved server finds the same reasons.
	Proto          string   `json:"proto,omitempty"` // udp|tcp
	CA             string   `json:"ca,omitempty"`
	Cert           string   `json:"cert,omitempty"`
	Key            string   `json:"key,omitempty"`
	TLSCrypt       string   `json:"tlsCrypt,omitempty"`
	Auth           string   `json:"auth,omitempty"`
	CompLZO        string   `json:"compLzo,omitempty"` // yes|adaptive
	Ping           int      `json:"ping,omitempty"`
	PingRestart    int      `json:"pingRestart,omitempty"`
	AskCredentials bool     `json:"askCredentials,omitempty"` // auth-user-pass without a login in the file
	Username       string   `json:"username,omitempty"`       // openvpn, naive
	Unrunnable     []string `json:"unrunnable,omitempty"`

	// NaïveProxy fields (the login is Username and Password, the TLS layer is
	// Security). The JSON names match the extension's NaiveServer so backups
	// cross between the two. ExtraHeaders keeps the names as written, since a
	// server may match on their case.
	QUIC         bool              `json:"quic,omitempty"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`

	Version      int    `json:"version,omitempty"`      // shadowtls: 1|2|3; snell: 1..5
	SocksVersion string `json:"socksVersion,omitempty"` // socks: 4|4a|5
}

// Endpoint is the host:port pair, bracketed when the host is an IPv6 literal.
func (s *Server) Endpoint() string {
	return JoinHostPort(s.Host, s.Port)
}
