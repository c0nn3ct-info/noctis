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

func TestFingerprintSeparatesSSRFields(t *testing.T) {
	base := &Server{Protocol: SSR, Host: "h", Port: 8388, Password: "pw",
		Method: "aes-256-cfb", Obfs: "plain", SSRProtocol: "origin"}
	want := FingerprintOf(base)
	variants := map[string]*Server{
		"protocol":      {Protocol: SSR, Host: "h", Port: 8388, Password: "pw", Method: "aes-256-cfb", Obfs: "plain", SSRProtocol: "auth_aes128_md5"},
		"protocolParam": {Protocol: SSR, Host: "h", Port: 8388, Password: "pw", Method: "aes-256-cfb", Obfs: "plain", SSRProtocol: "origin", SSRProtocolParam: "123:abc"},
		"obfsParam":     {Protocol: SSR, Host: "h", Port: 8388, Password: "pw", Method: "aes-256-cfb", Obfs: "plain", SSRProtocol: "origin", ObfsParam: "cdn.example.com"},
		"obfs":          {Protocol: SSR, Host: "h", Port: 8388, Password: "pw", Method: "aes-256-cfb", Obfs: "tls1.2_ticket_auth", SSRProtocol: "origin"},
		"method":        {Protocol: SSR, Host: "h", Port: 8388, Password: "pw", Method: "chacha20", Obfs: "plain", SSRProtocol: "origin"},
		"password":      {Protocol: SSR, Host: "h", Port: 8388, Password: "other", Method: "aes-256-cfb", Obfs: "plain", SSRProtocol: "origin"},
	}
	for name, s := range variants {
		if got := FingerprintOf(s); got == want {
			t.Errorf("changing %s kept the same fingerprint", name)
		}
	}
}

// A plain WireGuard tunnel and its AmneziaWG version are different servers,
// and the order the fields were read in does not change the digest.
func TestFingerprintSeparatesAmneziaWG(t *testing.T) {
	base := &Server{Protocol: WireGuard, Host: "h", Port: 51820, PrivateKey: "k", PeerPublicKey: "p", LocalAddress: []string{"10.0.0.2/32"}}
	pl := FingerprintOf(base)
	jc, s1, h2, itime := 4, 0, "100-200", 30
	awg := *base
	awg.Amnezia = &AmneziaWG{JC: &jc, S1: &s1, H2: &h2, Itime: &itime}
	other := *base
	otherJC, otherH2 := 5, "300-400"
	other.Amnezia = &AmneziaWG{JC: &otherJC, H2: &otherH2}
	if FingerprintOf(&awg) == pl || FingerprintOf(&awg) == FingerprintOf(&other) {
		t.Error("amnezia fields did not separate fingerprints")
	}
	zero := *base
	zero.Amnezia = &AmneziaWG{S1: &s1}
	if FingerprintOf(&zero) == pl {
		t.Error("a zero-valued field was treated as absent")
	}
}

func TestFingerprintSeparatesSnellFields(t *testing.T) {
	base := &Server{Protocol: Snell, Host: "h", Port: 443, PSK: "s3cret", Version: 3, Obfs: "http", ObfsHost: "bing.com"}
	want := FingerprintOf(base)
	variants := map[string]*Server{
		"psk":      {Protocol: Snell, Host: "h", Port: 443, PSK: "other", Version: 3, Obfs: "http", ObfsHost: "bing.com"},
		"version":  {Protocol: Snell, Host: "h", Port: 443, PSK: "s3cret", Version: 4, Obfs: "http", ObfsHost: "bing.com"},
		"obfs":     {Protocol: Snell, Host: "h", Port: 443, PSK: "s3cret", Version: 3, Obfs: "tls", ObfsHost: "bing.com"},
		"obfsHost": {Protocol: Snell, Host: "h", Port: 443, PSK: "s3cret", Version: 3, Obfs: "http", ObfsHost: "other.com"},
	}
	for name, s := range variants {
		if got := FingerprintOf(s); got == want {
			t.Errorf("changing %s kept the same fingerprint", name)
		}
	}
}

func TestFingerprintSeparatesMieruFields(t *testing.T) {
	base := &Server{Protocol: Mieru, Host: "h", Port: 2090, User: "u", Password: "p", MieruTransport: "UDP",
		PortRange: "2090-2099", Multiplexing: "MULTIPLEXING_LOW", HandshakeMode: "HANDSHAKE_NO_WAIT", TrafficPattern: "CCoQAQ=="}
	want := FingerprintOf(base)
	variant := func(edit func(s *Server)) *Server {
		c := *base
		edit(&c)
		return &c
	}
	variants := map[string]*Server{
		"user":           variant(func(s *Server) { s.User = "other" }),
		"password":       variant(func(s *Server) { s.Password = "other" }),
		"carrier":        variant(func(s *Server) { s.MieruTransport = "TCP" }),
		"portRange":      variant(func(s *Server) { s.PortRange = "2090-2100" }),
		"multiplexing":   variant(func(s *Server) { s.Multiplexing = "MULTIPLEXING_HIGH" }),
		"handshakeMode":  variant(func(s *Server) { s.HandshakeMode = "HANDSHAKE_STANDARD" }),
		"trafficPattern": variant(func(s *Server) { s.TrafficPattern = "other" }),
	}
	for name, s := range variants {
		if got := FingerprintOf(s); got == want {
			t.Errorf("changing %s kept the same fingerprint", name)
		}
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
