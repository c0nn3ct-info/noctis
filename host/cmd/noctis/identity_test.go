package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIdentityShowEmpty(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "identity")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "No device id") {
		t.Errorf("show empty: %q", out)
	}
}

func TestIdentityGenerateThenShow(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "identity", "generate")
	if code != exitOK {
		t.Fatalf("generate exit %d", code)
	}
	if !strings.Contains(out, "generated") {
		t.Errorf("generate: %q", out)
	}
	show, _, _ := exec(t, "identity", "show")
	if !strings.Contains(show, "generated") {
		t.Errorf("show after generate: %q", show)
	}
}

func TestIdentityAdopt(t *testing.T) {
	sandbox(t)
	// A valid v4 uuid.
	const id = "d342d11e-d424-4583-b36e-524ab1f0afa4"
	out, _, code := exec(t, "identity", "adopt", id)
	if code != exitOK {
		t.Fatalf("adopt exit %d: %s", code, out)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "adopted") {
		t.Errorf("adopt: %q", out)
	}
}

func TestIdentityJSON(t *testing.T) {
	sandbox(t)
	exec(t, "identity", "generate")
	out, _, code := exec(t, "identity", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if info["source"] != "generated" {
		t.Errorf("json = %v", info)
	}
}

func TestIdentityUsageErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"identity", "wat"},
		{"identity", "adopt"},
		{"identity", "adopt", "not-a-uuid"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

func TestIdentityWriteErrorSurfaces(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	if code := run([]string{"identity"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
}

func TestIdentityWriteErrorPaths(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	cases := [][]string{
		{"identity", "generate"},
		{"identity", "generate", "--json"},
		{"identity", "adopt", "d342d11e-d424-4583-b36e-524ab1f0afa4"},
		{"identity", "adopt", "--json", "d342d11e-d424-4583-b36e-524ab1f0afa4"},
	}
	for _, args := range cases {
		if code := run(args, failWriter{}, &errw); code != exitError {
			t.Errorf("%v: exit %d, want %d", args, code, exitError)
		}
	}
}

func TestIdentityParseErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"identity", "--nope"},
		{"identity", "adopt", "--nope", "x"},
		{"identity", "generate", "extra"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}
