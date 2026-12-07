package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"testing"

	"noctis/internal/privileged"
)

type fakeFileInfo struct{ os.FileInfo }

func (fakeFileInfo) Mode() fs.FileMode { return 0o755 }

func fakeLinux(t *testing.T, nft string, systemctl bool, rules string, rulesErr error, docker bool) {
	t.Helper()
	os0, lp0, ip0, if0, nd0 := linuxStat, linuxLookPath, linuxIPRules, linuxIface, linuxNetworkdActive
	t.Cleanup(func() {
		linuxStat, linuxLookPath, linuxIPRules, linuxIface, linuxNetworkdActive = os0, lp0, ip0, if0, nd0
	})
	linuxNetworkdActive = func() bool { return false }
	linuxStat = func(p string) (os.FileInfo, error) {
		if p == nft {
			return fakeFileInfo{}, nil
		}
		return nil, os.ErrNotExist
	}
	linuxLookPath = func(string) (string, error) {
		if systemctl {
			return "/usr/bin/systemctl", nil
		}
		return "", errors.New("not found")
	}
	linuxIPRules = func() ([]byte, error) { return []byte(rules), rulesErr }
	linuxIface = func(string) bool { return docker }
}

func TestLinuxFacts(t *testing.T) {
	fakeLinux(t, "/usr/bin/nft", true,
		`[{"priority":0,"src":"all","table":"local"},{"priority":1,"src":"all","table":"3543352056"},{"priority":2,"table":"3543352056"},{"priority":5,"table":"2022"},{"priority":32766,"src":"all","table":"main"},{"priority":32767,"src":"all","table":"default"}]`,
		nil, true)
	want := LinuxFacts{NFT: "/usr/bin/nft", Systemd: true, ForeignRules: []string{"3543352056"}, Docker: true}
	if got := linuxFacts(); !reflect.DeepEqual(got, want) {
		t.Errorf("facts = %+v, want %+v", got, want)
	}
	fakeLinux(t, "", false, "", errors.New("no ip"), false)
	if got := linuxFacts(); !reflect.DeepEqual(got, LinuxFacts{}) || got.ForeignRules != nil {
		t.Errorf("empty facts = %+v", got)
	}
}

func TestDoctorAddsLinuxFactsOnlyOnLinux(t *testing.T) {
	fakeLinux(t, "", false, "[]", nil, false)
	old := doctorGOOS
	t.Cleanup(func() { doctorGOOS = old })
	a := testApp(t)
	a.Cores = coresEnv(nil)
	for goos, wantSet := range map[string]bool{"darwin": false, "linux": true} {
		doctorGOOS = goos
		d, err := a.Doctor(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if (d.Linux != nil) != wantSet {
			t.Errorf("%s: Linux = %+v", goos, d.Linux)
		}
	}
}

func TestLinuxFactsNetworkd(t *testing.T) {
	fakeLinux(t, "", false, "[]", nil, false)
	for _, c := range []struct {
		active, present bool
		want            string
	}{{true, true, "kept"}, {true, false, "missing"}, {false, true, ""}} {
		linuxNetworkdActive = func() bool { return c.active }
		linuxStat = func(p string) (os.FileInfo, error) {
			if p == privileged.NetworkdDropIn && c.present {
				return fakeFileInfo{}, nil
			}
			return nil, os.ErrNotExist
		}
		if got := linuxFacts().Networkd; got != c.want {
			t.Errorf("active=%v present=%v: networkd = %q, want %q", c.active, c.present, got, c.want)
		}
	}
}
