package proxyenv

import (
	"errors"
	"strings"
	"testing"
)

var mixed = Endpoints{HTTP: "127.0.0.1:1080", SOCKS: "127.0.0.1:1080"}

func TestVars(t *testing.T) {
	vars, err := Vars(mixed, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range vars {
		got[v.Name] = v.Value
	}
	if got["http_proxy"] != "http://127.0.0.1:1080" || got["https_proxy"] != "http://127.0.0.1:1080" || got["all_proxy"] != "socks5h://127.0.0.1:1080" || got["no_proxy"] != "localhost,127.0.0.1,::1" {
		t.Errorf("lowercase: %v", got)
	}
	// HTTPS, ALL and NO in upper case too; HTTP_PROXY deliberately not.
	if got["HTTPS_PROXY"] != got["https_proxy"] || got["ALL_PROXY"] != got["all_proxy"] || got["NO_PROXY"] != got["no_proxy"] {
		t.Errorf("uppercase: %v", got)
	}
	if _, has := got["HTTP_PROXY"]; has {
		t.Error("HTTP_PROXY was set")
	}
	if len(vars) != 7 {
		t.Errorf("%d vars", len(vars))
	}
	// Windows: one entry per name.
	win, _ := Vars(mixed, "windows")
	if len(win) != 4 {
		t.Errorf("windows: %v", win)
	}
	// Only a socks listener: no http variables; only http: no all_proxy.
	socks, _ := Vars(Endpoints{SOCKS: "127.0.0.1:1"}, "linux")
	if len(socks) != 4 || socks[0].Name != "all_proxy" {
		t.Errorf("socks only: %v", socks)
	}
	http, _ := Vars(Endpoints{HTTP: "127.0.0.1:2"}, "linux")
	for _, v := range http {
		if strings.EqualFold(v.Name, "all_proxy") {
			t.Errorf("http only set %v", v)
		}
	}
	if _, err := Vars(Endpoints{}, "linux"); !errors.Is(err, ErrNoEndpoints) {
		t.Errorf("empty: %v", err)
	}
}

func TestStripAndApply(t *testing.T) {
	environ := []string{"PATH=/bin", "HTTP_PROXY=http://old:1", "https_proxy=http://old:2", "No_Proxy=*", "ALL_PROXY=socks://old", "HOME=/h", "NOT_A_PROXY=1"}
	stripped := Strip(environ)
	if strings.Join(stripped, " ") != "PATH=/bin HOME=/h NOT_A_PROXY=1" {
		t.Errorf("strip = %v", stripped)
	}
	applied, err := Apply(environ, mixed, "linux")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(applied, "\n")
	if strings.Contains(joined, "old") || !strings.Contains(joined, "http_proxy=http://127.0.0.1:1080") || !strings.Contains(joined, "NO_PROXY=localhost,127.0.0.1,::1") {
		t.Errorf("applied:\n%s", joined)
	}
	// The inherited NO_PROXY=* is gone, not merged.
	if strings.Contains(joined, "*") {
		t.Error("an inherited bypass survived")
	}
	if _, err := Apply(environ, Endpoints{}, "linux"); err == nil {
		t.Error("apply without endpoints succeeded")
	}
	if got := Environ(environ, Endpoints{}, "linux"); strings.Join(got, " ") != "PATH=/bin HOME=/h NOT_A_PROXY=1" {
		t.Errorf("Environ without endpoints = %v", got)
	}
	if got := Environ(environ, mixed, "linux"); len(got) != 10 {
		t.Errorf("Environ with endpoints = %v", got)
	}
}

func TestScript(t *testing.T) {
	sh, err := Script("sh", mixed, false, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sh, "unset HTTP_PROXY http_proxy HTTPS_PROXY https_proxy ALL_PROXY all_proxy NO_PROXY no_proxy\n") || !strings.Contains(sh, "export http_proxy='http://127.0.0.1:1080'\n") || !strings.Contains(sh, "export NO_PROXY='localhost,127.0.0.1,::1'\n") {
		t.Errorf("sh:\n%s", sh)
	}
	def, _ := Script("", mixed, false, "linux")
	if def != sh {
		t.Error("the default shell is sh")
	}
	unset, _ := Script("sh", Endpoints{}, true, "linux")
	if !strings.HasPrefix(unset, "unset ") || strings.Contains(unset, "export") {
		t.Errorf("unset:\n%s", unset)
	}
	fish, _ := Script("fish", mixed, false, "linux")
	if !strings.Contains(fish, "set -e HTTP_PROXY\n") || !strings.Contains(fish, "set -gx all_proxy 'socks5h://127.0.0.1:1080'\n") {
		t.Errorf("fish:\n%s", fish)
	}
	ps, _ := Script("powershell", mixed, false, "windows")
	if !strings.Contains(ps, "Remove-Item Env:HTTP_PROXY -ErrorAction SilentlyContinue\n") || !strings.Contains(ps, "$env:http_proxy = 'http://127.0.0.1:1080'\n") || strings.Contains(ps, "HTTPS_PROXY =") {
		t.Errorf("powershell:\n%s", ps)
	}
	if _, err := Script("zsh", mixed, false, "linux"); err == nil || !strings.Contains(err.Error(), "sh, fish, powershell") {
		t.Errorf("unknown shell: %v", err)
	}
	if _, err := Script("sh", Endpoints{}, false, "linux"); !errors.Is(err, ErrNoEndpoints) {
		t.Errorf("no endpoints: %v", err)
	}
	// Quoting: a value with a quote cannot break out.
	if shQuote("a'b") != `'a'\''b'` || psQuote("a'b") != "'a''b'" {
		t.Errorf("quoting: %q %q", shQuote("a'b"), psQuote("a'b"))
	}
}

func TestCmdScript(t *testing.T) {
	const removals = "set HTTP_PROXY=\nset HTTPS_PROXY=\nset ALL_PROXY=\nset NO_PROXY=\n"
	const assignments = "set http_proxy=http://127.0.0.1:1080\nset https_proxy=http://127.0.0.1:1080\nset all_proxy=socks5h://127.0.0.1:1080\nset no_proxy=localhost,127.0.0.1,::1\n"
	got, err := Script("cmd", mixed, false, "windows")
	if err != nil || got != removals+assignments {
		t.Fatalf("cmd script = %q, %v", got, err)
	}
	got, err = Script("cmd", Endpoints{}, true, "windows")
	if err != nil || got != removals {
		t.Fatalf("cmd unset script = %q, %v", got, err)
	}
}
