// Package compile turns one canonical server into the config a core runs.
//
// Four variants out of one model: sing-box modern (≥ 1.12), sing-box legacy,
// xray and mihomo. The differences from the extension's builders are the ones
// §3.7 introduces on purpose: endpoints are named by tag and kind rather than
// "the SOCKS port", the interface binding and the stats controller are compiled
// in rather than patched in afterwards, and the version gate refuses to guess
// when it does not know which schema a core speaks.
//
// Nothing here runs anything. The result is bytes, a digest and the list of
// endpoints those bytes open.
package compile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"noctis/internal/domain"
)

// EndpointKind is what a listener speaks.
type EndpointKind string

const (
	EndpointSOCKS EndpointKind = "socks"
	EndpointHTTP  EndpointKind = "http"
	// EndpointMixed is SOCKS4/4a/5 and HTTP CONNECT on one port: what a
	// system proxy setting needs (WinINET speaks HTTP, not SOCKS5).
	EndpointMixed EndpointKind = "mixed"
	// EndpointTUN is a virtual interface. No session opens one: the broker's
	// capture config is the only tun inbound, rendered by SingBoxTUNInbound.
	EndpointTUN EndpointKind = "tun"
)

// Endpoint is one listener the config opens.
type Endpoint struct {
	Tag    string       `json:"tag"`
	Kind   EndpointKind `json:"kind"`
	Listen string       `json:"listen"`
	Port   int          `json:"port"`
	// Users, when set, are the only credentials the listener accepts. sing-box
	// renders them on a mixed or socks inbound; the other cores never get any,
	// because only mode 3 sets them and mode 3 runs on sing-box alone. They are
	// a secret, so they reach the config and nothing the session publishes or
	// prints: the record and the --json output carry the endpoint without them.
	Users []User `json:"-"`
	// TUN fields, set only when Kind is EndpointTUN: a virtual interface, not a
	// host:port listener. The addresses are the interface's own; the v6 one is
	// left empty when the IPv6 policy is to block. The route flags are the
	// broker's, passed in here, not invented by the compiler.
	Inet4Address string `json:"inet4Address,omitempty"`
	Inet6Address string `json:"inet6Address,omitempty"`
	MTU          int    `json:"mtu,omitempty"`
	Stack        string `json:"stack,omitempty"`
	AutoRoute    bool   `json:"autoRoute,omitempty"`
	StrictRoute  bool   `json:"strictRoute,omitempty"`
}

// User is one credential pair an inbound accepts.
type User struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Gateway is the broker's loopback SOCKS a mode-3 session leaves the machine
// through (§2). Its host is always loopback; the port and the credentials are
// the ones the broker handed back with the capture.
type Gateway struct {
	Port int
	User string
	Pass string
}

// GatewayTag is the outbound a gateway config names the broker's SOCKS.
const GatewayTag = "gateway"

// ClashAPI is the stats controller a core exposes for the traffic view. Both
// values stay inside the process that started the core.
type ClashAPI struct {
	Addr   string
	Secret string
}

// Options is everything a config depends on besides the server.
type Options struct {
	Core        domain.Core
	CoreVersion string
	Endpoints   []Endpoint
	// Mode is the routing intent; Routing is the rule set, used in rules mode
	// only. Global sends everything through the tunnel, direct sends nothing.
	Mode    domain.RoutingMode
	Routing *domain.Routing
	// LogLevel is in sing-box's vocabulary (trace, debug, info, warn, error,
	// fatal) and mapped for the other cores.
	LogLevel string
	// DNSRemote is the resolver user traffic uses, through the tunnel; a URL
	// (https://, tls://, udp://…) or a bare host. DNSDirect is the bootstrap
	// resolver the proxy server's own name is looked up with, outside the
	// tunnel, because the tunnel is not up yet.
	DNSRemote string
	DNSDirect string
	// BindInterface pins outbound connections to an adapter, to get out from
	// under a TUN-mode VPN. Ignored when Gateway is set.
	BindInterface string
	ClashAPI      *ClashAPI
	// Gateway, when set, is mode 3 (§2): every outbound and every DNS server
	// dials through the broker's gateway, nothing dials direct, and nothing is
	// bound to an interface — under the capture's filter only the broker's
	// group may leave the machine, so anything else would be blocked. sing-box
	// 1.12+ only; the other cores ignore it, because mode 3 refuses them first.
	Gateway *Gateway
}

// Variant names the schema a result is in.
type Variant string

const (
	VariantSingBox       Variant = "sing-box"
	VariantSingBoxLegacy Variant = "sing-box-legacy"
	VariantXray          Variant = "xray"
	VariantMihomo        Variant = "mihomo"
)

// Result is a compiled config.
type Result struct {
	Core    domain.Core `json:"core"`
	Variant Variant     `json:"variant"`
	Format  string      `json:"format"` // json | yaml
	Config  []byte      `json:"-"`
	// Digest identifies these exact bytes; the session journal records it as
	// the applied configuration.
	Digest    string     `json:"digest"`
	Endpoints []Endpoint `json:"endpoints"`
	// Warnings are the known losses: what the server asked for that this core
	// does not emit, and what was dropped to keep the core starting.
	Warnings []string `json:"warnings,omitempty"`
}

// Errors a caller tells apart.
var (
	ErrUnsupported = errors.New("this core cannot run the server")
	// ErrVersionUnknown: the sing-box schema depends on the version, and a
	// config in the wrong schema fails at start with an error that points at
	// the core. Refusing is the honest answer (§3.7).
	ErrVersionUnknown = errors.New("the core's version is not known, so the config schema cannot be chosen")
	ErrEndpoint       = errors.New("endpoint not available")
)

// ProxyTag is the outbound every variant names the server.
const ProxyTag = "proxy-out"

// Defaults.
const (
	DefaultLogLevel  = "warn"
	DefaultDNSRemote = "https://1.1.1.1/dns-query"
	DefaultDNSDirect = "1.1.1.1"
	DefaultListen    = "127.0.0.1"
)

// Build compiles the server for the core in opts.
func Build(s *domain.Server, opts Options) (*Result, error) {
	if opts.Core == "" {
		opts.Core = domain.CoreSingBox
	}
	if _, known := endpointKinds[opts.Core]; !known {
		return nil, fmt.Errorf("unknown core %q", opts.Core)
	}
	if !supports(opts.Core, s) {
		return nil, unsupportedError(opts.Core, s)
	}
	if err := checkEndpoints(opts.Core, opts.Endpoints); err != nil {
		return nil, err
	}
	if err := checkGateway(opts.Gateway); err != nil {
		return nil, err
	}
	if opts.Mode == "" {
		opts.Mode = domain.RoutingGlobal
	}
	if opts.LogLevel == "" {
		opts.LogLevel = DefaultLogLevel
	}
	if opts.DNSRemote == "" {
		opts.DNSRemote = DefaultDNSRemote
	}
	if opts.DNSDirect == "" {
		opts.DNSDirect = DefaultDNSDirect
	}
	for i := range opts.Endpoints {
		if opts.Endpoints[i].Listen == "" {
			opts.Endpoints[i].Listen = DefaultListen
		}
	}

	b := &builder{opts: opts}
	var (
		config  []byte
		variant Variant
		format  = "json"
		err     error
	)
	switch opts.Core {
	case domain.CoreSingBox:
		major, minor, known := domain.Semver2(opts.CoreVersion)
		if !known {
			return nil, ErrVersionUnknown
		}
		// naive arrived in sing-box 1.13; 1.12 reads the modern schema but has no
		// such outbound, and the legacy schema has none either.
		if s.Protocol == domain.Naive && (major < 1 || (major == 1 && minor < 13)) {
			return nil, fmt.Errorf("%w: NaïveProxy needs sing-box 1.13 or newer", ErrUnsupported)
		}
		if major < 1 || (major == 1 && minor < 12) {
			if opts.Gateway != nil {
				// The legacy schema resolves through the system resolver, which
				// under the capture is the capture itself: a loop, not a config.
				return nil, fmt.Errorf("%w: mode 3 needs sing-box 1.12 or newer, this is %s", ErrUnsupported, opts.CoreVersion)
			}
			variant = VariantSingBoxLegacy
			config, err = b.singBoxLegacy(s)
		} else {
			variant = VariantSingBox
			config, err = b.singBox(s)
		}
	case domain.CoreXray:
		variant = VariantXray
		config, err = b.xray(s)
	default:
		// mihomo before 1.19.28 completes the OpenVPN handshake and then never
		// forwards a packet (measured on v1.19.27: its write semaphore is never
		// initialised). An unknown version does not block.
		if major, minor, patch, known := domain.Semver3(opts.CoreVersion); s.Protocol == domain.OpenVPN && known &&
			(major < 1 || (major == 1 && (minor < 19 || (minor == 19 && patch < 28)))) {
			return nil, fmt.Errorf("%w: OpenVPN needs mihomo 1.19.28 or newer, this is %s", ErrUnsupported, opts.CoreVersion)
		}
		variant, format = VariantMihomo, "yaml"
		config, err = b.mihomo(s)
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(config)
	return &Result{
		Core: opts.Core, Variant: variant, Format: format, Config: config,
		Digest: hex.EncodeToString(sum[:]), Endpoints: opts.Endpoints, Warnings: b.warnings,
	}, nil
}

// builder carries the options and collects the warnings of one build.
type builder struct {
	opts     Options
	warnings []string
}

// restProxied reports whether the traffic no rule named goes through the server:
// all of it in global mode, and in rules mode what the profile says.
func (b *builder) restProxied() bool {
	switch b.opts.Mode {
	case domain.RoutingGlobal:
		return true
	case domain.RoutingRules:
		return b.opts.Routing.Rest() == "proxy"
	}
	return false
}

func (b *builder) warn(format string, args ...any) {
	b.warnings = append(b.warnings, fmt.Sprintf(format, args...))
}

// supports is domain.SupportedBy narrowed to one core.
func supports(core domain.Core, s *domain.Server) bool {
	for _, c := range domain.SupportedBy(s) {
		if c == core {
			return true
		}
	}
	return false
}

// unsupportedError says why, and which core could.
func unsupportedError(core domain.Core, s *domain.Server) error {
	if reasons := domain.UnsupportedReasons(s, core); len(reasons) > 0 {
		return fmt.Errorf("%w: %s", ErrUnsupported, strings.Join(reasons, "; "))
	}
	able := make([]string, 0, 2)
	for _, c := range domain.SupportedBy(s) {
		able = append(able, string(c))
	}
	if len(able) == 0 {
		// No core at all: the any-core reasons say why, at least generically.
		return fmt.Errorf("%w: %s", ErrUnsupported, strings.Join(domain.UnsupportedReasons(s), "; "))
	}
	return fmt.Errorf("%w: %s does not implement what this server needs; %s can run it", ErrUnsupported, core, strings.Join(able, ", "))
}

// endpointKinds is what each core's inbounds can be.
var endpointKinds = map[domain.Core]map[EndpointKind]bool{
	// No core takes a tun inbound from a session: in mode 3 the broker's
	// capture owns the interface and the session listens on loopback (§2).
	domain.CoreSingBox: {EndpointSOCKS: true, EndpointHTTP: true, EndpointMixed: true},
	// xray has no mixed inbound: a system proxy needs a socks and an http one.
	domain.CoreXray:   {EndpointSOCKS: true, EndpointHTTP: true},
	domain.CoreMihomo: {EndpointSOCKS: true, EndpointHTTP: true, EndpointMixed: true},
}

func checkEndpoints(core domain.Core, eps []Endpoint) error {
	if len(eps) == 0 {
		return fmt.Errorf("%w: a config needs at least one endpoint", ErrEndpoint)
	}
	seen := map[string]bool{}
	for _, e := range eps {
		if e.Tag == "" {
			return fmt.Errorf("%w: an endpoint needs a tag", ErrEndpoint)
		}
		if seen[e.Tag] {
			return fmt.Errorf("%w: two endpoints are tagged %q", ErrEndpoint, e.Tag)
		}
		seen[e.Tag] = true
		if !endpointKinds[core][e.Kind] {
			return fmt.Errorf("%w: %s has no %q inbound", ErrEndpoint, core, e.Kind)
		}
		if e.Port < 0 || e.Port > 65535 {
			return fmt.Errorf("%w: port %d is out of range", ErrEndpoint, e.Port)
		}
	}
	return nil
}

// checkGateway refuses a gateway the core could not use: a config that dials
// a port that is not there, or without the credentials the broker's SOCKS
// demands, fails every connection instead of failing to start.
func checkGateway(gw *Gateway) error {
	if gw == nil {
		return nil
	}
	if gw.Port < 1 || gw.Port > 65535 {
		return fmt.Errorf("%w: gateway port %d is out of range", ErrEndpoint, gw.Port)
	}
	if gw.User == "" || gw.Pass == "" {
		return fmt.Errorf("%w: the gateway needs credentials", ErrEndpoint)
	}
	return nil
}

// --- shared pieces ------------------------------------------------------------

// fingerprintOr is the uTLS fingerprint a TLS layer asks for, chrome when it
// does not say: every builder has always defaulted to it.
func fingerprintOr(sec *domain.Security) string {
	if sec != nil && sec.Fingerprint != "" {
		return sec.Fingerprint
	}
	return "chrome"
}

// serverNameOr is the SNI, falling back to the server's host.
func serverNameOr(sec *domain.Security, host string) string {
	if sec != nil && sec.ServerName != "" {
		return sec.ServerName
	}
	return host
}

// isTLSByDefinition names the protocols that are TLS whether the link says so
// or not; they get a TLS block even when the model has none.
func isTLSByDefinition(p domain.Protocol) bool {
	switch p {
	case domain.Hysteria, domain.Hysteria2, domain.TUIC, domain.AnyTLS, domain.ShadowTLS:
		return true
	}
	return false
}

// effectiveSecurity is the TLS layer a builder works from: the model's, or a
// bare TLS for the protocols that are TLS by definition.
func effectiveSecurity(s *domain.Server) *domain.Security {
	if s.Security != nil && s.Security.Kind != domain.SecurityNone {
		return s.Security
	}
	if isTLSByDefinition(s.Protocol) {
		return &domain.Security{Kind: domain.SecurityTLS}
	}
	return nil
}

// noteLosses records what this core does not emit of what the server carries.
func (b *builder) noteLosses(s *domain.Server) {
	if b.opts.Core == domain.CoreXray {
		return
	}
	if t := s.Transport; t != nil && t.Kind == domain.TransportGRPC && t.Mode != "" && t.Mode != "gun" {
		b.warn("grpc mode %q is not emitted by %s; the default mode is used", t.Mode, b.opts.Core)
	}
	if sec := s.Security; sec != nil && sec.Kind == domain.SecurityReality && sec.SpiderX != "" {
		b.warn("REALITY spiderX is only emitted by xray; %s ignores it", b.opts.Core)
	}
}

// mapLogLevel translates sing-box's level names for xray and mihomo.
func mapLogLevel(level string) string {
	switch level {
	case "trace", "debug":
		return "debug"
	case "info":
		return "info"
	case "error", "fatal":
		return "error"
	default:
		return "warning"
	}
}
