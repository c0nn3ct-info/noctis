package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestConfigEffectiveTable(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "config")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	// Every registered setting is a row.
	for _, name := range []string{"preferredCore", "theme", "socksPort", "defaultMode"} {
		if !strings.Contains(out, name) {
			t.Errorf("effective is missing %q:\n%s", name, out)
		}
	}
	if strings.Contains(out, "[cmd.") || strings.Contains(out, "[config.") {
		t.Errorf("unresolved catalog key:\n%s", out)
	}
	// `effective` names the same view explicitly.
	out2, _, _ := exec(t, "config", "effective")
	if out2 != out {
		t.Errorf("effective differs from bare config")
	}
}

func TestConfigSetThenGet(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "config", "set", "theme", "light")
	if code != exitOK {
		t.Fatalf("set exit %d: %s", code, out)
	}
	if !strings.Contains(out, "theme") || !strings.Contains(out, "light") {
		t.Errorf("set output: %q", out)
	}
	got, _, code := exec(t, "config", "get", "theme")
	if code != exitOK {
		t.Fatalf("get exit %d", code)
	}
	if strings.TrimSpace(got) != "light" {
		t.Errorf("get = %q, want light", got)
	}
}

func TestConfigGetJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "config", "get", "--json", "speedUnit")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if m["name"] != "speedUnit" || m["value"] == "" {
		t.Errorf("json = %v", m)
	}
}

func TestConfigEffectiveJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "config", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if len(entries) == 0 {
		t.Errorf("no entries")
	}
}

func TestConfigSetJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "config", "set", "--json", "mouse", "false")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if m["value"] != "false" {
		t.Errorf("json = %v", m)
	}
}

func TestConfigUsageErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"config", "wat"},
		{"config", "get"},
		{"config", "get", "a", "b"},
		{"config", "set", "onlyone"},
		{"config", "get", "nosuchsetting"},
		{"config", "set", "theme", "chartreuse"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

func TestConfigWriteErrorSurfaces(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	if code := run([]string{"config", "get", "theme"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
}

func TestConfigWriteErrorPaths(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	// Each rendering path, text and json, against a dead stdout.
	cases := [][]string{
		{"config"},
		{"config", "--json"},
		{"config", "set", "theme", "light"},
		{"config", "set", "--json", "theme", "light"},
		{"config", "get", "--json", "theme"},
	}
	for _, args := range cases {
		if code := run(args, failWriter{}, &errw); code != exitError {
			t.Errorf("%v: exit %d, want %d", args, code, exitError)
		}
	}
}

func TestConfigParseErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"config", "--nope"},
		{"config", "get", "--nope", "theme"},
		{"config", "set", "--nope", "theme", "light"},
		{"config", "effective", "extra"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}
