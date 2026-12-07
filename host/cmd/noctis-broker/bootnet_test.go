package main

import (
	"errors"
	"strings"
	"testing"
)

func withBoot(t *testing.T, goos, state string, files map[string]string) {
	t.Helper()
	withBootPre(t, goos, state, false, files)
}

func withBootPre(t *testing.T, goos, state string, preActive bool, files map[string]string) {
	t.Helper()
	g, s, u, r := bootGOOS, systemState, unitActive, readProcFile
	t.Cleanup(func() { bootGOOS, systemState, unitActive, readProcFile = g, s, u, r })
	bootGOOS = goos
	systemState = func() string { return state }
	unitActive = func(unit string) bool { return unit == "network-pre.target" && preActive }
	readProcFile = func(p string) ([]byte, error) {
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("absent")
	}
}

const routeHeader = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"

func TestBootNetworkNotice(t *testing.T) {
	v4 := map[string]string{"/proc/net/route": routeHeader +
		"eth0\t0018A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n" +
		"eth0\t00000000\t019D68AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"}
	v6 := map[string]string{"/proc/net/route": routeHeader,
		"/proc/net/ipv6_route": "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe80000000000000a9fea9fea9fea9fe 00000400 00000001 00000000 00000003 eth1\n" +
			"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo\n"}
	none := map[string]string{"/proc/net/route": routeHeader + "eth0\t0018A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n",
		"/proc/net/ipv6_route": "00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo\n"}
	cases := []struct {
		name, goos, state string
		files             map[string]string
		want              string
	}{
		{"booting with a v4 default route", "linux", "starting", v4, "eth0 had a default route"},
		{"initializing with a v6 default route", "linux", "initializing", v6, "eth1 had a default route"},
		{"booting, no route yet (the ordinary case)", "linux", "starting", none, ""},
		{"running: started by an install", "linux", "running", v4, ""},
		{"degraded: started by hand", "linux", "degraded", v4, ""},
		{"not linux", "darwin", "starting", v4, ""},
	}
	for _, c := range cases {
		withBoot(t, c.goos, c.state, c.files)
		got := bootNetworkNotice()
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

// A broker restarted while the system is still starting, after
// network-pre.target, finds the network up as it should be: no notice.
func TestBootNetworkNoticeAfterNetworkPre(t *testing.T) {
	v4 := map[string]string{"/proc/net/route": routeHeader + "eth0\t00000000\t019D68AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"}
	withBootPre(t, "linux", "starting", true, v4)
	if got := bootNetworkNotice(); got != "" {
		t.Errorf("notice after network-pre.target: %q", got)
	}
}
