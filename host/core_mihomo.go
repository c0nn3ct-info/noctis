package main

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"noctis/internal/compile"
)

func init() { registerCore(mihomoCore{}) }

// mihomoCore drives MetaCubeX/mihomo (Clash.Meta). Config is YAML; launched
// with `mihomo -d <dataDir> -f <config.yaml>`; the local SOCKS/mixed port lives
// on a `listeners:` entry; outbounds bind to an interface via top-level
// `interface-name`.
type mihomoCore struct{}

func (mihomoCore) ID() string        { return "mihomo" }
func (mihomoCore) ConfigExt() string { return "yaml" }

func (mihomoCore) Locate() (string, error) {
	return locateBinary("MIHOMO_BIN", []string{"mihomo", "clash-meta", "clash.meta"})
}

func (mihomoCore) RunArgs(cfgPath, dataDir string) []string {
	return []string{"-d", dataDir, "-f", cfgPath}
}

func (mihomoCore) InjectPort(raw []byte, port int) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("config not yaml: %w", err)
	}
	patched := false
	if listeners, ok := doc["listeners"].([]any); ok {
		for _, l := range listeners {
			if m, ok := l.(map[string]any); ok {
				m["port"] = port
				patched = true
			}
		}
	}
	// Also honor the shorthand inbound keys if present.
	for _, key := range []string{"mixed-port", "socks-port", "port"} {
		if _, ok := doc[key]; ok {
			doc[key] = port
			patched = true
		}
	}
	if !patched {
		return nil, errors.New("config has no listener to bind a port to")
	}
	return yaml.Marshal(doc)
}

// SupportsClashAPI is always true: mihomo's Clash API is built in.
func (mihomoCore) SupportsClashAPI() bool { return true }

// InjectClashAPI binds the built-in Clash API via the top-level
// external-controller + secret keys.
func (mihomoCore) InjectClashAPI(raw []byte, addr, secret string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	doc["external-controller"] = addr
	doc["secret"] = secret
	return yaml.Marshal(doc)
}

func (mihomoCore) InjectBindInterface(raw []byte, iface string) ([]byte, error) {
	if iface == "" {
		return raw, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	doc["interface-name"] = iface
	return yaml.Marshal(doc)
}

// InjectGatewayDetour routes the whole config through the broker's gateway.
// Keys per the mihomo wiki:
//   - https://wiki.metacubex.one/en/config/proxies/dialer-proxy/ --
//     `dialer-proxy`: "the current proxies entry establishes network
//     connections through dialer-proxy", naming a proxy by its name;
//   - https://wiki.metacubex.one/en/config/proxies/socks/ -- a `socks5` proxy
//     with `server`, `port`, `username`, `password`, `udp`;
//   - https://wiki.metacubex.one/en/config/dns/ -- a resolver's `#<proxy>`
//     suffix sends its queries through that proxy, further parameters joined
//     with `&`.
//
// DIRECT is built in and cannot be redefined, so everything that names it --
// a rule's target, a group's member, a resolver's `#DIRECT` -- names the
// gateway instead. The top-level and per-proxy `interface-name` bind to the
// adapter the filter blocks, so they go.
func (mihomoCore) InjectGatewayDetour(raw []byte, gw compile.Gateway) ([]byte, error) {
	if err := checkGateway(gw); err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	name := compile.GatewayTag
	delete(doc, "interface-name")
	proxies, _ := doc["proxies"].([]any)
	kept := make([]any, 0, len(proxies)+1)
	for _, p := range proxies {
		if m, ok := p.(map[string]any); ok {
			if n, _ := m["name"].(string); n == name {
				continue
			}
			delete(m, "interface-name")
			// DIRECT as a dialer is the adapter the filter blocks, the same as
			// none.
			if d, _ := m["dialer-proxy"].(string); d == "" || d == "DIRECT" {
				m["dialer-proxy"] = name
			}
		}
		kept = append(kept, p)
	}
	// A provider's proxies are not in the config to rewrite one by one; the
	// provider's `override` sets a field on every proxy it brings, which is
	// how the dialer-proxy page itself says to chain a whole provider.
	if providers, ok := doc["proxy-providers"].(map[string]any); ok {
		for _, pv := range providers {
			m, ok := pv.(map[string]any)
			if !ok {
				continue
			}
			// The provider's own download goes the same way.
			if d, _ := m["proxy"].(string); d == "" || d == "DIRECT" {
				m["proxy"] = name
			}
			override, ok := m["override"].(map[string]any)
			if !ok {
				override = map[string]any{}
				m["override"] = override
			}
			delete(override, "interface-name")
			if d, _ := override["dialer-proxy"].(string); d == "" || d == "DIRECT" {
				override["dialer-proxy"] = name
			}
		}
	}
	doc["proxies"] = append(kept, map[string]any{
		"name": name, "type": "socks5", "server": compile.DefaultListen, "port": gw.Port,
		"username": gw.User, "password": gw.Pass, "udp": true,
	})
	groups, _ := doc["proxy-groups"].([]any)
	for _, g := range groups {
		if m, ok := g.(map[string]any); ok {
			members, _ := m["proxies"].([]any)
			for i, p := range members {
				if p == "DIRECT" {
					members[i] = name
				}
			}
		}
	}
	rules, _ := doc["rules"].([]any)
	for i, r := range rules {
		if s, ok := r.(string); ok {
			rules[i] = mihomoRuleTarget(s, name)
		}
	}
	if dns, ok := doc["dns"].(map[string]any); ok {
		for _, key := range []string{"default-nameserver", "nameserver", "fallback", "proxy-server-nameserver", "direct-nameserver"} {
			mihomoResolversThrough(dns[key], name)
		}
		if policy, ok := dns["nameserver-policy"].(map[string]any); ok {
			for k, v := range policy {
				if s, ok := v.(string); ok {
					policy[k] = mihomoResolverThrough(s, name)
					continue
				}
				mihomoResolversThrough(v, name)
			}
		}
	}
	return yaml.Marshal(doc)
}

// mihomoRuleTarget retargets a rule that sends traffic DIRECT. The target is
// the last field, or the one before a trailing `no-resolve` / `src` option;
// it is found from the end because a logic rule's payload holds commas of its
// own.
func mihomoRuleTarget(rule, name string) string {
	fields := strings.Split(rule, ",")
	i := len(fields) - 1
	if i > 1 && (fields[i] == "no-resolve" || fields[i] == "src") {
		i--
	}
	if fields[i] == "DIRECT" {
		fields[i] = name
	}
	return strings.Join(fields, ",")
}

// mihomoResolversThrough sends every resolver in a list through the gateway.
func mihomoResolversThrough(v any, name string) {
	list, _ := v.([]any)
	for i, s := range list {
		if str, ok := s.(string); ok {
			list[i] = mihomoResolverThrough(str, name)
		}
	}
}

// mihomoResolverThrough sends one resolver through the gateway. One that
// already names a proxy keeps it -- a resolver riding the tunnel is where the
// user's queries belong -- unless that proxy is DIRECT.
func mihomoResolverThrough(addr, name string) string {
	base, params, has := strings.Cut(addr, "#")
	if !has {
		return addr + "#" + name
	}
	parts := strings.Split(params, "&")
	for i, p := range parts {
		if strings.Contains(p, "=") {
			continue
		}
		if p == "DIRECT" {
			parts[i] = name
		}
		return base + "#" + strings.Join(parts, "&")
	}
	return base + "#" + name + "&" + params
}
