package domain

// RoutingMode is the top-level pick: everything through the tunnel, everything
// direct, or by rules.
type RoutingMode string

const (
	RoutingGlobal RoutingMode = "global"
	RoutingRules  RoutingMode = "rules"
	RoutingDirect RoutingMode = "direct"
)

// RuleOrder decides which bucket wins when a host is in two of them.
type RuleOrder string

// ruleOrders are the six permutations, as the extension spells them.
var ruleOrders = map[RuleOrder]bool{
	"block-proxy-direct": true, "block-direct-proxy": true,
	"proxy-block-direct": true, "proxy-direct-block": true,
	"direct-block-proxy": true, "direct-proxy-block": true,
}

// ParseRuleOrder reads an order token case-insensitively; anything unknown is
// the empty order, which means "the default".
func ParseRuleOrder(v string) RuleOrder {
	o := RuleOrder(lower(v))
	if ruleOrders[o] {
		return o
	}
	return ""
}

// Routing is a rule set: three buckets of domains, three of geosite categories,
// three of geoip, plus what to do with everything else.
//
// It is the extension's ImportedRouting, field for field, because it travels
// in the backup file and in subscription payloads both sides read.
type Routing struct {
	SourceSubscriptionID string      `json:"sourceSubscriptionId,omitempty"`
	Mode                 RoutingMode `json:"mode,omitempty"`

	ProxyDomains  []string `json:"proxyDomains"`
	DirectDomains []string `json:"directDomains"`
	BlockDomains  []string `json:"blockDomains"`

	ProxyGeosite  []string `json:"proxyGeosite,omitempty"`
	DirectGeosite []string `json:"directGeosite,omitempty"`
	BlockGeosite  []string `json:"blockGeosite,omitempty"`

	ProxyGeoIP  []string `json:"proxyGeoip,omitempty"`
	DirectGeoIP []string `json:"directGeoip,omitempty"`
	BlockGeoIP  []string `json:"blockGeoip,omitempty"`

	// Final is not read by any core. The extension's editor stores "proxy" here
	// for every profile it builds, while the traffic no rule matched has always
	// gone direct; it is carried so that a backup comes back as it was.
	Final string `json:"final,omitempty"`
	// Unmatched is where the traffic no rule matched goes: proxy | direct.
	// Absent means direct.
	Unmatched string    `json:"unmatched,omitempty"`
	RuleOrder RuleOrder `json:"ruleOrder,omitempty"`
	// GeoData names the profile's own geo databases. The extension's helper
	// fetches them; here they are only carried.
	GeoData *GeoData `json:"geoData,omitempty"`
}

// GeoData is where a profile's own geosite.dat and geoip.dat are published.
type GeoData struct {
	GeositeURL string `json:"geositeUrl,omitempty"`
	GeoipURL   string `json:"geoipUrl,omitempty"`
}

// Rest is where the traffic no rule matched goes: "proxy" or "direct".
func (r *Routing) Rest() string {
	if r != nil && r.Unmatched == "proxy" {
		return "proxy"
	}
	return "direct"
}

// NewRouting is an empty rule set with the three mandatory buckets present, so
// it encodes the way the extension's does.
func NewRouting() *Routing {
	return &Routing{ProxyDomains: []string{}, DirectDomains: []string{}, BlockDomains: []string{}}
}

// IsEmpty reports whether the rule set says nothing at all.
func (r *Routing) IsEmpty() bool {
	return r == nil || (len(r.ProxyDomains)+len(r.DirectDomains)+len(r.BlockDomains)+
		len(r.ProxyGeosite)+len(r.DirectGeosite)+len(r.BlockGeosite)+
		len(r.ProxyGeoIP)+len(r.DirectGeoIP)+len(r.BlockGeoIP) == 0 &&
		r.Mode == "" && r.Final == "" && r.Unmatched == "" && r.RuleOrder == "")
}

// direction is which of the three buckets a rule feeds.
type direction int

const (
	toProxy direction = iota
	toDirect
	toBlock
)

// buckets is a Routing under construction: sets so a rule repeated by a panel
// lands once, with insertion order kept so the output is deterministic.
type buckets struct {
	domains, geosite, geoip [3]*orderedSet
}

func newBuckets() *buckets {
	b := &buckets{}
	for i := range 3 {
		b.domains[i], b.geosite[i], b.geoip[i] = newOrderedSet(), newOrderedSet(), newOrderedSet()
	}
	return b
}

func (b *buckets) routing() *Routing {
	r := NewRouting()
	r.ProxyDomains, r.DirectDomains, r.BlockDomains = b.domains[toProxy].items(), b.domains[toDirect].items(), b.domains[toBlock].items()
	r.ProxyGeosite, r.DirectGeosite, r.BlockGeosite = b.geosite[toProxy].optional(), b.geosite[toDirect].optional(), b.geosite[toBlock].optional()
	r.ProxyGeoIP, r.DirectGeoIP, r.BlockGeoIP = b.geoip[toProxy].optional(), b.geoip[toDirect].optional(), b.geoip[toBlock].optional()
	return r
}

type orderedSet struct {
	seen map[string]bool
	list []string
}

func newOrderedSet() *orderedSet { return &orderedSet{seen: map[string]bool{}, list: []string{}} }

func (s *orderedSet) add(v string) {
	if s.seen[v] {
		return
	}
	s.seen[v] = true
	s.list = append(s.list, v)
}

// items is the list, never nil: the three domain buckets are mandatory in the
// exchange format.
func (s *orderedSet) items() []string { return s.list }

// optional is the list, or nil when empty, for the buckets the format omits.
func (s *orderedSet) optional() []string {
	if len(s.list) == 0 {
		return nil
	}
	return s.list
}
