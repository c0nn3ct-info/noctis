package domain

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Happ-style routing: the rules travel in a `routing` response header as a
// `happ://routing/onadd/<base64 JSON>` URL beside a plain URI-list body, and
// `routing-enable` says whether the panel wants them on by default.

const happPrefix = "happ://routing/onadd/"

// HappRouting is what the header carried.
type HappRouting struct {
	Routing        *Routing
	DefaultEnabled bool
	Name           string
}

// happKeys are the fields that make a JSON object a Happ routing document.
var happKeys = []string{"DirectSites", "ProxySites", "BlockSites", "DirectIp", "ProxyIp", "BlockIp", "GlobalProxy", "RouteOrder"}

// IsHappJSON reports whether a decoded object has any Happ routing key.
func IsHappJSON(doc map[string]any) bool {
	for _, k := range happKeys {
		if _, ok := doc[k]; ok {
			return true
		}
	}
	return false
}

// ParseHappRoutingHeader decodes the `routing` header. nil when it is absent
// or not a Happ blob.
func ParseHappRoutingHeader(header, routingEnable string) *HappRouting {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return nil
	}
	blob := strings.TrimPrefix(trimmed, happPrefix)
	text, ok := TryDecodeBase64(blob)
	if !ok || jsonTooDeep(text, MaxDepth) {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil || doc == nil {
		return nil
	}
	return ConvertHappJSON(doc, routingEnable)
}

var sitePrefixRe = regexp.MustCompile(`(?i)^([a-z]+):(.+)$`)

// happSites splits `geosite:youtube` from bare domains. `ext:` counts as a
// geosite reference; every other prefix (`domain:`, `regexp:`) is stripped and
// the rest kept as a domain.
func happSites(items []string) (geosite, domains []string) {
	for _, raw := range items {
		if m := sitePrefixRe.FindStringSubmatch(raw); m != nil {
			if k := strings.ToLower(m[1]); k == "geosite" || k == "ext" {
				geosite = append(geosite, strings.ToLower(m[2]))
			} else {
				domains = append(domains, m[2])
			}
			continue
		}
		domains = append(domains, raw)
	}
	return geosite, domains
}

// happIPs collapses `geoip:ru` and raw CIDRs into one bucket: sing-box's geoip
// field accepts both.
func happIPs(items []string) []string {
	var out []string
	for _, raw := range items {
		if k, v, ok := strings.Cut(raw, ":"); ok && strings.EqualFold(k, "geoip") {
			out = append(out, strings.ToLower(v))
		} else {
			out = append(out, raw)
		}
	}
	return out
}

// trimmedStrings keeps the non-blank strings of an array, trimmed.
func trimmedStrings(v any) []string {
	var out []string
	for _, s := range asStrList(v) {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ConvertHappJSON maps a decoded Happ document onto the three-bucket model.
func ConvertHappJSON(doc map[string]any, routingEnable string) *HappRouting {
	r := NewRouting()
	var pg, dg, bg []string
	pg, r.ProxyDomains = happSites(trimmedStrings(doc["ProxySites"]))
	dg, r.DirectDomains = happSites(trimmedStrings(doc["DirectSites"]))
	bg, r.BlockDomains = happSites(trimmedStrings(doc["BlockSites"]))
	r.ProxyGeosite, r.DirectGeosite, r.BlockGeosite = nonEmptyList(pg), nonEmptyList(dg), nonEmptyList(bg)
	r.ProxyGeoIP = nonEmptyList(happIPs(trimmedStrings(doc["ProxyIp"])))
	r.DirectGeoIP = nonEmptyList(happIPs(trimmedStrings(doc["DirectIp"])))
	r.BlockGeoIP = nonEmptyList(happIPs(trimmedStrings(doc["BlockIp"])))
	if r.ProxyDomains == nil {
		r.ProxyDomains = []string{}
	}
	if r.DirectDomains == nil {
		r.DirectDomains = []string{}
	}
	if r.BlockDomains == nil {
		r.BlockDomains = []string{}
	}
	r.Mode = RoutingRules
	if truthy(doc["GlobalProxy"]) {
		// The profile runs in rules mode either way: what GlobalProxy says is
		// where the traffic none of its lists names goes.
		r.Mode, r.Unmatched = RoutingGlobal, "proxy"
	}
	r.RuleOrder = ParseRuleOrder(asStr(doc["RouteOrder"]))
	return &HappRouting{
		Routing:        r,
		DefaultEnabled: lower(routingEnable) == "true",
		Name:           strings.TrimSpace(asStr(doc["Name"])),
	}
}
