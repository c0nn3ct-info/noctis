package backup

import (
	"testing"
	"time"

	"noctis/internal/domain"
)

func TestExportProfileRoundTrips(t *testing.T) {
	r := domain.Routing{
		ProxyGeosite: []string{"google"},
		DirectGeoIP:  []string{"private"},
		ProxyDomains: []string{"a.example"},
		Final:        "proxy",
		RuleOrder:    domain.ParseRuleOrder("proxy-direct-block"),
	}
	data := ExportProfile("Work", r)
	parsed, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed.Profile == nil {
		t.Fatal("not parsed as a profile file")
	}
	if parsed.Profile.Name != "Work" {
		t.Errorf("name = %q", parsed.Profile.Name)
	}
	got := parsed.Profile.Routing
	if len(got.ProxyGeosite) != 1 || len(got.DirectGeoIP) != 1 || len(got.ProxyDomains) != 1 ||
		got.Final != "proxy" || got.RuleOrder != "proxy-direct-block" {
		t.Errorf("routing = %+v", got)
	}
}

func TestProfileFileName(t *testing.T) {
	at := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"Work":              "noctis-profile-work-2026-09-01.json",
		"My Work!! Profile": "noctis-profile-my-work-profile-2026-09-01.json",
		"  spaced  ":        "noctis-profile-spaced-2026-09-01.json",
		"":                  "noctis-profile-2026-09-01.json",
		"!!!":               "noctis-profile-2026-09-01.json",
		"CAPS and 123":      "noctis-profile-caps-and-123-2026-09-01.json",
	}
	for name, want := range cases {
		if got := ProfileFileName(name, at); got != want {
			t.Errorf("ProfileFileName(%q) = %q, want %q", name, got, want)
		}
	}
}
