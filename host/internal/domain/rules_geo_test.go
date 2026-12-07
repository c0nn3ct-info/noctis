package domain

import (
	"reflect"
	"regexp"
	"testing"
)

func TestHasWildcard(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"example.com", false},
		{"*.example.com", true},
		{"ex?mple.com", true},
		{"", false},
	} {
		if got := HasWildcard(c.in); got != c.want {
			t.Errorf("HasWildcard(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestHostGlobSubtreeSource(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"*.example.com", `^(?:.*\.)?.*\.example\.com$`}, // star to .*, dots escaped
		{"ex?mple.com", `^(?:.*\.)?ex.mple\.com$`},       // question to .
		{"a+b(c).com", `^(?:.*\.)?a\+b\(c\)\.com$`},      // metacharacters escaped
	} {
		if got := HostGlobSubtreeSource(c.in); got != c.want {
			t.Errorf("HostGlobSubtreeSource(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A glob entry names a domain, so it covers that domain's subtree, exactly as
// a wildcard-free entry does. This is what issue #28 promised and what the
// bare `^rutor\..*$` did not deliver: `www.rutor.info` fell through to the
// direct catch-all while `rutor.info` went to the proxy.
func TestHostGlobSubtreeSourceMatches(t *testing.T) {
	for _, c := range []struct {
		pattern string
		host    string
		want    bool
	}{
		{"rutor.*", "rutor.info", true},
		{"rutor.*", "www.rutor.info", true},
		{"rutor.*", "a.b.rutor.info", true},
		{"rutor.*", "rutor.co.uk", true},
		{"rutor.*", "myrutor.info", false},
		{"rutor.*", "rutor", false},
		// A pattern that already leads with a star is unchanged: subdomains
		// only, and the apex stays out.
		{"*.rutor.info", "www.rutor.info", true},
		{"*.rutor.info", "rutor.info", false},
	} {
		re := regexp.MustCompile(HostGlobSubtreeSource(c.pattern))
		if got := re.MatchString(c.host); got != c.want {
			t.Errorf("%q vs %q = %v, want %v (source %s)", c.pattern, c.host, got, c.want, HostGlobSubtreeSource(c.pattern))
		}
	}
}

func TestSplitDomainPatterns(t *testing.T) {
	got := SplitDomainPatterns([]string{"example.com", "  ", "*.cdn.net", "", "plain.org"})
	wantPlain := []string{"example.com", "plain.org"}
	wantRegex := []string{`^(?:.*\.)?.*\.cdn\.net$`}
	if !reflect.DeepEqual(got.Plain, wantPlain) {
		t.Errorf("plain = %v, want %v", got.Plain, wantPlain)
	}
	if !reflect.DeepEqual(got.Regex, wantRegex) {
		t.Errorf("regex = %v, want %v", got.Regex, wantRegex)
	}
}

func TestDirections(t *testing.T) {
	if got := RuleOrder("proxy-direct-block").Directions(); !reflect.DeepEqual(got,
		[]Direction{DirectionProxy, DirectionDirect, DirectionBlock}) {
		t.Errorf("named order = %v", got)
	}
	// An unknown or empty order falls back to the default.
	want := []Direction{DirectionDirect, DirectionProxy, DirectionBlock}
	if got := RuleOrder("nonsense").Directions(); !reflect.DeepEqual(got, want) {
		t.Errorf("unknown order = %v, want default %v", got, want)
	}
	if got := RuleOrder("").Directions(); !reflect.DeepEqual(got, want) {
		t.Errorf("empty order = %v, want default %v", got, want)
	}
}

func TestBuckets(t *testing.T) {
	r := &Routing{
		DirectDomains: []string{"d.com"},
		ProxyDomains:  []string{"p.com"},
		BlockDomains:  []string{"b.com"},
		RuleOrder:     "block-proxy-direct",
	}
	got := r.Buckets()
	if len(got) != 3 {
		t.Fatalf("got %d buckets", len(got))
	}
	if got[0].Direction != DirectionBlock || got[1].Direction != DirectionProxy || got[2].Direction != DirectionDirect {
		t.Errorf("bucket order: %v %v %v", got[0].Direction, got[1].Direction, got[2].Direction)
	}
	if got[2].Domains[0] != "d.com" {
		t.Errorf("direct bucket domains = %v", got[2].Domains)
	}
}

func TestIsKnownGeo(t *testing.T) {
	if !IsKnownGeo("geosite", "telegram") {
		t.Error("telegram should be a known geosite")
	}
	if !IsKnownGeo("geoip", "ru") {
		t.Error("ru should be a known geoip")
	}
	if IsKnownGeo("geoip", "telegram") {
		t.Error("telegram is not a geoip country")
	}
	if IsKnownGeo("geosite", "not-a-category") {
		t.Error("unknown category reported known")
	}
}

func TestGeoClean(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"geosite:Telegram", "telegram"},
		{"geosite-CN", "cn"},
		{"geoip:US", "us"},
		{"geoip-RU", "ru"},
		{"  Netflix  ", "netflix"},
		{"1.2.3.0/24", "1.2.3.0/24"}, // a CIDR passes through
	} {
		if got := GeoClean(c.in); got != c.want {
			t.Errorf("GeoClean(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
