package tun

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

var routeDestination = regexp.MustCompile(`(?m)^\s*destination:\s*(\S+)\s*$`)
var routeFlags = regexp.MustCompile(`(?m)^\s*flags:\s*<([^>]*)>\s*$`)

// ScopedRoute is the host route, scoped to a physical interface, that GatewayPin
// added for the default gateway. It is what the journal records so that every
// path that ends a capture, a recovery included, can take it away again.
type ScopedRoute struct {
	// Address is the gateway's address, as a bare IP literal.
	Address string
	// Interface is the physical interface the route is scoped to.
	Interface string
	// Added is true when this broker created the route. A route that was already
	// there is never recorded, and a record without Added is never deleted.
	Added bool
}

// PinFunc adds the pin for the resolvers a capture routes, if one is needed. It
// returns nil with no error when nothing needed pinning, and an error when the
// pin could not be made or the route was already there (not ours, left alone).
type PinFunc func(resolvers []netip.Addr) (*ScopedRoute, error)

// UnpinFunc removes a route a PinFunc added, and checks that it went.
type UnpinFunc func(ScopedRoute) error

// GatewayPin keeps the default gateway reachable for the gateway's own dials
// when it is also one of the routed resolvers. The resolver's host route into
// the capture replaces the interface route the next-hop lookup of the gateway's
// interface-bound sockets needs, so every direct dial of the gateway failed
// while protected. The pin adds a route for that one address scoped to the
// physical interface (-ifscope, cloning): bound sockets see it, unscoped
// lookups, which are the system resolver's, still find the capture's.
//
// route(8) exits 0 whether or not the routing socket took the change (Apple's
// route.c ends an add, a delete and a change in exit(0); the error is only
// printed), so no exit status is believed. An add is checked by asking
// `route -n get -ifscope <iface> <addr>` whether a static host route for exactly
// that address is there; a delete is repeated until route says "not in table",
// because a lookup cannot see a pin that the neighbour entry cloned from it
// shadows. A route found before the add, or reported as "File exists" by it, is
// not ours: it is not returned, so it is not journalled, and no Unpin ever deletes
// it (macOS's own IPMonitor installs such a route on some networks).
//
// Fixed argv; the address is a parsed netip.Addr and the interface a bare name.
func GatewayPin(route Runner) (PinFunc, UnpinFunc) {
	ctx := context.Background()
	// present asks whether a static host route for addr, scoped to iface, exists.
	// A scoped lookup with none answers with the covering route, whose destination
	// is not the address; "not in table" is an answer too. The gateway always has a
	// neighbour entry as well, and a scoped lookup of it answers with the same
	// destination and interface as a route would (measured as root: flags
	// <UP,HOST,DONE,LLINFO,WASCLONED,IFSCOPE,IFREF,ROUTER>). That entry is the
	// kernel's, comes and goes with ARP, and is neither a pin nor a foreign route,
	// so only an answer flagged STATIC, and neither LLINFO nor WASCLONED, counts.
	present := func(addr netip.Addr, iface string) (bool, error) {
		out, errOut, err := route(ctx, "", "-n", "get", "-ifscope", iface, addr.String())
		if err != nil {
			if strings.Contains(out+errOut, "not in table") {
				return false, nil
			}
			return false, fmt.Errorf("route -n get -ifscope %s %s: %w: %s", iface, addr, err, strings.TrimSpace(errOut))
		}
		dm, im := routeDestination.FindStringSubmatch(out), routeIface.FindStringSubmatch(out)
		if dm == nil || im == nil || dm[1] != addr.String() || im[1] != iface {
			return false, nil
		}
		fm := routeFlags.FindStringSubmatch(out)
		if fm == nil {
			return false, nil
		}
		flags := map[string]bool{}
		for _, f := range strings.Split(fm[1], ",") {
			flags[f] = true
		}
		return flags["STATIC"] && !flags["LLINFO"] && !flags["WASCLONED"], nil
	}
	pin := func(resolvers []netip.Addr) (*ScopedRoute, error) {
		if len(resolvers) == 0 {
			return nil, nil
		}
		out, errOut, err := route(ctx, "", "-n", "get", "default")
		if err != nil {
			return nil, fmt.Errorf("route -n get default: %w: %s", err, strings.TrimSpace(errOut))
		}
		gm, im := routeGateway.FindStringSubmatch(out), routeIface.FindStringSubmatch(out)
		if gm == nil || im == nil || !physIface.MatchString(im[1]) || utunName.MatchString(im[1]) {
			return nil, nil
		}
		gw, err := netip.ParseAddr(gm[1])
		if err != nil || gw.Zone() != "" {
			return nil, nil
		}
		gw = gw.Unmap()
		found := false
		for _, r := range resolvers {
			if r == gw {
				found = true
			}
		}
		if !found {
			return nil, nil
		}
		iface := im[1]
		exists := fmt.Errorf("a route for %s scoped to %s already exists, so it is not ours and is left as it is", gw, iface)
		if there, err := present(gw, iface); err != nil {
			return nil, err
		} else if there {
			return nil, exists
		}
		host := netip.PrefixFrom(gw, gw.BitLen()).String()
		out, errOut, err = route(ctx, "", "-n", "add", "-net", host, "-interface", iface, "-ifscope", iface, "-cloning")
		if err != nil {
			return nil, fmt.Errorf("route add %s scoped to %s: %w: %s", host, iface, err, strings.TrimSpace(errOut))
		}
		if strings.Contains(out+errOut, "File exists") {
			return nil, exists
		}
		if there, err := present(gw, iface); err != nil {
			return nil, err
		} else if !there {
			return nil, fmt.Errorf("route add %s scoped to %s did not take: %s", host, iface, strings.TrimSpace(out+errOut))
		}
		return &ScopedRoute{Address: gw.String(), Interface: iface, Added: true}, nil
	}
	unpin := func(r ScopedRoute) error {
		// A route this broker did not add is not its to delete, whatever a record says.
		if !r.Added {
			return nil
		}
		// The record is root's own, but what reaches argv is checked all the same.
		a, err := netip.ParseAddr(r.Address)
		if err != nil || a.Zone() != "" || !physIface.MatchString(r.Interface) || utunName.MatchString(r.Interface) {
			return fmt.Errorf("the journalled scoped route (%q, %q) is not one this broker adds", r.Address, r.Interface)
		}
		a = a.Unmap()
		// The route is deleted and the delete is repeated until route says "not in
		// table". A lookup cannot say whether it is still there: once traffic has
		// used the pin, the kernel's neighbour entry for the gateway is cloned from it
		// and a scoped `get` answers with that entry (LLINFO, WASCLONED), the same
		// answer as with no pin at all (found in the final fix wave: a lookup-first
		// removal left the route behind after a real session). The delete is safe
		// without a look first: `-net GW/32` does not match the neighbour entry
		// (measured as root: "not in table", the entry untouched), and the record's
		// Added is the proof the route is ours.
		host := netip.PrefixFrom(a, a.BitLen()).String()
		for range 3 {
			out, errOut, err := route(ctx, "", "-n", "delete", "-net", host, "-ifscope", r.Interface)
			if strings.Contains(out+errOut, "not in table") {
				return nil
			}
			if err != nil {
				return fmt.Errorf("route delete %s scoped to %s: %w: %s", host, r.Interface, err, strings.TrimSpace(errOut))
			}
			if !strings.Contains(out, "delete net") {
				return fmt.Errorf("route delete %s scoped to %s did not take: %s", host, r.Interface, strings.TrimSpace(out+errOut))
			}
		}
		return fmt.Errorf("route delete %s scoped to %s: the route is still there after three deletes", host, r.Interface)
	}
	return pin, unpin
}
