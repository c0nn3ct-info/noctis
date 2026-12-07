package tun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"

	"noctis/internal/present"
)

// ipProbe is the RouteProbe over iproute2's JSON output (ip -j), for linux.
type ipProbe struct{ ip Runner }

// NewIPProbe is the RouteProbe that asks `ip -j`.
func NewIPProbe(ip Runner) RouteProbe { return ipProbe{ip: ip} }

// ipJSON runs ip with args and decodes its JSON array output into v.
func (p ipProbe) ipJSON(v any, args ...string) error {
	out, errOut, err := p.ip(context.Background(), "", args...)
	if err != nil {
		return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, present.Line(strings.TrimSpace(errOut)))
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("ip %s: bad JSON: %w", strings.Join(args, " "), err)
	}
	return nil
}

// lookup is the routeLookup over `ip -j route get fibmatch`: fibmatch prints the
// route that matched (dst is its prefix) instead of the flow's resolved path.
func (p ipProbe) lookup(addr string) (string, int, error) {
	var routes []struct {
		Dst string `json:"dst"`
		Dev string `json:"dev"`
	}
	if err := p.ipJSON(&routes, "-j", "route", "get", "fibmatch", addr); err != nil {
		return "", 0, err
	}
	if len(routes) == 0 || routes[0].Dev == "" {
		return "", 0, fmt.Errorf("ip -j route get fibmatch %s: no interface for the route", addr)
	}
	r := routes[0]
	switch {
	case r.Dst == "default":
		return r.Dev, 0, nil
	case strings.Contains(r.Dst, "/"):
		pfx, err := netip.ParsePrefix(r.Dst)
		if err != nil {
			return "", 0, fmt.Errorf("ip -j route get fibmatch %s: destination %q: %w", addr, r.Dst, err)
		}
		return r.Dev, pfx.Bits(), nil
	default:
		if _, err := netip.ParseAddr(r.Dst); err != nil {
			return "", 0, fmt.Errorf("ip -j route get fibmatch %s: destination %q: %w", addr, r.Dst, err)
		}
		return r.Dev, 32, nil
	}
}

func (p ipProbe) DefaultVia() (string, error) { return defaultVia(p.lookup) }

func (p ipProbe) Interfaces() ([]string, error) {
	var links []struct {
		Name string `json:"ifname"`
	}
	if err := p.ipJSON(&links, "-j", "link", "show"); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(links))
	for _, l := range links {
		names = append(names, l.Name)
	}
	return names, nil
}

func (p ipProbe) Exists(iface string) bool {
	names, err := p.Interfaces()
	if err != nil {
		return false
	}
	for _, n := range names {
		if n == iface {
			return true
		}
	}
	return false
}

// IsCapture is whether the interface itself looks like the capture; like the
// macOS probe it does not look at routes.
func (p ipProbe) IsCapture(iface string, wantV6 bool) bool {
	if iface != CaptureIface {
		return false
	}
	var links []struct {
		MTU  int `json:"mtu"`
		Addr []struct {
			Family string `json:"family"`
			Local  string `json:"local"`
		} `json:"addr_info"`
	}
	if err := p.ipJSON(&links, "-j", "addr", "show", "dev", iface); err != nil || len(links) == 0 {
		return false
	}
	if links[0].MTU != captureMTU {
		return false
	}
	v4, v6 := false, !wantV6
	for _, a := range links[0].Addr {
		switch {
		case a.Family == "inet" && a.Local == captureAddr:
			v4 = true
		case a.Family == "inet6" && a.Local == captureAddr6:
			v6 = true
		}
	}
	return v4 && v6
}
