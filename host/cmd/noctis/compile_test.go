package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompileCommand(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	out, errw, code := exec(t, "compile", "Frankfurt")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	// The config alone on stdout; what it is on stderr.
	if !strings.HasPrefix(out, "{") || strings.Contains(out, "hunter2") || !strings.Contains(out, "‹redacted›") {
		t.Errorf("stdout:\n%s", out)
	}
	for _, want := range []string{"Frankfurt · sing-box (sing-box)", "mixed-in mixed://127.0.0.1:1080", "credentials are placeholders"} {
		if !strings.Contains(errw, want) {
			t.Errorf("stderr is missing %q:\n%s", want, errw)
		}
	}
	out, errw, code = exec(t, "compile", "--include-secrets", "--core", "xray", "--mode", "direct", "--port", "2000", "--bind", "en0", "Frankfurt")
	if code != exitOK || !strings.Contains(out, "hunter2") || !strings.Contains(out, `"interface": "en0"`) {
		t.Errorf("xray: exit %d\n%s", code, out)
	}
	if !strings.Contains(errw, "socks-in socks://127.0.0.1:2000") || !strings.Contains(errw, "http-in http://127.0.0.1:2001") || strings.Contains(errw, "placeholders") {
		t.Errorf("xray stderr:\n%s", errw)
	}
	out, errw, code = exec(t, "compile", "--legacy", "--http-port", "5", "Frankfurt")
	if code != exitOK || !strings.Contains(errw, "(sing-box-legacy)") || !strings.Contains(out, `"type": "block"`) {
		t.Errorf("legacy: exit %d\n%s\n%s", code, errw, out)
	}
	out, _, code = exec(t, "compile", "--json", "--core", "mihomo", "Frankfurt")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Core, Variant, Format, Digest, Config string
		Redacted                              bool
		Endpoints                             []struct{ Tag string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Core != "mihomo" || got.Format != "yaml" || !got.Redacted || len(got.Digest) != 64 || !strings.Contains(got.Config, "type: trojan") {
		t.Errorf("json: %+v (%v)", got, err)
	}
}

func TestCompileWarningsAndProfile(t *testing.T) {
	sandbox(t)
	exec(t, "add", "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=grpc&serviceName=svc&mode=multi&security=tls#GRPC")
	_, errw, code := exec(t, "compile", "GRPC")
	if code != exitOK || !strings.Contains(errw, `note: grpc mode "multi"`) {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	p := newPanel(t, trojanLink)
	p.hdr.Set("Routing", "happ://routing/onadd/"+b64Test(`{"GlobalProxy":"false","DirectSites":["lan.example"]}`))
	if _, _, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatal("add failed")
	}
	out, errw, code := exec(t, "compile", "--profile", "Work", "Frankfurt")
	if code != exitOK || !strings.Contains(errw, "routing profile: Work") || !strings.Contains(errw, "mode rules") || !strings.Contains(out, "lan.example") {
		t.Errorf("profile: exit %d\n%s\n%s", code, errw, out)
	}
}

func TestCompileUsageAndFailures(t *testing.T) {
	sandbox(t)
	for _, args := range [][]string{{"compile"}, {"compile", "a", "b"}, {"compile", "--nope", "x"}, {"compile", "--mode", "weird", "x"}, {"compile", "--core", "weird", "x"}} {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if _, errw, code := exec(t, "compile", "nope"); code != exitError || !strings.Contains(errw, "no server is called") {
		t.Errorf("unknown: exit %d, stderr %q", code, errw)
	}
	exec(t, "add", trojanLink)
	var errw strings.Builder
	if code := run([]string{"compile", "Frankfurt"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text write failure: exit %d", code)
	}
	if code := run([]string{"compile", "--json", "Frankfurt"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
	corruptStore(t)
	if _, e, code := exec(t, "compile", "Frankfurt"); code != exitError || !strings.Contains(e, "corrupt") {
		t.Errorf("corrupt: exit %d, stderr %q", code, e)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "compile", "x"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}
