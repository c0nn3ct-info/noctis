package tun

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// GatewayRoute is the host route macOS itself keeps to the default gateway of an
// interface (`GW/32 link#N UCS en0`). When the gateway is also a resolver the
// capture routes, the capture core's own route for that address replaces it, and
// nothing brings it back when the core ends: configd adds it when the interface
// is configured and does not look again. Within the connected subnet the subnet's
// route covers for it. A gateway outside the subnet (an address with a /32 mask)
// is reachable by this route alone, so without it the machine is left with no
// network until it joins one again. It goes into the journal, so every path that
// ends a capture puts it back.
type GatewayRoute struct {
	// Address is the gateway's address, as a bare IPv4 literal.
	Address string
	// Interface is the physical interface the route leads to.
	Interface string
}

// FindGatewayRouteFunc reads the route a capture that routes these resolvers is about
// to replace; nil with no error when there is none.
type FindGatewayRouteFunc func(resolvers []netip.Addr) (*GatewayRoute, error)

// RestoreGatewayRouteFunc puts the route back if it is gone, and checks that it is
// there. On another network by now, or on none, it does nothing: the system made
// its own routes for that one.
type RestoreGatewayRouteFunc func(GatewayRoute) error

// The capture's interface, and its routes with it, can outlive the core by a
// moment. A package var so tests can shorten the wait.
const gatewayRouteTries = 10

var gatewayRouteWait = 100 * time.Millisecond

// SystemGatewayRoute reads and restores that route with route(8). A lookup of the
// exact network (`get -net GW/32`) does not match the kernel's neighbour entry for
// the gateway, unlike a lookup of the host, and answers with the covering route
// when there is none (measured as root on macOS 27.3.1). As in GatewayPin no exit
// status is believed: an add is checked by looking again.
func SystemGatewayRoute(route Runner) (FindGatewayRouteFunc, RestoreGatewayRouteFunc) {
	ctx := context.Background()
	// look says whether the gateway's /32 is the system's own route through iface,
	// and names the interface of any other unscoped route in its place.
	look := func(gw, iface string) (there bool, other string, err error) {
		out, errOut, err := route(ctx, "", "-n", "get", "-net", gw+"/32")
		if err != nil {
			return false, "", fmt.Errorf("route -n get -net %s/32: %w: %s", gw, err, strings.TrimSpace(errOut))
		}
		dm, im := routeDestination.FindStringSubmatch(out), routeIface.FindStringSubmatch(out)
		flags := flagsOf(out)
		if dm == nil || im == nil || dm[1] != gw || flags["IFSCOPE"] {
			return false, "", nil
		}
		if im[1] != iface || flags["GATEWAY"] || !flags["STATIC"] {
			return false, im[1], nil
		}
		return true, "", nil
	}
	find := func(resolvers []netip.Addr) (*GatewayRoute, error) {
		if len(resolvers) == 0 {
			return nil, nil
		}
		gw, iface, err := defaultGateway(ctx, route)
		if err != nil {
			return nil, err
		}
		if !gw.Is4() || !slices.Contains(resolvers, gw) {
			return nil, nil
		}
		there, _, err := look(gw.String(), iface)
		if err != nil || !there {
			return nil, err
		}
		return &GatewayRoute{Address: gw.String(), Interface: iface}, nil
	}
	restore := func(r GatewayRoute) error {
		// The record is root's own, but what reaches argv is checked all the same.
		a, err := netip.ParseAddr(r.Address)
		if err != nil || !a.Is4() || !physIface.MatchString(r.Interface) || utunName.MatchString(r.Interface) {
			return fmt.Errorf("the journalled gateway route (%q, %q) is not one this broker records", r.Address, r.Interface)
		}
		gw, iface, err := defaultGateway(ctx, route)
		if err != nil {
			return err
		}
		if gw != a || iface != r.Interface {
			return nil
		}
		var last string
		for i := range gatewayRouteTries {
			if i > 0 {
				time.Sleep(gatewayRouteWait)
			}
			there, other, err := look(r.Address, iface)
			if err != nil || there {
				return err
			}
			if other != "" {
				last = "another route for it goes through " + other
				continue
			}
			out, errOut, err := route(ctx, "", "-n", "add", "-net", r.Address+"/32", "-interface", iface, "-cloning")
			if err != nil {
				return fmt.Errorf("route add %s/32: %w: %s", r.Address, err, strings.TrimSpace(errOut))
			}
			last = strings.TrimSpace(out + errOut)
			if there, _, err := look(r.Address, iface); err != nil || there {
				return err
			}
		}
		return fmt.Errorf("the route is still not there: %s", last)
	}
	return find, restore
}

// defaultGateway is the default route's gateway and its physical interface. The
// address is the zero one when there is no network, or when the default route has
// no plain gateway or leads into a tunnel.
func defaultGateway(ctx context.Context, route Runner) (netip.Addr, string, error) {
	out, errOut, err := route(ctx, "", "-n", "get", "default")
	if err != nil {
		return netip.Addr{}, "", fmt.Errorf("route -n get default: %w: %s", err, strings.TrimSpace(errOut))
	}
	gm, im := routeGateway.FindStringSubmatch(out), routeIface.FindStringSubmatch(out)
	if gm == nil || im == nil || !physIface.MatchString(im[1]) || utunName.MatchString(im[1]) {
		return netip.Addr{}, "", nil
	}
	gw, err := netip.ParseAddr(gm[1])
	if err != nil || gw.Zone() != "" {
		return netip.Addr{}, "", nil
	}
	return gw.Unmap(), im[1], nil
}

// flagsOf is the set of flags in an answer of `route get`.
func flagsOf(out string) map[string]bool {
	flags := map[string]bool{}
	if m := routeFlags.FindStringSubmatch(out); m != nil {
		for _, f := range strings.Split(m[1], ",") {
			flags[f] = true
		}
	}
	return flags
}
