package main

import (
	"encoding/json"
	"strings"
	"testing"

	"noctis/internal/app"
)

func TestProfilesListEmpty(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "profiles")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "No routing profiles") {
		t.Errorf("empty: %q", out)
	}
}

func TestProfilesCreateListSelectShow(t *testing.T) {
	sandbox(t)
	if _, _, code := exec(t, "profiles", "create", "Work"); code != exitOK {
		t.Fatalf("create exit %d", code)
	}
	// List shows it, not yet active.
	out, _, _ := exec(t, "profiles", "list")
	if !strings.Contains(out, "Work") || strings.Contains(out, "* ") {
		t.Errorf("list before select: %q", out)
	}
	// Select marks it active.
	if _, _, code := exec(t, "profiles", "select", "Work"); code != exitOK {
		t.Fatalf("select exit %d", code)
	}
	out, _, _ = exec(t, "profiles", "list")
	if !strings.Contains(out, "* ") {
		t.Errorf("no active marker: %q", out)
	}
	// Show renders detail and the active marker.
	show, _, code := exec(t, "profiles", "show", "Work")
	if code != exitOK {
		t.Fatalf("show exit %d", code)
	}
	if !strings.Contains(show, "Work") || !strings.Contains(show, "active") || !strings.Contains(show, "no rules") {
		t.Errorf("show: %q", show)
	}
}

func TestProfilesSelectNone(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "P")
	exec(t, "profiles", "select", "P")
	out, _, code := exec(t, "profiles", "select", "none")
	if code != exitOK {
		t.Fatalf("select none exit %d", code)
	}
	if !strings.Contains(out, "no active profile") {
		t.Errorf("clear: %q", out)
	}
}

func TestProfilesFork(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Base")
	out, _, code := exec(t, "profiles", "fork", "Base")
	if code != exitOK {
		t.Fatalf("fork exit %d: %s", code, out)
	}
	if !strings.Contains(out, "Base copy") {
		t.Errorf("fork: %q", out)
	}
	// Fork with an explicit name.
	out, _, _ = exec(t, "profiles", "fork", "--name", "Mine", "Base")
	if !strings.Contains(out, "Mine") {
		t.Errorf("named fork: %q", out)
	}
}

func TestProfilesRemove(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Gone")
	out, _, code := exec(t, "profiles", "remove", "Gone")
	if code != exitOK {
		t.Fatalf("remove exit %d", code)
	}
	if !strings.Contains(out, "removed") {
		t.Errorf("remove: %q", out)
	}
	list, _, _ := exec(t, "profiles", "list")
	if strings.Contains(list, "Gone") {
		t.Errorf("still listed: %q", list)
	}
}

func TestProfilesJSON(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "J")
	out, _, code := exec(t, "profiles", "list", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if len(list) != 1 || list[0]["name"] != "J" {
		t.Errorf("json = %v", list)
	}
	show, _, _ := exec(t, "profiles", "show", "--json", "J")
	var d map[string]any
	if err := json.Unmarshal([]byte(show), &d); err != nil {
		t.Fatalf("show json: %v", err)
	}
}

func TestProfilesUsageErrors(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Dup")
	cases := []struct {
		args []string
		code int
	}{
		{[]string{"profiles", "wat"}, exitUsage},
		{[]string{"profiles", "show"}, exitUsage},
		{[]string{"profiles", "select"}, exitUsage},
		{[]string{"profiles", "create"}, exitUsage},
		{[]string{"profiles", "create", "Dup"}, exitUsage}, // duplicate name
		{[]string{"profiles", "create", "  "}, exitUsage},  // empty name
		{[]string{"profiles", "fork"}, exitUsage},
		{[]string{"profiles", "remove"}, exitUsage},
		{[]string{"profiles", "show", "ghost"}, exitError},   // no match -> exit 1
		{[]string{"profiles", "select", "ghost"}, exitError}, // no match -> exit 1
	}
	for _, c := range cases {
		if _, _, code := exec(t, c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d", c.args, code, c.code)
		}
	}
}

func TestProfilesWriteErrorPaths(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "W")
	var errw strings.Builder
	cases := [][]string{
		{"profiles", "list"},
		{"profiles", "list", "--json"},
		{"profiles", "show", "W"},
		{"profiles", "show", "--json", "W"},
		{"profiles", "select", "W"},
		{"profiles", "select", "none"},
		{"profiles", "create", "X"},
		{"profiles", "fork", "W"},
		{"profiles", "remove", "W"},
	}
	for _, args := range cases {
		if code := run(args, failWriter{}, &errw); code != exitError {
			t.Errorf("%v: exit %d, want %d", args, code, exitError)
		}
	}
}

func TestProfilesParseErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"profiles", "--nope"},
		{"profiles", "show", "--nope", "x"},
		{"profiles", "list", "extra"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

func TestWriteProfileDetailFull(t *testing.T) {
	d := app.ProfileDetail{
		ProfileSummary: app.ProfileSummary{
			ID: "abcdef123456", Name: "Full", Source: "user", Active: true,
			Final: "proxy", ForkedFrom: "src1234567", Subscription: "Home",
		},
		Mode: "rules", RuleOrder: "proxy-direct-block",
		ProxyDomains:  []string{"a.example", "b.example"},
		DirectDomains: []string{"c.example"},
		BlockDomains:  []string{"ads.example"},
		ProxyGeosite:  []string{"google"},
		DirectGeosite: []string{"cn"},
		BlockGeosite:  []string{"category-ads"},
		ProxyGeoIP:    []string{"telegram"},
		DirectGeoIP:   []string{"private"},
		BlockGeoIP:    []string{"malware"},
	}
	var buf strings.Builder
	e := &env{out: &buf, cat: catalogForTest()}
	if err := writeProfileDetail(e, d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"Full", "active", "forked from", "Home", "proxy domains", "direct geoip", "block geoip", "unmatched", "rule order"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// A dead writer surfaces from the render loop.
	e2 := &env{out: failWriter{}, cat: catalogForTest()}
	if err := writeProfileDetail(e2, d); err == nil {
		t.Error("write error not surfaced")
	}
}
