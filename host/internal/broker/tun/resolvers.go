package tun

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"noctis/internal/privileged"
)

// maxResolvers bounds how many system resolvers are routed into the capture.
const maxResolvers = 8

// A resolver on the machine's connected subnet (a home router that DHCP names as
// the resolver) is reached over a route more specific than the capture's split
// routes, so its queries never enter the utun: they leave on the physical
// interface, are not the gateway's group, and the filter blocks them. Every name
// lookup then fails while mode 3 appears protected (the first root run, Task 13,
// review C1). The capture therefore also routes each resolver's own address, as a
// host route that outranks the connected subnet, into the utun, where the DNS
// hijack answers it.
//
// The addresses are read by the broker, as root, from the system itself; the
// client never names them.

var nameserverLine = regexp.MustCompile(`^\s*nameserver\[\d+\]\s*:\s*(\S+)\s*$`)

// ParseResolvers reads `scutil --dns` and returns the IP literals of its
// nameserver lines, once each and in order. Nothing else in the text is used:
// a line that does not parse as an address (a name, an address with a zone) is
// ignored, so what a resolver configuration says cannot put anything but an
// address in the capture's routes.
func ParseResolvers(out string) []netip.Addr {
	var res []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, l := range strings.Split(out, "\n") {
		m := nameserverLine.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		a, err := netip.ParseAddr(m[1])
		if err != nil || a.Zone() != "" {
			continue
		}
		a = a.Unmap()
		if !seen[a] {
			seen[a] = true
			res = append(res, a)
		}
	}
	return res
}

// resolverRefusal says why an address cannot be a routed resolver, or "".
func resolverRefusal(a netip.Addr, tun4, tun6 netip.Prefix, v6 bool) string {
	switch {
	case !a.IsValid():
		return "not an address"
	case a.IsUnspecified() || a.IsMulticast() || a.IsLoopback():
		return "not a routable unicast address"
	case a.IsLinkLocalUnicast():
		return "link-local"
	case !a.IsGlobalUnicast() && !a.IsPrivate():
		return "not a unicast address"
	case a.Is4() && tun4.Contains(a), a.Is6() && tun6.Contains(a):
		return "inside the capture's own subnet"
	case a.Is6() && !v6:
		return "IPv6 is blocked"
	}
	return ""
}

func tunPrefixes() (netip.Prefix, netip.Prefix) {
	return netip.MustParsePrefix(captureInet4), netip.MustParsePrefix(captureInet6)
}

// FilterResolvers keeps the addresses a capture can route: unicast, not
// loopback, not link-local, not inside the capture's own subnets, no IPv6 while
// IPv6 is blocked, and at most maxResolvers. A system resolver list is not
// trusted to be tidy (it has 127.0.0.53-style local stubs, link-local
// addresses), so this drops rather than fails.
func FilterResolvers(in []netip.Addr, spec privileged.TUNSpec) []netip.Addr {
	t4, t6 := tunPrefixes()
	var out []netip.Addr
	for _, a := range in {
		if resolverRefusal(a, t4, t6, spec.IPv6Policy == "proxy") != "" || len(out) == maxResolvers {
			continue
		}
		out = append(out, a)
	}
	return out
}

// validateResolvers is the strict form CaptureConfig applies: whatever reaches
// it was already filtered, and anything else is a bug or an attack, refused.
func validateResolvers(rs []netip.Addr, v6 bool) error {
	if len(rs) > maxResolvers {
		return fmt.Errorf("%d resolvers, at most %d", len(rs), maxResolvers)
	}
	t4, t6 := tunPrefixes()
	for _, a := range rs {
		if why := resolverRefusal(a, t4, t6, v6); why != "" {
			return fmt.Errorf("resolver %v: %s", a, why)
		}
	}
	return nil
}

// ResolverReader returns the system's resolvers as `scutil --dns` lists them,
// through a Runner (a seam; the argv is fixed).
func ResolverReader(scutil Runner) func() ([]netip.Addr, error) {
	return func() ([]netip.Addr, error) {
		out, errOut, err := scutil(context.Background(), "", "--dns")
		if err != nil {
			return nil, fmt.Errorf("scutil --dns: %w: %s", err, strings.TrimSpace(errOut))
		}
		return ParseResolvers(out), nil
	}
}

var (
	routeGateway = regexp.MustCompile(`(?m)^\s*gateway:\s*(\S+)\s*$`)
	physIface    = regexp.MustCompile(`^[a-z]+[0-9]+$`)
)
