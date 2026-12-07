package domain

import "strings"

// The geo catalog: the geosite and geoip categories a config may reference.
//
// sing-box fetches a remote rule-set per category and treats a 404 as fatal at
// startup, so an unpublished name in a profile bricks the whole tunnel. The
// names here are verified to exist in SagerNet's published rule-set repos, and
// the sing-box builders drop anything else with a warning. xray and mihomo read
// geosite.dat/geoip.dat from disk, whose category list is the v2fly one and
// larger; those builders pass names through.
//
// A shared, versioned asset for the TypeScript and Go sides replaces these
// lists later (§3.7); until then this is the same list the extension ships.

// KnownGeosite are the published geosite rule-set names.
var KnownGeosite = []string{
	"cn", "geolocation-cn", "geolocation-!cn", "category-ru", "category-ads", "category-ads-all",
	"category-porn", "private", "apple", "microsoft", "google", "google-play", "youtube", "github",
	"gitlab", "twitter", "facebook", "instagram", "tiktok", "telegram", "whatsapp", "discord",
	"netflix", "spotify", "steam", "epicgames", "riot", "escapefromtarkov", "twitch", "pinterest",
	"faceit", "cloudflare", "amazon", "reddit", "4chan",
}

// KnownGeoIP are the published geoip rule-set names. sing-geoip is
// country-based: brand and role pseudo-codes are not published and would 404.
var KnownGeoIP = []string{"cn", "us", "jp", "hk", "sg", "ru", "de", "gb", "fr", "tw", "kr"}

var (
	knownGeosite = toSet(KnownGeosite)
	knownGeoIP   = toSet(KnownGeoIP)
)

func toSet(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// IsKnownGeo reports whether a bare category name is published. kind is
// "geosite" or "geoip".
func IsKnownGeo(kind, name string) bool {
	if kind == "geoip" {
		return knownGeoIP[name]
	}
	return knownGeosite[name]
}

// GeoClean strips the `geosite:` / `geosite-` / `geoip:` / `geoip-` prefix a
// rule may carry and lowercases the rest; a CIDR passes through unchanged.
func GeoClean(code string) string {
	c := strings.TrimSpace(code)
	for _, p := range []string{"geosite:", "geosite-", "geoip:", "geoip-"} {
		if len(c) >= len(p) && strings.EqualFold(c[:len(p)], p) {
			c = c[len(p):]
			break
		}
	}
	return strings.ToLower(strings.TrimSpace(c))
}
