package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"noctis/internal/compile"
)

func init() { registerCore(xrayCore{}) }

// xrayCore drives XTLS/Xray-core. Config is JSON (camelCase, vnext/streamSettings);
// launched with `xray run -c <config.json>`; SOCKS port lives at inbounds[].port;
// outbounds bind to an interface via streamSettings.sockopt.interface.
type xrayCore struct{}

func (xrayCore) ID() string        { return "xray" }
func (xrayCore) ConfigExt() string { return "json" }

func (xrayCore) Locate() (string, error) {
	return locateBinary("XRAY_BIN", []string{"xray"})
}

func (xrayCore) RunArgs(cfgPath, _ string) []string {
	return []string{"run", "-c", cfgPath}
}

func (xrayCore) InjectPort(raw []byte, port int) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("config not json: %w", err)
	}
	inbounds, ok := doc["inbounds"].([]any)
	if !ok || len(inbounds) == 0 {
		return nil, errors.New("config missing inbounds")
	}
	patched := false
	for _, ib := range inbounds {
		m, ok := ib.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := m["protocol"].(string); p == "socks" || p == "http" {
			m["port"] = port
			patched = true
		}
	}
	if !patched {
		return nil, errors.New("config has no socks inbound")
	}
	return json.MarshalIndent(doc, "", "  ")
}

// xray "outbound" protocols that carry real traffic (freedom/blackhole/dns are
// special and must not be bound to an interface).
var xrayProxyProtocols = map[string]bool{
	"vless": true, "vmess": true, "trojan": true, "shadowsocks": true,
	"socks": true, "http": true, "wireguard": true,
}

// SupportsClashAPI is false: xray-core has no Clash API. Stats degrade
// gracefully — the extension reads the all-false capabilities and shows the
// traffic view as unavailable for this core.
func (xrayCore) SupportsClashAPI() bool { return false }

// InjectClashAPI is a no-op for xray.
func (xrayCore) InjectClashAPI(raw []byte, _, _ string) ([]byte, error) { return raw, nil }

func (xrayCore) InjectBindInterface(raw []byte, iface string) ([]byte, error) {
	if iface == "" {
		return raw, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	obs, ok := doc["outbounds"].([]any)
	if !ok {
		return raw, nil
	}
	for _, ob := range obs {
		m, ok := ob.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := m["protocol"].(string); !xrayProxyProtocols[p] {
			continue
		}
		ss, ok := m["streamSettings"].(map[string]any)
		if !ok {
			ss = map[string]any{}
			m["streamSettings"] = ss
		}
		sock, ok := ss["sockopt"].(map[string]any)
		if !ok {
			sock = map[string]any{}
			ss["sockopt"] = sock
		}
		sock["interface"] = iface
	}
	return json.MarshalIndent(doc, "", "  ")
}

// InjectGatewayDetour routes the whole config through the broker's gateway.
// Keys per the Xray reference:
//   - sockopt, https://xtls.github.io/en/config/transports/sockopt.html --
//     `dialerProxy`: "an outbound identifier. When non-empty, the specified
//     outbound is used to establish the connection"; `interface` binds to an
//     adapter, which the filter blocks, so it is dropped.
//   - socks outbound, https://xtls.github.io/en/config/outbounds/socks.html --
//     the `servers[].address/port/users[].user/pass` form. Current releases
//     also take a flat one; the list form is the one every release reads.
//
// dialerProxy, not proxySettings.tag: proxySettings forwarded the outbound
// whole without its own transport, and xray 26 refuses it outright ("the
// feature outbound proxySettings has been removed and migrated to
// streamSettings.sockopt.dialerProxy", checked against v26.10.29). A proxy
// an older config still chains through proxySettings, or through a
// dialerProxy of its own, reaches the gateway through the outbound it names.
// freedom -- "direct" -- becomes the gateway under its own tag, so the rules
// that name it hold.
//
// The built-in DNS client sends its queries through the routing, so they
// leave by a proxy or by the former freedom; nothing in dns needs a hop of its
// own. A "+local" or "localhost" resolver uses the system's, whose queries the
// capture answers.
func (xrayCore) InjectGatewayDetour(raw []byte, gw compile.Gateway) ([]byte, error) {
	if err := checkGateway(gw); err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	socks := func(tag string) map[string]any {
		return map[string]any{
			"tag": tag, "protocol": "socks",
			"settings": map[string]any{"servers": []any{map[string]any{
				"address": compile.DefaultListen, "port": gw.Port,
				"users": []any{map[string]any{"user": gw.User, "pass": gw.Pass}},
			}}},
		}
	}
	obs, _ := doc["outbounds"].([]any)
	kept := make([]any, 0, len(obs)+1)
	for _, ob := range obs {
		m, ok := ob.(map[string]any)
		if !ok {
			kept = append(kept, ob)
			continue
		}
		tag, _ := m["tag"].(string)
		p, _ := m["protocol"].(string)
		switch {
		case tag == compile.GatewayTag:
			continue
		case p == "freedom":
			m = socks(tag)
		case xrayProxyProtocols[p]:
			xrayDialThrough(m)
		}
		kept = append(kept, m)
	}
	doc["outbounds"] = append(kept, socks(compile.GatewayTag))
	return json.MarshalIndent(doc, "", "  ")
}

// xrayDialThrough points one proxy outbound's socket at the gateway, unless
// the outbound is chained through another already.
func xrayDialThrough(m map[string]any) {
	ps, _ := m["proxySettings"].(map[string]any)
	if tag, _ := ps["tag"].(string); tag != "" {
		return
	}
	ss, ok := m["streamSettings"].(map[string]any)
	if !ok {
		ss = map[string]any{}
		m["streamSettings"] = ss
	}
	sock, ok := ss["sockopt"].(map[string]any)
	if !ok {
		sock = map[string]any{}
		ss["sockopt"] = sock
	}
	delete(sock, "interface")
	if d, _ := sock["dialerProxy"].(string); d == "" {
		sock["dialerProxy"] = compile.GatewayTag
	}
}
