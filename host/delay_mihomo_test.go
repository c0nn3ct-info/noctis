package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"noctis/internal/compile"
)

func mihomoDelayYAML(behavior string) []byte {
	doc := map[string]any{
		"log-level": "info",
		"mode":      "rule",
		"listeners": []any{map[string]any{"name": "mixed-in", "type": "mixed", "listen": "127.0.0.1", "port": 0}},
		"proxies": []any{
			map[string]any{"name": "other", "type": "socks5", "server": "127.0.0.1", "port": 1080},
			map[string]any{"name": "proxy-out", "type": "socks5", "server": "127.0.0.1", "port": 1081, "test_delay": behavior},
		},
		"rules": []any{"MATCH,proxy-out"},
	}
	b, _ := yaml.Marshal(doc)
	return b
}

func mihomoDelayArgs(behavior string) delayArgs {
	raw, _ := json.Marshal(string(mihomoDelayYAML(behavior)))
	return delayArgs{Core: "mihomo", Config: raw}
}

func withFakeMihomo(t *testing.T) {
	t.Helper()
	stashVersionCache(t)
	seedVersion(t, "mihomo", "1.19.27")
	t.Setenv("MIHOMO_BIN", fakeCoreBin(t, "1.19.27"))
	t.Setenv("TMPDIR", t.TempDir())
}

func TestMihomoTesterConfig(t *testing.T) {
	out, err := mihomoTesterConfig(mihomoDelayYAML(""), "127.0.0.1:34567", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("tester config not yaml: %v\n%s", err, out)
	}
	if doc["external-controller"] != "127.0.0.1:34567" || doc["secret"] != "s3cret" {
		t.Fatalf("api: %v", doc)
	}
	if doc["mode"] != "global" {
		t.Fatalf("mode = %v", doc["mode"])
	}
	proxies, _ := doc["proxies"].([]any)
	if len(proxies) != 1 {
		t.Fatalf("proxies = %v", proxies)
	}
	if name := proxies[0].(map[string]any)["name"]; name != delayTag {
		t.Fatalf("proxy = %v", proxies[0])
	}
	if _, ok := doc["listeners"]; ok {
		t.Fatalf("listeners kept: %s", out)
	}
	if _, ok := doc["rules"]; ok {
		t.Fatalf("rules kept: %s", out)
	}
}

func TestMihomoTesterConfigRefuses(t *testing.T) {
	if _, err := mihomoTesterConfig([]byte("{"), "a:1", "s"); err == nil || !strings.Contains(err.Error(), "not yaml") {
		t.Fatalf("bad yaml: %v", err)
	}
	if _, err := mihomoTesterConfig([]byte("proxies:\n  - name: other\n    type: socks5\n"), "a:1", "s"); err == nil || !strings.Contains(err.Error(), `no "proxy-out"`) {
		t.Fatalf("no proxy-out: %v", err)
	}
}

func TestDelayViaMihomo(t *testing.T) {
	withFakeMihomo(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	sup := newSupervisor(nil)
	sup.setBindPref("none")

	args := mihomoDelayArgs("")
	args.URL = target.URL
	args.TimeoutMs = 3000
	r, err := sup.delay(args)
	if err != nil || r.MS != 42 {
		t.Fatalf("ok: %+v %v", r, err)
	}

	cases := map[string]string{
		"timeout": "delay: timeout",
		"refused": "delay: an error occurred in the delay test: connection refused by peer",
		"garbage": "delay: HTTP 200",
		"zero":    "delay: HTTP 200",
		"exit":    "delay: mihomo exited: start service: tester refused",
	}
	for behavior, want := range cases {
		a := mihomoDelayArgs(behavior)
		a.URL = target.URL
		a.TimeoutMs = 1000
		if _, err := sup.delay(a); err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %q", behavior, err, want)
		}
	}

	if left, _ := os.ReadDir(filepath.Join(os.TempDir(), "noctis", "delay")); len(left) != 0 {
		t.Fatalf("tester files left: %v", left)
	}
}

func TestDelayViaMihomoNeverReady(t *testing.T) {
	withFakeMihomo(t)
	prev := delayReadyTimeout
	delayReadyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { delayReadyTimeout = prev })
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	if _, err := sup.delay(mihomoDelayArgs("noapi")); err == nil || !strings.Contains(err.Error(), "tester API not ready") {
		t.Fatalf("got %v", err)
	}
}

func TestDelayViaMihomoProxyNeverLoaded(t *testing.T) {
	withFakeMihomo(t)
	prev := delayReadyTimeout
	// Long enough for the fake's API to come up on a busy machine: the test is
	// about what follows that.
	delayReadyTimeout = 2 * time.Second
	t.Cleanup(func() { delayReadyTimeout = prev })
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	if _, err := sup.delay(mihomoDelayArgs("noproxy")); err == nil || !strings.Contains(err.Error(), `tester not ready: proxy "proxy-out" did not load`) {
		t.Fatalf("got %v", err)
	}
}

func TestDelayViaMihomoRefuses(t *testing.T) {
	withFakeMihomo(t)
	sup := newSupervisor(nil)
	if _, err := sup.delay(delayArgs{Core: "mihomo", Config: []byte(`{"proxies":[]}`)}); err == nil || !strings.Contains(err.Error(), "must be sent as a JSON string") {
		t.Fatalf("not a json string: %v", err)
	}
	badYAML, _ := json.Marshal("\t:")
	if _, err := sup.delay(delayArgs{Core: "mihomo", Config: badYAML}); err == nil || !strings.Contains(err.Error(), "not yaml") {
		t.Fatalf("bad yaml: %v", err)
	}
	noProxy, _ := json.Marshal("proxies:\n  - name: other\n    type: socks5\n")
	if _, err := sup.delay(delayArgs{Core: "mihomo", Config: noProxy}); err == nil || !strings.Contains(err.Error(), `no "proxy-out"`) {
		t.Fatalf("no proxy-out: %v", err)
	}
	t.Setenv("MIHOMO_BIN", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("PATH", t.TempDir())
	if _, err := sup.delay(mihomoDelayArgs("")); err == nil {
		t.Fatal("want a locate error")
	}
}

func TestDelayViaMihomoSpawnFailure(t *testing.T) {
	withFakeMihomo(t)
	notExec := filepath.Join(t.TempDir(), "mihomo")
	_ = os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o644)
	t.Setenv("MIHOMO_BIN", notExec)
	if _, err := newSupervisor(nil).delay(mihomoDelayArgs("")); err == nil || !strings.Contains(err.Error(), "spawn mihomo") {
		t.Fatalf("got %v", err)
	}
}

// Under mode 3 the mihomo tester dials through the broker's gateway, as the
// sing-box and xray testers do.
func TestDelayViaMihomoDialsThroughTheGateway(t *testing.T) {
	withFakeMihomo(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	copied := filepath.Join(t.TempDir(), "tester.yaml")
	t.Setenv("NOCTIS_FAKE_CONFIG_COPY", copied)
	sup := newSupervisor(nil)
	sup.mu.Lock()
	sup.applied = tunState{mode: tunThrough, gen: 1, gw: testGW}
	sup.mu.Unlock()

	args := mihomoDelayArgs("")
	args.URL = target.URL
	args.TimeoutMs = 3000
	if r, err := sup.delay(args); err != nil || r.MS != 42 {
		t.Fatalf("a delay under mode 3: %+v %v", r, err)
	}
	raw, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := string(raw); !strings.Contains(cfg, compile.GatewayTag) || !strings.Contains(cfg, fmt.Sprint(testGW.Port)) {
		t.Fatalf("the tester does not dial the gateway:\n%s", cfg)
	}
}

func TestHelloAdvertisesDelayMihomo(t *testing.T) {
	a := dispatch(msgFor(t, `{"id":"1","type":"hello"}`), newSupervisor(nil), log.New(io.Discard, "", 0))
	data := a.Data.(map[string]any)
	feats, _ := data["features"].([]string)
	found := false
	for _, f := range feats {
		if f == "delay-mihomo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("features = %#v", feats)
	}
}

// A tester that dies while loading its proxy says so, with its own last line,
// instead of waiting out the ready timeout.
func TestDelayViaMihomoExitsWhileLoading(t *testing.T) {
	withFakeMihomo(t)
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	_, err := sup.delay(mihomoDelayArgs("dieinload"))
	if err == nil || err.Error() != "delay: mihomo exited: load proxy: tester refused" {
		t.Fatalf("got %v", err)
	}
}

// A delay request that is cut off is the tester's failure, reported as such.
func TestDelayViaMihomoRequestCutOff(t *testing.T) {
	withFakeMihomo(t)
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	args := mihomoDelayArgs("hangup")
	args.TimeoutMs = 1000
	if _, err := sup.delay(args); err == nil || !strings.HasPrefix(err.Error(), "delay: ") {
		t.Fatalf("got %v", err)
	}
}

// With no URL named the standard connectivity check is asked for.
func TestDelayViaMihomoDefaultURL(t *testing.T) {
	withFakeMihomo(t)
	copied := filepath.Join(t.TempDir(), "query")
	t.Setenv("NOCTIS_FAKE_QUERY_COPY", copied)
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	if r, err := sup.delay(mihomoDelayArgs("")); err != nil || r.MS != 42 {
		t.Fatalf("delay: %+v %v", r, err)
	}
	q, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	vals, err := url.ParseQuery(string(q))
	if err != nil || vals.Get("url") != delayDefaultURL {
		t.Fatalf("query %q: %v", q, err)
	}
}
