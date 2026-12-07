package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"noctis/internal/broker/tun"
	"noctis/internal/service"
)

func fakeWindows(t *testing.T, svcs map[string]service.ServiceQuery, svcErr error, filters int, filtersErr error, adapter bool) {
	t.Helper()
	q0, f0, i0, v0 := winQueryService, winFilterCount, winIface, ipv6Off
	t.Cleanup(func() { winQueryService, winFilterCount, winIface, ipv6Off = q0, f0, i0, v0 })
	// This machine's own IPv6 setting is no input of these cases.
	ipv6Off = func() bool { return false }
	winQueryService = func(name string) (service.ServiceQuery, error) { return svcs[name], svcErr }
	winFilterCount = func() (int, error) { return filters, filtersErr }
	winIface = func(name string) bool { return adapter && name == "noctis0" }
}

func TestWindowsFacts(t *testing.T) {
	running := service.ServiceQuery{Defined: true, StartType: 2, State: 4}
	fakeWindows(t, map[string]service.ServiceQuery{"BFE": running, "noctis-broker": running}, nil, 12, nil, true)
	n := 12
	want := WindowsFacts{BFE: "running", Service: "running", Filters: &n, Adapter: true}
	if got := windowsFacts(); !reflect.DeepEqual(got, want) {
		t.Errorf("facts = %+v, want %+v", got, want)
	}

	// An ordinary user: the engine will not list its filters.
	fakeWindows(t, map[string]service.ServiceQuery{"BFE": running}, nil, 0, fmt.Errorf("%w: denied", tun.ErrWFPDenied), false)
	want = WindowsFacts{BFE: "running", Service: "absent", FiltersDenied: true}
	if got := windowsFacts(); !reflect.DeepEqual(got, want) {
		t.Errorf("denied facts = %+v, want %+v", got, want)
	}

	// Nothing answers: the SCM cannot be read and the engine fails otherwise.
	fakeWindows(t, nil, errors.New("rpc server unavailable"), 0, errors.New("engine is not running"), false)
	want = WindowsFacts{BFE: "unknown", Service: "unknown", FiltersError: "engine is not running"}
	if got := windowsFacts(); !reflect.DeepEqual(got, want) {
		t.Errorf("failing facts = %+v, want %+v", got, want)
	}

	// IPv6 switched off by DisabledComponents is a fact of its own.
	ipv6Off = func() bool { return true }
	want.IPv6Off = true
	if got := windowsFacts(); !reflect.DeepEqual(got, want) {
		t.Errorf("ipv6-off facts = %+v, want %+v", got, want)
	}
}

func TestDoctorAddsWindowsFactsOnlyOnWindows(t *testing.T) {
	fakeWindows(t, nil, nil, 0, nil, false)
	fakeLinux(t, "", false, "[]", nil, false)
	old := doctorGOOS
	t.Cleanup(func() { doctorGOOS = old })
	a := testApp(t)
	a.Cores = coresEnv(nil)
	for goos, wantSet := range map[string]bool{"darwin": false, "linux": false, "windows": true} {
		doctorGOOS = goos
		d, err := a.Doctor(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if (d.Windows != nil) != wantSet {
			t.Errorf("%s: Windows = %+v", goos, d.Windows)
		}
	}
}
