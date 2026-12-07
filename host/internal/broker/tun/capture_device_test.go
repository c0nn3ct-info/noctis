package tun

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The Wintun device sing-tun makes for noctis0, as measured on Windows 11
// (Get-PnpDevice after a killed core).
func TestWintunInstanceID(t *testing.T) {
	if got := wintunInstanceID("noctis0"); got != `SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B}` {
		t.Fatalf("got %s", got)
	}
	if wintunInstanceID("noctis1") == wintunInstanceID("noctis0") {
		t.Fatal("another name, the same device")
	}
}

// A killed core's noctis0 is listed by GetAdaptersAddresses as down, with no
// device present; it is not an interface that exists.
func TestWinProbeLeavesOutAKilledCapturesAdapter(t *testing.T) {
	ads := winAdapters()
	ads[1].Up = false
	ads[1].Name = "{A8A7794D-DE81-86D7-B27E-8A475009199B}"
	ads = append(ads, netAdapter{Alias: "Ethernet 3", NotPresent: true})
	var asked []string
	present := false
	var devErr error
	p := winProbe{
		adapters: func() ([]netAdapter, error) { return ads, nil },
		devnode: func(id string) (bool, error) {
			asked = append(asked, id)
			return present, devErr
		},
	}
	names, err := p.Interfaces()
	if err != nil || fmt.Sprint(names) != "[Ethernet tun0]" {
		t.Fatalf("names %v err %v", names, err)
	}
	if p.Exists("noctis0") || p.Exists("Ethernet 3") {
		t.Fatal("an adapter that is not present exists")
	}
	if len(asked) == 0 || asked[0] != wintunInstanceID("noctis0") {
		t.Fatalf("asked %v", asked)
	}
	// A device that is present, and one that cannot be looked up, count: a
	// failed lookup only makes a start refuse.
	present = true
	if !p.Exists("noctis0") {
		t.Fatal("a present device is left out")
	}
	present, devErr = false, errors.New("cfgmgr32 broke")
	if !p.Exists("noctis0") {
		t.Fatal("an unreadable device is left out")
	}
	// An adapter that is up is present without a lookup: the live capture.
	ads[1].Up = true
	devErr, asked = nil, nil
	if !p.Exists("noctis0") || len(asked) != 0 {
		t.Fatalf("an up capture: asked %v", asked)
	}
	// Other adapters that are down are not looked up.
	ads[1].Up, ads[0].Up = false, false
	asked = nil
	names, _ = p.Interfaces()
	if fmt.Sprint(names) != "[Ethernet tun0]" || len(asked) != 1 {
		t.Fatalf("names %v asked %v", names, asked)
	}
}

// fakeDevice is the capture's Wintun device as SetupAPI shows it, step by
// step: each find returns the next state, the last one repeating.
type fakeDevice struct {
	states  []devState
	found   int
	removed []string
	findErr error
	rmErr   error
	slept   time.Duration
}

type devState struct{ exists, present bool }

func (d *fakeDevice) api() captureDeviceAPI {
	return captureDeviceAPI{
		find: func(id string) (bool, bool, error) {
			if d.findErr != nil {
				return false, false, d.findErr
			}
			s := d.states[min(d.found, len(d.states)-1)]
			d.found++
			return s.exists, s.present, nil
		},
		remove: func(id string) error {
			d.removed = append(d.removed, id)
			return d.rmErr
		},
		wait: 200 * time.Millisecond, poll: 50 * time.Millisecond,
		sleep: func(t time.Duration) { d.slept += t },
	}
}

var (
	gone    = devState{}
	phantom = devState{exists: true}
	live    = devState{exists: true, present: true}
)

func TestClearCaptureDevice(t *testing.T) {
	id := wintunInstanceID(CaptureIface)
	cases := []struct {
		name    string
		dev     fakeDevice
		wantErr string
		removes bool
	}{
		{name: "no device", dev: fakeDevice{states: []devState{gone}}},
		{name: "a killed core's", dev: fakeDevice{states: []devState{phantom, gone}}, removes: true},
		// A core that just stopped is still taking its adapter down.
		{name: "vanishing", dev: fakeDevice{states: []devState{live, live, gone}}},
		{name: "goes from present to stale", dev: fakeDevice{states: []devState{live, phantom, gone}}, removes: true},
		{name: "held", dev: fakeDevice{states: []devState{live}}, wantErr: ErrCaptureDeviceInUse.Error()},
		{name: "unreadable", dev: fakeDevice{findErr: errors.New("setupapi broke")}, wantErr: "setupapi broke"},
		{name: "refused", dev: fakeDevice{states: []devState{phantom}, rmErr: errors.New("access denied")}, wantErr: "access denied", removes: true},
		{name: "stays", dev: fakeDevice{states: []devState{phantom}}, wantErr: "still there after its removal", removes: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := clearCaptureDevice(tc.dev.api())
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err %v, want %q", err, tc.wantErr)
			}
			if tc.removes != (len(tc.dev.removed) == 1) || tc.removes && tc.dev.removed[0] != id {
				t.Fatalf("removed %v", tc.dev.removed)
			}
		})
	}
	// A present device is waited for, never longer than wait, and never removed.
	d := fakeDevice{states: []devState{live}}
	err := clearCaptureDevice(d.api())
	if !errors.Is(err, ErrCaptureDeviceInUse) || d.slept != 200*time.Millisecond || len(d.removed) != 0 {
		t.Fatalf("err %v slept %v removed %v", err, d.slept, d.removed)
	}
}

// A teardown removes a killed core's adapter once the capture is down and its
// routes are clean, and before the filter goes; a failure is reported, and the
// teardown still finishes.
func TestTeardownClearsTheCaptureDevice(t *testing.T) {
	var r *rig
	fail := errors.New("access denied")
	r = newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { r.ev.add("routes.clean"); return nil }
		c.ClearCaptureDevice = func() error { r.ev.add("device.clear"); return fail }
	})
	r.start()
	n := len(r.ev.list())
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	stop := index(t, ev, "capture.stop", n)
	clean := index(t, ev, "routes.clean", n)
	dev := index(t, ev, "device.clear", n)
	flush := index(t, ev, "pf.flush", n)
	if !(stop < clean && clean < dev && dev < flush) {
		t.Fatalf("events %v", ev)
	}
	if !strings.Contains(r.reports(), "access denied") {
		t.Fatalf("reports %q", r.reports())
	}
}

// A recovery that finds no record (a broker that died with its core killed,
// after the journal was cleared) removes the adapter after the sweep.
func TestRecoveryWithoutARecordClearsTheCaptureDevice(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.ClearCaptureDevice = func() error { r.ev.add("device.clear"); return nil }
	})
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	if index(t, ev, "device.clear", 0) > index(t, ev, "pf.flush", 0) {
		t.Fatalf("events %v", ev)
	}
}
