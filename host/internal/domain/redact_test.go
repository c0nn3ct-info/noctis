package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// One link per protocol, each with a credential distinctive enough that finding
// it in a redacted view is unambiguous.
var credentialCases = map[Protocol]string{
	VLESS:       "vless://SECRETUUID0001@h.example:443",
	VMess:       "vmess://SECRETUUID0002@h.example:443",
	Trojan:      "trojan://SECRETPASS0003@h.example:443",
	Shadowsocks: "ss://aes-256-gcm:SECRETPASS0004@h.example:8388?plugin=obfs-local%3Bobfs-host%3DSECRETOPTS0005",
	Hysteria:    "hysteria://h.example:443?auth=SECRETAUTH0006&obfs=SECRETOBFS0007",
	Hysteria2:   "hy2://SECRETPASS0008@h.example:443?obfs=salamander&obfs-password=SECRETOBFS0009",
	TUIC:        "tuic://SECRETUUID0010:SECRETPASS0011@h.example:443",
	WireGuard:   "wg://SECRETPRIV0012@h.example:51820?publickey=PUBLICKEY&address=10.0.0.2%2F32&psk=SECRETPSK0013",
	AnyTLS:      "anytls://SECRETPASS0014@h.example:443",
	ShadowTLS:   "shadowtls://SECRETPASS0015@h.example:443",
	SSH:         "ssh://SECRETUSER0016:SECRETPASS0017@h.example:22?private_key=SECRETKEY0018",
	SOCKS:       "socks5://SECRETUSER0019:SECRETPASS0020@h.example:1080",
	HTTP:        "http://SECRETUSER0021:SECRETPASS0022@h.example:8080",
	SSR:         "ssr://" + encodeBase64("h.example:443:origin:aes-256-cfb:plain:"+encodeBase64("SECRETPASS0023")),
	Mieru:       "mierus://SECRETUSER0025:SECRETPASS0026@h.example?port=6666&profile=default&protocol=TCP",
	Naive:       "naive+https://SECRETUSER0027:SECRETPASS0028@h.example:443?extra-headers=X-Auth%3A%20SECRETHDR0029",
	Snell:       `{"proxies":[{"type":"snell","server":"h.example","port":443,"psk":"SECRETPSK0024","version":3}]}`,
}

// credentialServer parses the fixture for a protocol: share links through
// ParseURI, Snell through its Clash entry since it has no link scheme.
func credentialServer(t *testing.T, protocol Protocol) *Server {
	t.Helper()
	src := credentialCases[protocol]
	if protocol == Snell {
		p := parseClashYAML(src)
		if p == nil || len(p.Servers) != 1 {
			t.Fatalf("snell fixture did not parse: %+v", p)
		}
		return p.Servers[0]
	}
	return mustParse(t, src)
}

// Every protocol's credentials must be found by Credentials, or Redact cannot
// remove what it does not know about.
func TestCredentialsCoverEveryProtocol(t *testing.T) {
	if len(credentialCases) != 17 {
		t.Fatalf("the table covers 17 protocols, it has %d", len(credentialCases))
	}
	for protocol := range credentialCases {
		t.Run(string(protocol), func(t *testing.T) {
			s := credentialServer(t, protocol)
			if s.Protocol != protocol {
				t.Fatalf("parsed as %q", s.Protocol)
			}
			creds := Credentials(s)
			if len(creds) == 0 {
				t.Fatal("no credentials found")
			}
			for label, value := range creds {
				if !strings.Contains(value, "SECRET") {
					t.Errorf("%s = %q, which does not carry the planted secret", label, value)
				}
			}
		})
	}
}

// A redacted server must not carry a credential anywhere its JSON can be read:
// not in a field, not in the raw URI it was parsed from.
func TestRedactLeavesNoSecretInJSON(t *testing.T) {
	for protocol := range credentialCases {
		t.Run(string(protocol), func(t *testing.T) {
			s := credentialServer(t, protocol)
			encoded, err := json.Marshal(Redact(s))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "SECRET") {
				t.Fatalf("a credential survived redaction:\n%s", encoded)
			}
			if ContainsSecret(s, string(encoded)) {
				t.Fatalf("ContainsSecret found one:\n%s", encoded)
			}
		})
	}
}

// What is not a secret must survive, or a redacted view cannot be matched
// against the server the user is looking at.
func TestRedactKeepsIdentity(t *testing.T) {
	s := mustParse(t, credentialCases[WireGuard])
	r := Redact(s)
	if r.Host != s.Host || r.Port != s.Port || r.Name != s.Name || r.ID != s.ID {
		t.Errorf("identity changed: %+v", r)
	}
	if r.PeerPublicKey != "PUBLICKEY" {
		t.Errorf("the peer public key is not a secret: %q", r.PeerPublicKey)
	}
	if r.Fingerprint != s.Fingerprint {
		t.Error("the fingerprint changed, so a redacted entry cannot be matched")
	}
	// The original is untouched: Redact copies.
	if s.PrivateKey == Redacted {
		t.Error("Redact mutated its argument")
	}
}

// A fixed marker, not an empty string: "no credential" is a real state for
// hysteria 1 and an anonymous SOCKS, and must not look like a redacted one.
func TestRedactMarksRatherThanEmpties(t *testing.T) {
	s := mustParse(t, credentialCases[Trojan])
	if Redact(s).Password != Redacted {
		t.Error("the password was emptied instead of marked")
	}
	anonymous := mustParse(t, "socks5://h.example:1080")
	if got := Redact(anonymous); got.User != "" || got.Password != "" {
		t.Errorf("a server with no credentials grew one: %+v", got)
	}
	if got := Redact(&Server{Protocol: SOCKS}); got.Raw != "" {
		t.Errorf("an empty raw was marked: %q", got.Raw)
	}
}

func TestContainsSecretIgnoresTrivialMatches(t *testing.T) {
	// A one-character credential matches everywhere and proves nothing.
	s := &Server{Protocol: Trojan, Password: "x"}
	if ContainsSecret(s, "a text with an x in it") {
		t.Error("a single character must not count as a match")
	}
	if !ContainsSecret(&Server{Protocol: Trojan, Password: "hunter2"}, "pw=hunter2") {
		t.Error("a real credential was missed")
	}
}

// mKCP's seed encrypts the stream, so it is a credential of the transport
// whatever protocol rides it. Redact copies the transport, so the server it
// was given keeps its seed.
func TestRedactMasksTheMkcpSeed(t *testing.T) {
	s := mustParse(t, "vless://SECRETUUID0030@h.example:443?type=kcp&seed=SECRETSEED0031&headerType=wechat-video")
	if got := Credentials(s)["seed"]; got != "SECRETSEED0031" {
		t.Fatalf("Credentials seed = %q", got)
	}
	encoded, err := json.Marshal(Redact(s))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "SECRET") {
		t.Fatalf("a credential survived redaction:\n%s", encoded)
	}
	if !strings.Contains(string(encoded), `"headerType":"wechat-video"`) {
		t.Errorf("the header is not a secret and must stay:\n%s", encoded)
	}
	if s.Transport.Seed != "SECRETSEED0031" {
		t.Errorf("Redact mutated the original transport: %q", s.Transport.Seed)
	}
	if got := Redact(mustParse(t, "vless://SECRETUUID0032@h.example:443?type=kcp")).Transport.Seed; got != "" {
		t.Errorf("a transport with no seed grew one: %q", got)
	}
}
