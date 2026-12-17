package domain

import (
	"strings"
	"testing"
)

// The example from enfein/mieru docs/client-install.md.
const mieruDocURI = "mierus://baozi:manlianpenfen@1.2.3.4?handshake-mode=HANDSHAKE_NO_WAIT&mtu=1400&multiplexing=MULTIPLEXING_HIGH&port=6666&port=9998-9999&port=6489&port=4896&profile=default&protocol=TCP&protocol=TCP&protocol=UDP&protocol=UDP&traffic-pattern=CCoQARoECAEQCiIYCAMQASoIMDAwMTAyMDMqCDA0MDUwNjA3"

func TestParseMieruDocsExample(t *testing.T) {
	s := mustParse(t, mieruDocURI)
	if s.Protocol != Mieru || s.Name != "1.2.3.4:6666" || s.Host != "1.2.3.4" || s.Port != 6666 ||
		s.MieruTransport != "TCP" || s.User != "baozi" || s.Password != "manlianpenfen" || s.PortRange != "" ||
		s.Multiplexing != "MULTIPLEXING_HIGH" || s.HandshakeMode != "HANDSHAKE_NO_WAIT" ||
		s.TrafficPattern != "CCoQARoECAEQCiIYCAMQASoIMDAwMTAyMDMqCDA0MDUwNjA3" || s.Profile != "default" ||
		s.Raw != mieruDocURI {
		t.Errorf("got %+v", s)
	}
}

func TestParseMieruRangeNameAndEscapes(t *testing.T) {
	s := mustParse(t, "mierus://u:p@proxy.example.com?profile=main&port=2090-2099&protocol=udp")
	if s.Port != 2090 || s.PortRange != "2090-2099" || s.MieruTransport != "UDP" || s.Profile != "main" ||
		s.Name != "proxy.example.com:2090" || s.Multiplexing != "" || s.HandshakeMode != "" || s.TrafficPattern != "" {
		t.Errorf("range: %+v", s)
	}
	if s := mustParse(t, "mierus://u:p@h.example?port=443&protocol=TCP#My%20Mieru"); s.Name != "My Mieru" {
		t.Errorf("fragment name: %q", s.Name)
	}
	if s := mustParse(t, "mierus://u:p@h.example?port=443&protocol=TCP&traffic-pattern=ab+c/d%3D"); s.TrafficPattern != "ab+c/d=" {
		t.Errorf("traffic pattern: %q", s.TrafficPattern)
	}
	s = mustParse(t, "mierus://us%40er:p%3Aw@[2001:db8::1]?port=443&protocol=TCP")
	if s.Host != "2001:db8::1" || s.User != "us@er" || s.Password != "p:w" || s.Name != "[2001:db8::1]:443" {
		t.Errorf("escapes and IPv6: %+v", s)
	}
}

func TestParseMieruRejects(t *testing.T) {
	wantErr(t, "mierus:///?port=1&protocol=TCP", "missing host")
	wantErr(t, "mierus://:p@h?port=1&protocol=TCP", "missing username")
	wantErr(t, "mierus://h?port=1&protocol=TCP", "missing username")
	wantErr(t, "mierus://u@h?port=1&protocol=TCP", "missing password")
	wantErr(t, "mierus://u:@h?port=1&protocol=TCP", "missing password")
	wantErr(t, "mierus://u:p@h?profile=default", "no port and protocol")
	wantErr(t, "mierus://u:p@h?port=443", "no port and protocol")
	wantErr(t, "mierus://u:p@h?protocol=TCP", "no port and protocol")
	wantErr(t, "mierus://u:p@h?port=1&port=2&protocol=TCP", "same number")
	wantErr(t, "mierus://u:p@h?port=443&protocol=ICMP", "unknown protocol")
	wantErr(t, "mierus://u:p@[bad?port=1&protocol=TCP", "invalid URI")
	for _, port := range []string{"0", "65536", "abc", "10-", "-10", "2099-2090", "1-70000", "1-2-3", "+5"} {
		wantErr(t, "mierus://u:p@h?port="+port+"&protocol=TCP", "invalid port")
	}
	if _, err := parseMieru("mieru://u:p@h?port=1&protocol=TCP"); err == nil || !strings.Contains(err.Error(), "not a mierus URI") {
		t.Errorf("wrong scheme: %v", err)
	}
	if _, err := parseMieru("mie"); err == nil {
		t.Error("a short string is not a mierus URI")
	}
}

func TestExtractURIKeepsMieruWhole(t *testing.T) {
	got := extractURIs("Your key: " + mieruDocURI)
	if len(got) != 1 || got[0] != mieruDocURI {
		t.Errorf("got %v, want the whole mierus link", got)
	}
}
