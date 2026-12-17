package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
)

func xrayDelayConfig(behavior string) []byte {
	doc := map[string]any{
		"test_behavior": behavior,
		"test_log":      "Failed to start: tester refused",
		"inbounds":      []any{map[string]any{"tag": "socks-in", "protocol": "socks", "port": 0}},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			map[string]any{"tag": "proxy-out", "protocol": "vless"},
		},
		"routing": map[string]any{"rules": []any{map[string]any{"outboundTag": "direct", "ip": []any{"geoip:private"}}}},
	}
	b, _ := json.Marshal(doc)
	return b
}

func withFakeXray(t *testing.T) {
	t.Helper()
	stashVersionCache(t)
	seedVersion(t, "xray", "26.3.27")
	t.Setenv("XRAY_BIN", fakeCoreBin(t, "26.3.27"))
	t.Setenv("TMPDIR", t.TempDir())
}

func TestDelayViaXray(t *testing.T) {
	withFakeXray(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	sup := newSupervisor(nil)
	sup.setBindPref("none")

	r, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("socks"), URL: target.URL, TimeoutMs: 3000})
	if err != nil || r.MS <= 0 {
		t.Fatalf("ok: %+v %v", r, err)
	}

	// A request the server cannot carry is the server's failure.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := fmt.Sprintf("http://%s/", ln.Addr())
	ln.Close()
	if _, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("socks"), URL: dead, TimeoutMs: 2000}); err == nil || !strings.HasPrefix(err.Error(), "delay: ") {
		t.Fatalf("dead target: %v", err)
	}

	if _, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("exitbeforebind"), URL: target.URL}); err == nil || err.Error() != "delay: xray exited: Failed to start: tester refused" {
		t.Fatalf("exit: %v", err)
	}

	if left, _ := os.ReadDir(filepath.Join(os.TempDir(), "noctis", "delay")); len(left) != 0 {
		t.Fatalf("tester configs left: %v", left)
	}
}

func TestDelayViaXrayNeverReady(t *testing.T) {
	withFakeXray(t)
	prev := delayReadyTimeout
	delayReadyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { delayReadyTimeout = prev })
	sup := newSupervisor(nil)
	sup.setBindPref("none")
	if _, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("nobind")}); err == nil || !strings.Contains(err.Error(), "tester not ready") {
		t.Fatalf("got %v", err)
	}
}

func TestDelayViaXrayRefuses(t *testing.T) {
	withFakeXray(t)
	sup := newSupervisor(nil)
	if _, err := sup.delay(delayArgs{Core: "bogus", Config: xrayDelayConfig("socks")}); err == nil || err.Error() != `delay: core "bogus" not supported` {
		t.Fatalf("bogus core: %v", err)
	}
	if _, err := sup.delay(delayArgs{Core: "xray", Config: []byte("{")}); err == nil || !strings.Contains(err.Error(), "not json") {
		t.Fatalf("bad config: %v", err)
	}
	if _, err := sup.delay(delayArgs{Core: "xray", Config: []byte(`{"inbounds":[{"protocol":"socks"}],"outbounds":[{"tag":"other"}]}`)}); err == nil || !strings.Contains(err.Error(), `no "proxy-out"`) {
		t.Fatalf("no proxy-out: %v", err)
	}
	t.Setenv("XRAY_BIN", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("PATH", t.TempDir())
	if _, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("socks")}); err == nil {
		t.Fatal("want a locate error")
	}
}

func TestXrayTesterConfig(t *testing.T) {
	out, err := xrayTesterConfig(xrayDelayConfig("socks"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.Unmarshal(out, &doc)
	if doc["routing"] != nil {
		t.Fatalf("routing kept: %s", out)
	}
	first := doc["outbounds"].([]any)[0].(map[string]any)
	if first["tag"] != "proxy-out" {
		t.Fatalf("proxy-out is not the default outbound: %s", out)
	}
	if len(doc["outbounds"].([]any)) != 1 {
		t.Fatalf("other outbounds kept: %s", out)
	}
}

// Under mode 3 the xray tester dials through the broker's gateway, as the
// sing-box tester and the running core do.
func TestDelayViaXrayDialsThroughTheGateway(t *testing.T) {
	withFakeXray(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	copied := filepath.Join(t.TempDir(), "tester.json")
	t.Setenv("NOCTIS_FAKE_CONFIG_COPY", copied)
	sup := newSupervisor(nil)
	sup.mu.Lock()
	sup.applied = tunState{mode: tunThrough, gen: 1, gw: testGW}
	sup.mu.Unlock()

	if r, err := sup.delay(delayArgs{Core: "xray", Config: xrayDelayConfig("socks"), URL: target.URL, TimeoutMs: 3000}); err != nil || r.MS <= 0 {
		t.Fatalf("a delay under mode 3: %+v %v", r, err)
	}
	raw, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := string(raw); !strings.Contains(cfg, `"`+compile.GatewayTag+`"`) || !strings.Contains(cfg, fmt.Sprint(testGW.Port)) {
		t.Fatalf("the tester does not dial the gateway:\n%s", cfg)
	}
}
