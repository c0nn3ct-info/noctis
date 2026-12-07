// Package tun is the broker's side of mode 3: what it writes for the capture
// core. The capture config is generated here, from the typed privileged.TUNSpec,
// and never taken from the client, so no server credential or client-chosen path
// ever reaches a root-owned process (§4.5).
package tun

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"runtime"

	"noctis/internal/compile"
	"noctis/internal/privileged"
)

// Tags the capture config uses to wire its parts together.
const (
	tunTag      = "tun-in"
	gatewayTag  = "gateway-in"
	upstreamTag = "upstream"
	fakeIPTag   = "fakeip"
	// fakeIPTTL is the TTL, in seconds, of a fake address's answer.
	fakeIPTTL = 1
	dnsUpTag  = "dns-upstream"
	dnsGWTag  = "dns-gateway"
)

// The routes sing-box installs for auto_route on darwin, as it lists them: the
// whole address space but 0.0.0.0/8 and ::/8, split so that none is a default
// route (see CaptureConfig).
var (
	splitV4 = []string{"1.0.0.0/8", "2.0.0.0/7", "4.0.0.0/6", "8.0.0.0/5", "16.0.0.0/4", "32.0.0.0/3", "64.0.0.0/2", "128.0.0.0/1"}
	splitV6 = []string{"100::/8", "200::/7", "400::/6", "800::/5", "1000::/4", "2000::/3", "4000::/2", "8000::/1"}
)

// The capture's interface, fixed by the design (§4.4): the utun subnet and its MTU;
// the stack is per OS, see privileged.CaptureStack. The addresses sit outside every range the capture routes
// specially (loopback, the FakeIP pools, the LAN), so they are not the client's
// to choose; the client already sends exactly these.
const (
	captureInet4 = "172.19.0.1/30"
	captureInet6 = "fdfe:dcba:9876::1/126"
	captureMTU   = 9000
)

// CaptureConfig renders the config of the capture sing-box (the pinned modern
// schema). It carries everything from the utun to the session's loopback
// upstream, and a SOCKS gateway on loopback that sends what the session's core
// dials out of the physical interface directly. gw holds the gateway's
// credentials; gatewayPort is where it listens. resolvers are the system's
// resolver addresses, read by the broker (ResolverReader) and filtered
// (FilterResolvers), never the client's: each is routed into the utun as a host
// route, so a resolver on the connected subnet is reached through the capture's
// DNS hijack. They are validated here again, strictly.
//
// strict_route is true whatever spec.StrictRoute says: that flag is the client's
// computed intent, and the broker applies its own strict_route decision
// (spec.go), which for the capture is always on so no route leaks around the
// utun.
func CaptureConfig(spec privileged.TUNSpec, gw privileged.Upstream, gatewayPort int, resolvers []netip.Addr) ([]byte, error) {
	return CaptureConfigFor("darwin", spec, gw, gatewayPort, resolvers)
}

// captureGOOS is the OS the Manager builds the capture config for; a variable so tests can ask for another.
var captureGOOS = runtime.GOOS

// CaptureConfigFor is CaptureConfig for one OS: "darwin" is CaptureConfig's form; "linux" names the
// interface noctis0 and takes no resolvers; "windows" is linux's form; any other OS is an error.
func CaptureConfigFor(goos string, spec privileged.TUNSpec, gw privileged.Upstream, gatewayPort int, resolvers []netip.Addr) ([]byte, error) {
	if goos != "darwin" && goos != "linux" && goos != "windows" {
		return nil, fmt.Errorf("no capture config for %s", goos)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	stack := privileged.CaptureStack(goos)
	if spec.Inet4 != captureInet4 || spec.MTU != captureMTU || spec.Stack != stack {
		return nil, fmt.Errorf("the capture interface is %s mtu %d stack %s, not %s mtu %d stack %s",
			spec.Inet4, spec.MTU, spec.Stack, captureInet4, captureMTU, stack)
	}
	if spec.Inet6 != "" && spec.Inet6 != captureInet6 {
		return nil, fmt.Errorf("inet6 %q is not %s", spec.Inet6, captureInet6)
	}
	if spec.IPv6Policy == "proxy" && spec.Inet6 == "" {
		return nil, fmt.Errorf("ipv6 policy proxy needs an inet6 address")
	}
	if err := gw.Validate(); err != nil {
		return nil, fmt.Errorf("gateway: %w", err)
	}
	if gatewayPort < 1 || gatewayPort > 65535 {
		return nil, fmt.Errorf("gateway port %d is out of range", gatewayPort)
	}
	if gw.Port != gatewayPort {
		return nil, fmt.Errorf("gateway credentials are for port %d, not %d", gw.Port, gatewayPort)
	}
	if gw.User == spec.Upstream.User || gw.Pass == spec.Upstream.Pass {
		return nil, fmt.Errorf("gateway credentials repeat the upstream's")
	}
	if gatewayPort == spec.Upstream.Port {
		return nil, fmt.Errorf("gateway port %d is the upstream's port", gatewayPort)
	}
	// On linux sing-box's own rules send DNS to every resolver into the capture
	// (measured on 1.13.13), so a resolver host route is neither needed nor wanted.
	// Windows' DNS client asks every adapter's resolvers; the filter closes all
	// but the capture's, whose resolver sing-tun sets to its own next address,
	// where hijack-dns answers. A host route would add nothing there either.
	if (goos == "linux" || goos == "windows") && len(resolvers) > 0 {
		return nil, fmt.Errorf("on %s the capture routes every resolver itself; got %d resolver(s)", goos, len(resolvers))
	}
	v6 := spec.IPv6Policy == "proxy"
	if err := validateResolvers(resolvers, v6); err != nil {
		return nil, err
	}

	tunIn := compile.SingBoxTUNInbound(compile.Endpoint{
		Tag: tunTag, Kind: compile.EndpointTUN,
		Inet4Address: spec.Inet4, Inet6Address: spec.Inet6,
		MTU: spec.MTU, Stack: spec.Stack,
		AutoRoute: true, StrictRoute: true,
	}, spec.IPv6Policy)

	if goos == "linux" || goos == "windows" {
		// The name the nft table and the routing rules match on (nft.go); on
		// Windows the alias the route probe and the route cleaner look for.
		tunIn["interface_name"] = CaptureIface
	}

	if len(resolvers) > 0 {
		// An explicit route_address replaces auto_route's default, so the address
		// space is named again, and the resolvers' host routes follow. It is named
		// in the form sing-box itself installs (1.0.0.0/8, 2.0.0.0/7, ... and
		// 128.0.0.0/1: everything but 0/8), not as 0.0.0.0/1 and 128.0.0.0/1:
		// measured on 1.13.13, with the two halves sing-box's default-interface
		// monitor takes the utun for the machine's default interface, and the
		// gateway's own direct dials fail with "network is unreachable", every
		// remote server included.
		routes := append([]string(nil), splitV4...)
		if v6 {
			routes = append(routes, splitV6...)
		}
		for _, a := range resolvers {
			routes = append(routes, netip.PrefixFrom(a, a.BitLen()).String())
		}
		tunIn["route_address"] = routes
	}

	fakeip := map[string]any{"tag": fakeIPTag, "type": "fakeip", "inet4_range": "198.18.0.0/15"}
	if v6 {
		fakeip["inet6_range"] = "fc00::/18"
	}

	// The rules run in a fixed order: the gateway's traffic is direct before
	// anything else can claim it; a blocked IPv6 is refused before sniffing
	// needs a name; a LAN-direct is an exception that follows the DNS hijack.
	// The v6 reject is defence in depth: pf's block inet6 is the real guard, and
	// the AAAA answer below already makes apps stop asking.
	rules := []map[string]any{
		{"inbound": []string{gatewayTag}, "action": "route", "outbound": "direct"},
	}
	if !v6 {
		rules = append(rules, map[string]any{"inbound": []string{tunTag}, "ip_version": 6, "action": "reject"})
	}
	rules = append(rules,
		map[string]any{"inbound": []string{tunTag}, "action": "sniff"},
		map[string]any{"inbound": []string{tunTag}, "protocol": "dns", "action": "hijack-dns"},
	)
	if spec.LANPolicy == "bypass" {
		rules = append(rules, map[string]any{"inbound": []string{tunTag}, "ip_is_private": true, "action": "route", "outbound": "direct"})
	}

	dnsRules := []map[string]any{
		// rewrite_ttl: sing-box's fake addresses carry a 600 s TTL, and the system
		// resolver's cache keeps them that long after the capture that handed
		// them out is gone (see TestCaptureConfigFakeIPAnswersCarryAShortTTL).
		{"inbound": []string{tunTag}, "query_type": []string{"A", "AAAA"}, "action": "route", "server": fakeIPTag, "rewrite_ttl": fakeIPTTL},
	}
	if !v6 {
		// An empty NOERROR answer lets an app fall back to v4 at once rather
		// than wait on a SERVFAIL.
		dnsRules = append([]map[string]any{{"query_type": []string{"AAAA"}, "action": "predefined", "rcode": "NOERROR"}}, dnsRules...)
	}

	cfg := map[string]any{
		"log": map[string]any{"level": "warn"},
		"dns": map[string]any{
			"servers": []map[string]any{
				fakeip,
				// Queries the fake pool cannot answer go to the chosen resolver
				// through the upstream; the gateway's own lookups (a name a
				// session dials) go out direct and so need a resolver of their own.
				{"tag": dnsUpTag, "type": "udp", "server": spec.DNS, "detour": upstreamTag},
				{"tag": dnsGWTag, "type": "udp", "server": spec.DNS},
			},
			"rules": dnsRules,
			"final": dnsUpTag,
		},
		"inbounds": []map[string]any{
			tunIn,
			{
				"type": "socks", "tag": gatewayTag, "listen": "127.0.0.1", "listen_port": gatewayPort,
				"users": []map[string]any{{"username": gw.User, "password": gw.Pass}},
			},
		},
		"outbounds": []map[string]any{
			{
				"type": "socks", "tag": upstreamTag, "server": "127.0.0.1", "server_port": spec.Upstream.Port,
				"version": "5", "username": spec.Upstream.User, "password": spec.Upstream.Pass,
			},
			{"type": "direct", "tag": "direct"},
		},
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_domain_resolver": map[string]any{"server": dnsGWTag, "strategy": "prefer_ipv4"},
			"rules":                   rules,
			"final":                   upstreamTag,
		},
	}
	// The values are strings, numbers, lists and maps of those, so the encoder
	// cannot fail on them.
	data, _ := json.MarshalIndent(cfg, "", "  ")
	return append(data, '\n'), nil
}
