package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

// deadLoopbackBase is an http base nothing listens on.
func deadLoopbackBase(t *testing.T) string {
	t.Helper()
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

// Waiting for a tester's controller ends at once when the core has gone or the
// caller gave up, without waiting out the ready timeout.
func TestTesterWaitsStopWhenToldTo(t *testing.T) {
	base := deadLoopbackBase(t)
	gone := make(chan struct{})
	close(gone)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, wait := range map[string]func(ctx context.Context, exited <-chan struct{}) error{
		"api": func(ctx context.Context, e <-chan struct{}) error { return waitAPI(ctx, base, "s", e) },
		"mihomo": func(ctx context.Context, e <-chan struct{}) error {
			return waitMihomoProxy(ctx, base, "s", delayTag, e)
		},
	} {
		if err := wait(context.Background(), gone); !errors.Is(err, errCoreExited) {
			t.Errorf("%s, core exited: %v", name, err)
		}
		if err := wait(cancelled, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("%s, cancelled: %v", name, err)
		}
	}
}

// An address with no port gives the probe neither a source address nor a
// family of its own choosing.
func TestProbeDialerWithoutAPort(t *testing.T) {
	d, network := probeDialer("en0", "proxy.example")
	if network != "tcp" || d.LocalAddr != nil {
		t.Fatalf("network %q, local %v", network, d.LocalAddr)
	}
}

// Without a sing-box registered nothing can be asked for NaiveProxy.
func TestNaiveNeedsASingBox(t *testing.T) {
	saved := cores["sing-box"]
	delete(cores, "sing-box")
	t.Cleanup(func() { cores["sing-box"] = saved })
	if naiveReadyOn("linux") {
		t.Fatal("naive offered without sing-box")
	}
}

// A core id in the report order that is not registered is left out, not
// reported as broken.
func TestDiagnosticsSkipsAnUnregisteredCore(t *testing.T) {
	old := coreOrder
	coreOrder = []string{"nonesuch"}
	t.Cleanup(func() { coreOrder = old })
	got := newSupervisor(nil).diagnostics()["cores"].([]coreDiagnostic)
	if len(got) != 0 {
		t.Fatalf("cores %+v", got)
	}
}

// When the adapters cannot be listed there is nothing to bind to: no source
// address (the OS routes), and an empty list for the settings page.
func TestAdaptersUnlistable(t *testing.T) {
	orig := netInterfaces
	t.Cleanup(func() { netInterfaces = orig })
	netInterfaces = func() ([]net.Interface, error) { return nil, errors.New("boom") }
	if ip := interfaceDialIP("en0"); ip != nil {
		t.Fatalf("dial ip %v", ip)
	}
	got := listInterfaces()
	if got == nil || len(got) != 0 {
		t.Fatalf("list = %#v, want an empty non-nil list (it is sent as JSON [])", got)
	}
	if b, _ := json.Marshal(got); string(b) != "[]" {
		t.Fatalf("json %s", b)
	}
}

// protoMsg builds a geo database: each entry is a length-delimited field.
func protoMsg(fields ...[]byte) []byte {
	var b []byte
	for _, f := range fields {
		b = append(b, f...)
	}
	return b
}

// A field that is not an entry list is skipped by every reader of a geo
// database, ahead of or between the entries.
func TestGeoReadersSkipOtherFields(t *testing.T) {
	entry := appendProtoField(nil, 1, []byte("CN"))
	// field 2 and field 3 are not entries; their payload must not be read as one.
	db := protoMsg(
		appendProtoField(nil, 2, entry),
		appendProtoField(nil, 1, entry),
		appendProtoField(nil, 3, entry),
	)
	path := filepath.Join(t.TempDir(), "geosite.dat")
	if err := os.WriteFile(path, db, 0o600); err != nil {
		t.Fatal(err)
	}
	codes, err := readGeoCodes(path)
	if err != nil || !reflect.DeepEqual(codes, map[string]bool{"cn": true}) {
		t.Fatalf("codes %v, %v", codes, err)
	}
	entries, err := geoEntries(path, map[string]bool{"cn": true})
	if err != nil || len(entries) != 1 || !reflect.DeepEqual(entries["cn"], entry) {
		t.Fatalf("entries %v, %v", entries, err)
	}
	// An entry whose first field is not the code still yields it.
	other := protoMsg(appendProtoField(nil, 2, []byte("x")), appendProtoField(nil, 1, []byte("RU")))
	if got := geoEntryCode(other); got != "ru" {
		t.Fatalf("code %q", got)
	}
}

// xray rules that are not objects stay as they are, and a config in which
// every geo code is known comes back byte for byte.
func TestXrayPruneKeepsWhatItDoesNotUnderstand(t *testing.T) {
	raw := []byte(`{"routing":{"rules":["odd",{"domain":["geosite:cn"],"outboundTag":"direct"}]}}`)
	out, dropped, err := xrayCore{}.PruneUnknownGeo(raw, geoFilter{})
	if err != nil || len(dropped) != 0 || string(out) != string(raw) {
		t.Fatalf("out %s, dropped %v, err %v", out, dropped, err)
	}
	// With a code unknown, the odd entry is still kept beside the pruned rule.
	out, dropped, err = xrayCore{}.PruneUnknownGeo(raw, geoFilter{site: map[string]bool{"ru": true}})
	if err != nil || !reflect.DeepEqual(dropped, []string{"geosite:cn"}) {
		t.Fatalf("dropped %v, err %v", dropped, err)
	}
	var doc struct{ Routing struct{ Rules []any } }
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Routing.Rules) != 1 || doc.Routing.Rules[0] != "odd" {
		t.Fatalf("rules %v, %v", doc.Routing.Rules, err)
	}
}

// Documents that lack the shape the edits expect are left as they are.
func TestEditsLeaveOddShapesAlone(t *testing.T) {
	parent := map[string]any{"rules": "not a list"}
	dropRuleSetRefs(parent, map[string]bool{"x": true})
	if parent["rules"] != "not a list" {
		t.Fatalf("parent %v", parent)
	}
	// A server entry that is no object is passed over; the objects after it are
	// still bound.
	doc := map[string]any{"dns": map[string]any{"servers": []any{"8.8.8.8", map[string]any{"type": "udp", "server": "1.1.1.1"}}}}
	bindDirectResolvers(doc, "en0")
	servers := doc["dns"].(map[string]any)["servers"].([]any)
	if servers[0] != "8.8.8.8" || servers[1].(map[string]any)["bind_interface"] != "en0" {
		t.Fatalf("servers %v", servers)
	}
	// Servers that are no list are left alone.
	doc = map[string]any{"dns": map[string]any{"servers": "x"}}
	bindDirectResolvers(doc, "en0")
	if doc["dns"].(map[string]any)["servers"] != "x" {
		t.Fatalf("doc %v", doc)
	}
}

// A geo download that cannot be fetched or stored fails with the reason and
// leaves nothing at the destination.
func TestDownloadGeoFailures(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "cache", "geosite.dat")
	if err := downloadGeo(deadLoopbackBase(t)+"/geosite.dat", dest); err == nil {
		t.Error("an unreachable server was fetched from")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("body")) }))
	t.Cleanup(srv.Close)
	under := filepath.Join(underAFile(t), "geosite.dat")
	if err := downloadGeo(srv.URL, under); err == nil {
		t.Error("stored under a file")
	}

	// The part file's name is taken by a directory.
	if err := os.MkdirAll(dest+".part", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := downloadGeo(srv.URL, dest); err == nil {
		t.Error("wrote over a directory")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Error("a destination appeared after a failed download")
	}
}
