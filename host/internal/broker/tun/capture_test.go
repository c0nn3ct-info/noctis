package tun

import (
	"encoding/json"
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	upUser = "upstreamuser0123456"
	upPass = "upstreampass0123456"
	gwUser = "gatewayuser01234567"
	gwPass = "gatewaypass01234567"
)

func spec(ipv6, lan string) privileged.TUNSpec { return specFor("darwin", ipv6, lan) }

// specFor is the spec the client sends on goos, whose stack is that OS's.
func specFor(goos, ipv6, lan string) privileged.TUNSpec {
	s := privileged.TUNSpec{
		Inet4: "172.19.0.1/30", MTU: 9000, Stack: privileged.CaptureStack(goos),
		Inet6:     "fdfe:dcba:9876::1/126",
		AutoRoute: true, StrictRoute: false, IPv6Policy: ipv6, LANPolicy: lan,
		Upstream: privileged.Upstream{Port: 18080, User: upUser, Pass: upPass},
		DNS:      "1.1.1.1",
	}
	return s
}

var gw = privileged.Upstream{Port: 18081, User: gwUser, Pass: gwPass}

// The goldens were checked with `sing-box check -c` on the pinned 1.13.13.
func TestCaptureConfigGolden(t *testing.T) {
	for _, v6 := range []string{"proxy", "block"} {
		for _, lan := range []string{"respect-rules", "bypass"} {
			t.Run(v6+"-"+lan, func(t *testing.T) {
				got, err := CaptureConfig(spec(v6, lan), gw, 18081, nil)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join("testdata", "capture-"+v6+"-"+lan+".json")
				if *update {
					if err := os.WriteFile(path, got, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != string(want) {
					t.Fatalf("config differs from %s:\n%s", path, got)
				}
				if !json.Valid(got) {
					t.Fatal("not JSON")
				}
			})
		}
	}
}

func TestCaptureConfigRefusesInvalidSpec(t *testing.T) {
	mod := func(f func(*privileged.TUNSpec)) privileged.TUNSpec {
		s := spec("proxy", "bypass")
		f(&s)
		return s
	}
	cases := map[string]struct {
		spec privileged.TUNSpec
		gw   privileged.Upstream
		port int
	}{
		"invalid spec":      {mod(func(s *privileged.TUNSpec) { s.Stack = "nope" }), gw, 18081},
		"loopback inet4":    {mod(func(s *privileged.TUNSpec) { s.Inet4 = "127.0.0.2/8" }), gw, 18081},
		"fakeip inet4":      {mod(func(s *privileged.TUNSpec) { s.Inet4 = "198.18.0.1/15" }), gw, 18081},
		"mtu":               {mod(func(s *privileged.TUNSpec) { s.MTU = 1500 }), gw, 18081},
		"stack":             {mod(func(s *privileged.TUNSpec) { s.Stack = "gvisor" }), gw, 18081},
		"inet6 in fakeip":   {mod(func(s *privileged.TUNSpec) { s.Inet6 = "fc00::1/126" }), gw, 18081},
		"proxy without v6":  {mod(func(s *privileged.TUNSpec) { s.Inet6 = "" }), gw, 18081},
		"bad upstream":      {mod(func(s *privileged.TUNSpec) { s.Upstream.Port = 0 }), gw, 18081},
		"gateway creds":     {spec("proxy", "bypass"), privileged.Upstream{Port: 18081, User: "x", Pass: "y"}, 18081},
		"gateway port":      {spec("proxy", "bypass"), gw, 0},
		"port clash":        {spec("proxy", "bypass"), privileged.Upstream{Port: 18080, User: gwUser, Pass: gwPass}, 18080},
		"creds port differ": {spec("proxy", "bypass"), gw, 18082},
		"same user":         {spec("proxy", "bypass"), privileged.Upstream{Port: 18081, User: upUser, Pass: gwPass}, 18081},
		"same pass":         {spec("proxy", "bypass"), privileged.Upstream{Port: 18081, User: gwUser, Pass: upPass}, 18081},
	}
	for name, c := range cases {
		got, err := CaptureConfig(c.spec, c.gw, c.port, nil)
		if err == nil || got != nil {
			t.Errorf("%s: accepted (err %v)", name, err)
		}
	}
}

// A refused interface is named as what was asked for, then what the capture
// requires, so the message reads the right way round.
func TestCaptureConfigNamesTheAskedInterfaceFirst(t *testing.T) {
	s := spec("proxy", "bypass")
	s.MTU = 1500
	_, err := CaptureConfig(s, gw, 18081, nil)
	want := "the capture interface is 172.19.0.1/30 mtu 1500 stack system, not 172.19.0.1/30 mtu 9000 stack system"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestCaptureConfigNeverCarriesStrictRouteOff(t *testing.T) {
	s := spec("proxy", "bypass")
	s.StrictRoute = false
	got, err := CaptureConfig(s, gw, 18081, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"strict_route": true`) {
		t.Fatal("strict_route is not forced on")
	}
}

func TestCaptureConfigBlockedIPv6AnswersAAAAEmpty(t *testing.T) {
	got, err := CaptureConfig(spec("block", "bypass"), gw, 18081, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"predefined"`) || strings.Contains(string(got), "fdfe:") {
		t.Fatalf("block config:\n%s", got)
	}
}

// A fake address must not outlive its capture. sing-box answers FakeIP queries
// with a TTL of 600 s, and macOS's resolver cache keeps them that long: after a
// restart (a Retry, a new session, or the mode ending) the cached address maps
// to no domain, and every connection to that name is refused until the entry
// expires (the dns scenario of the first root run, Task 13: a name resolved in
// one session was dead in the next, and fetched again after the cache was
// flushed). The rule that answers with a fake address rewrites the TTL to one
// second.
func TestCaptureConfigFakeIPAnswersCarryAShortTTL(t *testing.T) {
	for _, v6 := range []string{"proxy", "block"} {
		got, err := CaptureConfig(spec(v6, "respect-rules"), gw, 18081, nil)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			DNS struct {
				Rules []map[string]any `json:"rules"`
			} `json:"dns"`
		}
		if err := json.Unmarshal(got, &cfg); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range cfg.DNS.Rules {
			if r["server"] == "fakeip" {
				found = true
				if ttl, _ := r["rewrite_ttl"].(float64); ttl != 1 {
					t.Errorf("ipv6=%s: the fakeip rule has rewrite_ttl %v, want 1: %v", v6, r["rewrite_ttl"], r)
				}
			}
		}
		if !found {
			t.Fatalf("ipv6=%s: no fakeip rule", v6)
		}
	}
}

func TestCaptureConfigLinuxIsDarwinPlusInterfaceName(t *testing.T) {
	for _, v6 := range []string{"proxy", "block"} {
		for _, lan := range []string{"respect-rules", "bypass"} {
			t.Run(v6+"-"+lan, func(t *testing.T) {
				var maps [2]map[string]any
				for i, goos := range []string{"darwin", "linux"} {
					got, err := CaptureConfigFor(goos, specFor(goos, v6, lan), gw, 18081, nil)
					if err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(got, &maps[i]); err != nil {
						t.Fatal(err)
					}
				}
				in := maps[0]["inbounds"].([]any)[0].(map[string]any)
				in["interface_name"] = "noctis0"
				in["stack"] = privileged.CaptureStack("linux")
				if !reflect.DeepEqual(maps[0], maps[1]) {
					t.Fatalf("linux is not darwin plus interface_name:\n%v\n%v", maps[0], maps[1])
				}
			})
		}
	}
}

func TestCaptureConfigLinuxGolden(t *testing.T) {
	for _, c := range [][2]string{{"proxy", "respect-rules"}, {"proxy", "bypass"}, {"block", "respect-rules"}} {
		t.Run(c[0]+"-"+c[1], func(t *testing.T) {
			got, err := CaptureConfigFor("linux", specFor("linux", c[0], c[1]), gw, 18081, nil)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "capture-"+c[0]+"-"+c[1]+"-linux.json")
			if *update {
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("config differs from %s:\n%s", path, got)
			}
		})
	}
}

func TestCaptureConfigLinuxRefusesResolvers(t *testing.T) {
	_, err := CaptureConfigFor("linux", specFor("linux", "proxy", "respect-rules"), gw, 18081, []netip.Addr{netip.MustParseAddr("10.0.0.1")})
	if err == nil || !strings.Contains(err.Error(), "routes every resolver itself") {
		t.Fatalf("err = %v", err)
	}
}

func TestCaptureConfigRefusesTheOtherOSStack(t *testing.T) {
	linux := specFor("linux", "proxy", "respect-rules")
	linux.Stack = "system"
	if _, err := CaptureConfigFor("linux", linux, gw, 18081, nil); err == nil || !strings.Contains(err.Error(), "stack system") {
		t.Fatalf("linux with the system stack: err = %v", err)
	}
	darwin := spec("proxy", "respect-rules")
	darwin.Stack = "gvisor"
	if _, err := CaptureConfigFor("darwin", darwin, gw, 18081, nil); err == nil {
		t.Fatal("darwin with the gvisor stack was accepted")
	}
}

func TestCaptureConfigUnknownOS(t *testing.T) {
	if _, err := CaptureConfigFor("freebsd", spec("proxy", "respect-rules"), gw, 18081, nil); err == nil {
		t.Fatal("freebsd was accepted")
	}
}

func TestManagerBuildsTheConfigForItsOS(t *testing.T) {
	r := newRig(t, "", nil)
	// After the rig, whose helper pins the darwin model; the cleanup it
	// registered restores the original.
	captureGOOS = "linux"
	if _, err := r.m.Start(scope, sess, specFor("linux", "proxy", "respect-rules")); err != nil {
		t.Fatalf("start: %v", err)
	}
	if cfg := r.lastConfig(); !strings.Contains(cfg, `"interface_name": "noctis0"`) {
		t.Fatalf("the capture got no interface name:\n%s", cfg)
	}
}
