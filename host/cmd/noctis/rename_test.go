package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenameCLI(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	out, _, code := exec(t, "rename", "NYC", "New York")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !strings.Contains(out, "New York") {
		t.Errorf("rename: %q", out)
	}
	ls, _, _ := exec(t, "ls")
	if !strings.Contains(ls, "New York") || strings.Contains(ls, "NYC") {
		t.Errorf("ls: %q", ls)
	}
}

func TestRenameJSON(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	out, _, code := exec(t, "rename", "--json", "NYC", "NY")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if s["name"] != "NY" {
		t.Errorf("json = %v", s)
	}
}

func TestRenameUsageErrors(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	cases := []struct {
		args []string
		code int
	}{
		{[]string{"rename"}, exitUsage},
		{[]string{"rename", "NYC"}, exitUsage},
		{[]string{"rename", "NYC", ""}, exitUsage},
		{[]string{"rename", "NYC", "A", "B"}, exitUsage},
		{[]string{"rename", "ghost", "X"}, exitError},
	}
	for _, c := range cases {
		if _, _, code := exec(t, c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d", c.args, code, c.code)
		}
	}
}

func TestRenameWriteError(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	var errw strings.Builder
	if code := run([]string{"rename", "NYC", "X"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text: exit %d", code)
	}
	if code := run([]string{"rename", "--json", "NYC", "X"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json: exit %d", code)
	}
}
