package app

import (
	"errors"
	"testing"
)

func TestEffectiveConfigDefaults(t *testing.T) {
	a := testApp(t)
	entries, err := a.EffectiveConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(SettingNames()) {
		t.Fatalf("got %d entries, want %d", len(entries), len(SettingNames()))
	}
	// Sorted by name, and every entry carries a help line.
	prev := ""
	byName := map[string]ConfigEntry{}
	for _, en := range entries {
		if en.Name <= prev {
			t.Errorf("not sorted at %q after %q", en.Name, prev)
		}
		prev = en.Name
		if en.Help == "" {
			t.Errorf("%s has no help", en.Name)
		}
		byName[en.Name] = en
	}
	// A defaulted store reads back its seeded values, not empty strings.
	if got := byName["theme"].Value; got == "" {
		t.Errorf("theme value empty")
	}
	if got := byName["language"].Value; got != "auto" {
		t.Errorf("language = %q, want auto", got)
	}
}

func TestConfigGetSetRoundTrip(t *testing.T) {
	a := testApp(t)
	cases := []struct{ name, value string }{
		{"preferredCore", "xray"},
		{"speedUnit", "bits"},
		{"showLatency", "false"},
		{"testConnection", "false"},
		{"theme", "light"},
		{"defaultMode", "2"},
		{"tun.ipv6Policy", "block"},
		{"tun.lanPolicy", "bypass"},
		{"socksPort", "1081"},
		{"bindInterface", "en0"},
		{"language", "ru"},
	}
	for _, c := range cases {
		out, err := a.SetConfig(c.name, c.value)
		if err != nil {
			t.Fatalf("set %s=%s: %v", c.name, c.value, err)
		}
		if out != c.value {
			t.Errorf("set %s returned %q, want %q", c.name, out, c.value)
		}
		got, err := a.GetConfig(c.name)
		if err != nil {
			t.Fatalf("get %s: %v", c.name, err)
		}
		if got != c.value {
			t.Errorf("get %s = %q, want %q", c.name, got, c.value)
		}
	}
}

func TestConfigUnknownName(t *testing.T) {
	a := testApp(t)
	if _, err := a.GetConfig("nope"); !errors.Is(err, ErrUnknownSetting) {
		t.Errorf("get: %v", err)
	}
	if _, err := a.SetConfig("nope", "x"); !errors.Is(err, ErrUnknownSetting) {
		t.Errorf("set: %v", err)
	}
}

func TestConfigBadValue(t *testing.T) {
	a := testApp(t)
	bad := []struct{ name, value string }{
		{"preferredCore", "wireguard"},
		{"speedUnit", "furlongs"},
		{"showLatency", "maybe"},
		{"theme", "neon"},
		{"defaultMode", "9"},
		{"socksPort", "70000"},
		{"socksPort", "-1"},
		{"socksPort", "abc"},
		{"color", "sometimes"},
		{"glyphs", "emoji"},
		{"fetchRoute", "smoke"},
	}
	for _, c := range bad {
		if _, err := a.SetConfig(c.name, c.value); !errors.Is(err, ErrBadValue) {
			t.Errorf("set %s=%s: err = %v, want ErrBadValue", c.name, c.value, err)
		}
	}
	// The rejects wrote nothing: the value is still the default.
	if got, _ := a.GetConfig("theme"); got == "neon" {
		t.Errorf("bad value was written")
	}
}

func TestConfigBoolAndAutoRendering(t *testing.T) {
	a := testApp(t)
	// A bool renders as true/false either way.
	if _, err := a.SetConfig("mouse", "1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.GetConfig("mouse"); got != "true" {
		t.Errorf("mouse = %q, want true", got)
	}
	// An empty enum-with-auto reads back as auto.
	if got, _ := a.GetConfig("color"); got != "auto" {
		t.Errorf("color = %q, want auto", got)
	}
	if _, err := a.SetConfig("color", "always"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.GetConfig("color"); got != "always" {
		t.Errorf("color = %q, want always", got)
	}
}

func TestConfigTUNPolicyDefaults(t *testing.T) {
	a := testApp(t)
	// An unset policy reads as its named default, not empty.
	if v, _ := a.GetConfig("tun.ipv6Policy"); v != "proxy" {
		t.Errorf("tun.ipv6Policy default = %q, want proxy", v)
	}
	if v, _ := a.GetConfig("tun.lanPolicy"); v != "respect-rules" {
		t.Errorf("tun.lanPolicy default = %q, want respect-rules", v)
	}
}
