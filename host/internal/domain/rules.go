package domain

import "strings"

// Domain rule entries, split into what a core can match on.
//
// One law covers both forms an entry can take: an entry names a domain, and a
// domain rule covers that domain and everything under it. A wildcard-free
// entry is a suffix match, which every core implements natively. An entry
// carrying `*` or `?` is a glob over the whole hostname, which no suffix
// matcher can express, so it becomes an anchored regular expression — and the
// expression carries the same subtree rule as an optional leading label group,
// so `rutor.*` reaches `www.rutor.info` the way `rutor.info` reaches it.
//
// All three cores are Go programs, so the regex source is RE2 for all of them,
// and it arrives anchored because their matchers search rather than match
// whole.

// DomainPatterns is one bucket's domains, split.
type DomainPatterns struct {
	// Plain are wildcard-free hosts: the host itself and any subdomain.
	Plain []string
	// Regex are anchored RE2 sources, one per wildcard entry.
	Regex []string
}

// HasWildcard reports whether an entry is a glob.
func HasWildcard(entry string) bool {
	return strings.ContainsAny(entry, "*?")
}

// hostGlobBody escapes a hostname glob into an unanchored RE2 fragment.
func hostGlobBody(pattern string) string {
	var b strings.Builder
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		case '.', '+', '^', '$', '{', '}', '(', ')', '|', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// HostGlobSubtreeSource turns a hostname glob into an anchored RE2 source that
// matches what the glob names and any subdomain of it. The leading group is
// what makes a glob entry obey the same subtree rule as a plain one; it is a
// no-op for an entry that already starts with `*`.
func HostGlobSubtreeSource(pattern string) string {
	return `^(?:.*\.)?` + hostGlobBody(pattern) + `$`
}

// SplitDomainPatterns sorts entries into plain hosts and globs, dropping blanks,
// each in the form a request carries (HostASCII).
func SplitDomainPatterns(entries []string) DomainPatterns {
	var out DomainPatterns
	for _, raw := range entries {
		entry := HostASCII(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if HasWildcard(entry) {
			out.Regex = append(out.Regex, HostGlobSubtreeSource(entry))
		} else {
			out.Plain = append(out.Plain, entry)
		}
	}
	return out
}

// Direction is one of the three buckets.
type Direction string

const (
	DirectionDirect Direction = "direct"
	DirectionProxy  Direction = "proxy"
	DirectionBlock  Direction = "block"
)

// DefaultRuleOrder is the order rules are evaluated in when a profile does not
// say: what was always the behaviour.
const DefaultRuleOrder RuleOrder = "direct-proxy-block"

// Directions is the evaluation order a RuleOrder names. An unknown or empty
// order is the default.
func (o RuleOrder) Directions() []Direction {
	if !ruleOrders[o] {
		o = DefaultRuleOrder
	}
	parts := strings.Split(string(o), "-")
	out := make([]Direction, 0, 3)
	for _, p := range parts {
		out = append(out, Direction(p))
	}
	return out
}

// Bucket is one direction's rules out of a Routing.
type Bucket struct {
	Direction Direction
	Domains   []string
	Geosite   []string
	GeoIP     []string
}

// Buckets returns the three buckets in the routing's evaluation order.
func (r *Routing) Buckets() []Bucket {
	by := map[Direction]Bucket{
		DirectionDirect: {DirectionDirect, r.DirectDomains, r.DirectGeosite, r.DirectGeoIP},
		DirectionProxy:  {DirectionProxy, r.ProxyDomains, r.ProxyGeosite, r.ProxyGeoIP},
		DirectionBlock:  {DirectionBlock, r.BlockDomains, r.BlockGeosite, r.BlockGeoIP},
	}
	var out []Bucket
	for _, d := range r.RuleOrder.Directions() {
		out = append(out, by[d])
	}
	return out
}
