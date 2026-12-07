package main

import (
	"strings"
	"testing"
)

func TestProfilesEditFlags(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	out, _, code := exec(t, "profiles", "edit",
		"--name", "Working", "--final", "proxy", "--order", "proxy-direct-block",
		"--add-proxy", "google.com", "--add-proxy", "geosite:google",
		"--add-direct", "geoip:private", "--add-block", "ads.example", "Work")
	if code != exitOK {
		t.Fatalf("edit exit %d: %s", code, out)
	}
	if !strings.Contains(out, "Working") || !strings.Contains(out, "google.com") ||
		!strings.Contains(out, "proxy geosite") || !strings.Contains(out, "direct geoip") ||
		!strings.Contains(out, "unmatched") {
		t.Errorf("edit output: %s", out)
	}
	// Removing a rule sticks.
	exec(t, "profiles", "edit", "--rm-proxy", "google.com", "Working")
	show, _, _ := exec(t, "profiles", "show", "Working")
	if strings.Contains(show, "google.com") {
		t.Errorf("rule not removed: %s", show)
	}
}

func TestProfilesEditJSON(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "P")
	out, _, code := exec(t, "profiles", "edit", "--json", "--final", "direct", "P")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "\"final\"") {
		t.Errorf("json: %s", out)
	}
}

func TestProfilesEditUsageErrors(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "P")
	exec(t, "profiles", "create", "Taken")
	cases := []struct {
		args []string
		code int
	}{
		{[]string{"profiles", "edit"}, exitUsage},                          // no ref
		{[]string{"profiles", "edit", "P"}, exitUsage},                     // nothing to change
		{[]string{"profiles", "edit", "--final", "maybe", "P"}, exitUsage}, // bad final
		{[]string{"profiles", "edit", "--order", "nonsense", "P"}, exitUsage},
		{[]string{"profiles", "edit", "--add-proxy", "geosite:", "P"}, exitUsage}, // empty value
		{[]string{"profiles", "edit", "--name", "Taken", "P"}, exitUsage},         // duplicate
		{[]string{"profiles", "edit", "--nope", "P"}, exitUsage},                  // unknown flag
		{[]string{"profiles", "edit", "--final", "proxy", "ghost"}, exitError},    // missing profile
	}
	for _, c := range cases {
		if _, _, code := exec(t, c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d", c.args, code, c.code)
		}
	}
}

func TestProfilesEditWriteError(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "P")
	var errw strings.Builder
	if code := run([]string{"profiles", "edit", "--final", "proxy", "P"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text: exit %d", code)
	}
	exec(t, "profiles", "create", "Q")
	if code := run([]string{"profiles", "edit", "--json", "--final", "proxy", "Q"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json: exit %d", code)
	}
}
