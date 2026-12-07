package tun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The bypass read-back must carry the four blocks exactly: any destination, ports
// 53 and 853, tcp and udp (review m3). A block whose destination is narrower
// (here the router alone) leaves every other LAN resolver to the LAN passes, so
// it must not satisfy the requirement, whatever else the read-back has.
func TestVerifyLoadedRefusesANarrowerDNSBlock(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("testdata", "readback-bypass-darwin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	bypass := render(t, "utun6", 380, "bypass")
	if err := VerifyLoaded(bypass, string(real)); err != nil {
		t.Fatal(err)
	}
	for _, narrow := range []string{
		"from any to 192.168.1.1 port = 53",
		"from 10.0.0.5 to any port = 53",
		"from any to any port = 5353",
		"from any port = 1 to any port = 53",
	} {
		line := "block return out quick proto udp from any to any port = 53"
		bad := strings.Replace(string(real), line, "block return out quick proto udp "+narrow, 1)
		if bad == string(real) {
			t.Fatal("the fixture has no such line")
		}
		if err := VerifyLoaded(bypass, bad); err == nil {
			t.Errorf("a read-back with %q verified", narrow)
		}
	}
}
