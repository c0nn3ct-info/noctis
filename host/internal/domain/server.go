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
	Hysteria    Protocol = "hysteria"
	Hysteria2   Protocol = "hysteria2"
	TUIC        Protocol = "tuic"
	WireGuard   Protocol = "wireguard"
	AnyTLS      Protocol = "anytls"
	ShadowTLS   Protocol = "shadowtls"
	SSH         Protocol = "ssh"
	SOCKS       Protocol = "socks"
	HTTP        Protocol = "http"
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
	// TransportUnsupported keeps a transport the parser recognised but no
	// bundled core implements (kcp, meek, quic). The entry stays importable and
	// visible; Connect is what gets blocked.
	TransportUnsupported TransportKind = "unsupported"
)

// Transport is the stream layer. Only the fields its Kind uses are set.
type Transport struct {
	Kind TransportKind `json:"kind"`

	HeaderType string `json:"headerType,omitempty"` // tcp: "" | "none" | "http"
	Path       string `json:"path,omitempty"`       // ws, httpupgrade, http, xhttp
	// Host is a list for every kind. h2 genuinely carries several; ws and
	// httpupgrade carry one. One field beats two that mean the same thing.
	Host        []string       `json:"host,omitempty"`
	ServiceName string         `json:"serviceName,omitempty"` // grpc
	Mode        string         `json:"mode,omitempty"`        // grpc: gun|multi; xhttp: free-form
	Extra       map[string]any `json:"extra,omitempty"`       // xhttp: the rest of xhttpSettings
	Type        string         `json:"type,omitempty"`        // unsupported: the original token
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
	Password string `json:"password,omitempty"` // trojan, ss, hy2, tuic, anytls, shadowtls, ssh, socks, http
	User     string `json:"user,omitempty"`     // ssh, socks, http

	Encryption string `json:"encryption,omitempty"` // vless
	Flow       string `json:"flow,omitempty"`       // vless

	AlterID        int    `json:"alterId,omitempty"` // vmess
	Cipher         string `json:"cipher,omitempty"`  // vmess
	PacketEncoding string `json:"packetEncoding,omitempty"`

	Method     string `json:"method,omitempty"` // shadowsocks
	Plugin     string `json:"plugin,omitempty"`
	PluginOpts string `json:"pluginOpts,omitempty"`

	Obfs         string `json:"obfs,omitempty"`         // hysteria: token; hysteria2: "salamander"
	ObfsPassword string `json:"obfsPassword,omitempty"` // hysteria2
	AuthPayload  string `json:"authPayload,omitempty"`  // hysteria
	UpMbps       int    `json:"upMbps,omitempty"`
	DownMbps     int    `json:"downMbps,omitempty"`

	CongestionControl string `json:"congestionControl,omitempty"` // tuic
	UDPRelayMode      string `json:"udpRelayMode,omitempty"`      // tuic: native|quic

	PrivateKey    string   `json:"privateKey,omitempty"` // wireguard, ssh
	PeerPublicKey string   `json:"peerPublicKey,omitempty"`
	PreSharedKey  string   `json:"preSharedKey,omitempty"`
	LocalAddress  []string `json:"localAddress,omitempty"`
	MTU           int      `json:"mtu,omitempty"`
	Reserved      []int    `json:"reserved,omitempty"`

	Version      int    `json:"version,omitempty"`      // shadowtls: 1|2|3
	SocksVersion string `json:"socksVersion,omitempty"` // socks: 4|4a|5
}

// Endpoint is the host:port pair, bracketed when the host is an IPv6 literal.
func (s *Server) Endpoint() string {
	return JoinHostPort(s.Host, s.Port)
}
