package domain

import "testing"

// The fingerprint identifies the tunnel, not the bytes of the link. A
// subscription that reorders its query string must not orphan the entry the
// user renamed.
func TestFingerprintIgnoresPresentation(t *testing.T) {
	a := mustParse(t, "vless://u@h.example:443?type=ws&path=%2Fw&security=tls&sni=s.com#First")
	b := mustParse(t, "vless://u@h.example:443?security=tls&sni=s.com&type=ws&path=%2Fw#Second name")
	if a.Fingerprint != b.Fingerprint {
		t.Errorf("reordering the query changed the fingerprint:\n%s\n%s", a.Fingerprint, b.Fingerprint)
	}
	if a.ID == b.ID {
		t.Error("two parses must not share an id")
	}
}

func TestFingerprintSeparatesRealEndpoints(t *testing.T) {
	base := "vless://u@h.example:443?type=ws&path=%2Fw"
	variants := map[string]string{
		"different host":      "vless://u@other.example:443?type=ws&path=%2Fw",
		"different port":      "vless://u@h.example:8443?type=ws&path=%2Fw",
		"different uuid":      "vless://v@h.example:443?type=ws&path=%2Fw",
		"different path":      "vless://u@h.example:443?type=ws&path=%2Fx",
		"different transport": "vless://u@h.example:443?type=grpc",
		"different security":  "vless://u@h.example:443?type=ws&path=%2Fw&security=tls",
	}
	want := mustParse(t, base).Fingerprint
	for name, uri := range variants {
		if got := mustParse(t, uri).Fingerprint; got == want {
			t.Errorf("%s hashed the same as the original", name)
		}
	}
}

// A free-form `extra` object hashes by content, not by key order.
func TestFingerprintSortsExtraKeys(t *testing.T) {
	s := &Server{Protocol: VLESS, Host: "h", Port: 1, Transport: &Transport{
		Kind:  TransportXHTTP,
		Extra: map[string]any{"b": 2, "a": 1},
	}}
	other := &Server{Protocol: VLESS, Host: "h", Port: 1, Transport: &Transport{
		Kind:  TransportXHTTP,
		Extra: map[string]any{"a": 1, "b": 2},
	}}
	if FingerprintOf(s) != FingerprintOf(other) {
		t.Error("key order changed the fingerprint")
	}
	bare := &Server{Protocol: VLESS, Host: "h", Port: 1, Transport: &Transport{Kind: TransportXHTTP}}
	if FingerprintOf(s) == FingerprintOf(bare) {
		t.Error("extra was not hashed at all")
	}
}

// A server with neither a transport nor a security layer still fingerprints.
func TestFingerprintWithoutLayers(t *testing.T) {
	s := &Server{Protocol: SOCKS, Host: "h", Port: 1080}
	if FingerprintOf(s) == "" {
		t.Fatal("no fingerprint")
	}
	if FingerprintOf(s) != FingerprintOf(&Server{Protocol: SOCKS, Host: "h", Port: 1080, Name: "renamed"}) {
		t.Error("the display name must not be part of the identity")
	}
}
