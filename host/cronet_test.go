package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The helper's cronetReady is the CLI's rule (internal/core carries the table);
// this only pins that it delegates, on the OS names the table distinguishes.
func TestCronetReadyDelegates(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sing-box")
	if !cronetReady(bin, "darwin", os.Stat) {
		t.Error("darwin carries cronet in the binary")
	}
	if cronetReady(bin, "linux", os.Stat) {
		t.Error("linux without the library is ready")
	}
	if err := os.WriteFile(filepath.Join(dir, "libcronet.so"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !cronetReady(bin, "linux", os.Stat) {
		t.Error("linux with the library is not ready")
	}
}

// libraryName is what a naive-capable sing-box needs beside it on this OS, or
// "" where the binary carries it.
func libraryName() string {
	switch runtime.GOOS {
	case "linux":
		return "libcronet.so"
	case "windows":
		return "libcronet.dll"
	}
	return ""
}

func helloFeatureList(t *testing.T) []string {
	t.Helper()
	a := dispatch(msgFor(t, `{"id":"1","type":"hello"}`), newSupervisor(nil), discardLogger())
	if !a.OK {
		t.Fatalf("hello = %+v", a)
	}
	return a.Data.(map[string]any)["features"].([]string)
}

func hasFeature(features []string, name string) bool {
	for _, f := range features {
		if f == name {
			return true
		}
	}
	return false
}

// "naive" is offered only for a sing-box that can start the outbound: 1.13 or
// newer with the cronet library beside it. The extension gates the server on
// it, so a false positive is a connect that fails at launch.
func TestHelloReportsNaive(t *testing.T) {
	lib := libraryName()
	if lib == "" {
		t.Skip("this OS carries cronet inside the binary")
	}
	t.Setenv("XRAY_BIN", "")
	t.Setenv("MIHOMO_BIN", "")
	t.Setenv("PATH", t.TempDir())
	cases := []struct {
		name    string
		version string
		library bool
		want    bool
	}{
		{"1.13 with the library", "1.13.13", true, true},
		{"newer with the library", "1.14.2", true, true},
		{"1.13 without the library", "1.13.13", false, false},
		{"1.12 with the library", "1.12.9", true, false},
		// The library ships only in 1.13+ archives on linux and windows, so a
		// version the cold first probe has not produced yet must not hide naive.
		{"unknown version with the library", "", true, true},
		{"unknown version without the library", "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stashVersionCache(t)
			bin := fakeCoreBin(t, "1.13.13")
			if tc.library {
				file := filepath.Join(filepath.Dir(bin), lib)
				if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				// On Windows the next case gets the same fake core.
				t.Cleanup(func() { _ = os.Remove(file) })
			}
			t.Setenv("SINGBOX_BIN", bin)
			seedVersion(t, "sing-box", tc.version)
			if got := hasFeature(helloFeatureList(t), "naive"); got != tc.want {
				t.Errorf("naive offered = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("no sing-box", func(t *testing.T) {
		stashVersionCache(t)
		t.Setenv("SINGBOX_BIN", "")
		if hasFeature(helloFeatureList(t), "naive") {
			t.Error("naive offered with no sing-box")
		}
	})
}

// On macOS cronet is inside the binary, so the version is the only gate: known
// and old drops naive, unknown does not (a cold first exec is slow there).
func TestNaiveReadyOnDarwinNeedsNoFile(t *testing.T) {
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.13.13"))
	for version, want := range map[string]bool{"": true, "1.13.13": true, "1.12.9": false} {
		stashVersionCache(t)
		seedVersion(t, "sing-box", version)
		if got := naiveReadyOn("darwin"); got != want {
			t.Errorf("darwin, version %q: %v, want %v", version, got, want)
		}
	}
}

func TestHelloKeepsItsOtherFeatures(t *testing.T) {
	stashVersionCache(t)
	t.Setenv("SINGBOX_BIN", "")
	t.Setenv("XRAY_BIN", "")
	t.Setenv("MIHOMO_BIN", "")
	t.Setenv("PATH", t.TempDir())
	got := strings.Join(helloFeatureList(t), ",")
	if !strings.HasPrefix(got, "fetch,route,interfaces,diagnostics,local-rule-sets,delay,delay-xray,delay-mihomo,listen-port") {
		t.Errorf("features = %s", got)
	}
}

// The helper's delay and route paths patch proxy outbounds by type, so a naive
// one must be among them or it dials around the bound interface and the
// gateway.
func TestNaiveIsAProxyOutbound(t *testing.T) {
	if !isProxyOutboundType("naive") {
		t.Fatal("naive is not a proxy outbound type")
	}
	cfg := `{"outbounds":[{"type":"naive","tag":"proxy-out","server":"h.example","server_port":443,"tls":{"enabled":true,"server_name":"h.example"}},{"type":"direct","tag":"direct"}]}`
	out, err := singBoxCore{}.InjectBindInterface([]byte(cfg), "eth0")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Outbounds[0]["bind_interface"] != "eth0" {
		t.Errorf("naive outbound = %v", doc.Outbounds[0])
	}
}
