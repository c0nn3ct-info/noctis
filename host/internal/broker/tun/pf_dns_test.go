package tun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/readback-bypass-darwin.txt is `pfctl -a com.apple/noctis -s rules` as
// root on macOS 27.0.1 after loading RenderAnchor("utun6", 380, "bypass"), taken
// by the lan scenario of the fix-round-3 run, and again on macOS 27.2.1 (26B131)
// with the inbound rule (2026-12-07). pfctl sorts the four blocks and
// prints them from-and-to; VerifyLoaded must read that form.
func TestVerifyLoadedRealBypassReadBack(t *testing.T) {
	real, err := os.ReadFile(filepath.Join("testdata", "readback-bypass-darwin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	bypass := render(t, "utun6", 380, "bypass")
	if err := VerifyLoaded(bypass, string(real)); err != nil {
		t.Fatal(err)
	}
	// The same anchor without its DNS blocks, as the earlier build loaded it.
	var old []string
	for _, l := range strings.Split(string(real), "\n") {
		if !strings.HasPrefix(l, "block return out quick proto ") {
			old = append(old, l)
		}
	}
	if err := VerifyLoaded(bypass, strings.Join(old, "\n")); err == nil {
		t.Fatal("a bypass read-back with no DNS blocks verified")
	}
}

// Under lan=bypass every RFC1918 address passes for every process, and a scoped
// DNS query (bound to its interface, so it ignores the utun route) or a lookup
// for a resolver the capture does not route reaches a LAN resolver in clear. So
// port 53 and 853 are blocked after the gateway's own passes, which are quick
// and keep its lookups working, and before the LAN passes (Task 13 re-review 2,
// R1). Respect-rules has no LAN pass for them to precede: its final blocks
// already stop the same traffic, so it renders no such rule.
func TestRenderAnchorBypassBlocksClearDNSBeforeTheLANPasses(t *testing.T) {
	want := []string{
		"block return out quick proto tcp to any port 53",
		"block return out quick proto udp to any port 53",
		"block return out quick proto tcp to any port 853",
		"block return out quick proto udp to any port 853",
	}
	for _, iface := range []string{"", "utun3"} {
		lines := ruleLines(render(t, iface, 7, "bypass"))
		idx := func(l string) int {
			for i, x := range lines {
				if x == l {
					return i
				}
			}
			return -1
		}
		firstLAN := idx("pass out quick inet to 10.0.0.0/8")
		lastGID := idx("pass out quick proto udp group 7")
		mdns := idx("pass out quick inet proto udp to 224.0.0.251 port 5353")
		for _, w := range want {
			i := idx(w)
			if i < 0 {
				t.Fatalf("iface %q: %q not rendered:\n%v", iface, w, lines)
			}
			if i < lastGID || i < mdns || i > firstLAN {
				t.Errorf("iface %q: %q at %d, want after the gateway and mDNS passes (%d, %d) and before the LAN passes (%d)",
					iface, w, i, lastGID, mdns, firstLAN)
			}
		}
	}
	if r := render(t, "utun3", 7, "respect-rules"); strings.Contains(r, "to any port") {
		t.Fatalf("respect-rules has no LAN pass to precede and renders no DNS block:\n%s", r)
	}
}

func TestVerifyLoadedWantsTheDNSBlocksUnderBypass(t *testing.T) {
	rules := render(t, "utun5", 4242, "bypass")
	good := readBack(rules)
	if err := VerifyLoaded(rules, good); err != nil {
		t.Fatal(err)
	}
	for _, proto := range []string{"tcp", "udp"} {
		for _, port := range []string{"53", "853"} {
			line := "block return out quick proto " + proto + " from any to any port = " + port + "\n"
			if !strings.Contains(good, line) {
				t.Fatalf("the helper did not print %q", line)
			}
			if err := VerifyLoaded(rules, strings.Replace(good, line, "", 1)); err == nil {
				t.Errorf("a read-back without %s %s verified", proto, port)
			}
		}
	}
	var dns, rest []string
	for _, l := range ruleLines(good) {
		if strings.HasPrefix(l, "block return out quick proto ") {
			dns = append(dns, l)
		} else {
			rest = append(rest, l)
		}
	}
	n := len(rest)
	join := func(l ...string) string { return strings.Join(l, "\n") + "\n" }
	at := func(f func(string) bool) int {
		for i, l := range rest {
			if f(l) {
				return i
			}
		}
		t.Fatal("rule not found")
		return -1
	}
	firstLAN := at(func(l string) bool {
		return strings.HasPrefix(l, "pass ") && !hasField(l, "proto") && !hasField(l, "on") && l != inboundRule
	})
	firstGID := at(func(l string) bool { return hasField(l, "group") })
	ins := func(i int) string {
		return join(append(append(append([]string(nil), rest[:i]...), dns...), rest[i:]...)...)
	}
	bad := map[string]string{
		// Behind the LAN passes they would block nothing the passes let through.
		"after the LAN passes": ins(n - 2),
		// In front of the gateway's passes they would block the gateway's own lookups.
		"before the gateway": ins(firstGID),
		"none":               join(rest...),
	}
	for name, rb := range bad {
		if err := VerifyLoaded(rules, rb); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// In place they pass: a pass after a DNS block is not a pass after the
	// final blocks.
	if err := VerifyLoaded(rules, ins(firstLAN)); err != nil {
		t.Fatal(err)
	}
	// A render without bypass never needs them.
	plain := render(t, "utun5", 4242, "respect-rules")
	if err := VerifyLoaded(plain, readBack(plain)); err != nil {
		t.Fatal(err)
	}
}
