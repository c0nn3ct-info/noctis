package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SIP008: `{"version": 1, "servers": [{server, server_port, password, method,
// remarks, plugin, plugin_opts}]}`. Shadowsocks only.
func parseSIP008(raw string) *Payload {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") || jsonTooDeep(trimmed, MaxDepth) {
		return nil
	}
	var doc struct {
		Servers []map[string]any `json:"servers"`
	}
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil || doc.Servers == nil {
		return nil
	}
	p := &Payload{Servers: []*Server{}}
	for i, e := range doc.Servers {
		if i >= MaxEntries {
			p.Skipped = append(p.Skipped, fmt.Sprintf("stopped after %d entries", MaxEntries))
			break
		}
		host, port := asStr(e["server"]), asPort(e["server_port"], false)
		password, method := asStr(e["password"]), asStr(e["method"])
		if host == "" || port == 0 || password == "" || method == "" {
			p.Skipped = append(p.Skipped, fmt.Sprintf("entry %d: missing server, port, password or method", i+1))
			continue
		}
		p.Servers = append(p.Servers, &Server{
			Protocol: Shadowsocks, Name: nameOr(asStr(e["remarks"]), host, port),
			Host: host, Port: port, Raw: compactJSON(e),
			Method: method, Password: password,
			Plugin: asStr(e["plugin"]), PluginOpts: asStr(e["plugin_opts"]),
		})
	}
	if len(p.Servers) == 0 {
		return nil
	}
	return p
}
