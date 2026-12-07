package systemproxy

import (
	"reflect"
	"testing"
)

func TestWininetLANRoundTrip(t *testing.T) {
	ctx := t.Context()
	backend := New()
	before, err := backend.ReadService(ctx, "LAN")
	if err != nil {
		t.Fatal(err)
	}
	// Register before the write: notification or readback may fail after
	// WinINet has already changed the user's settings.
	defer func() {
		if _, err := backend.RestoreService(ctx, before); err != nil {
			t.Errorf("restore LAN: %v", err)
			return
		}
		got, err := backend.ReadService(ctx, "LAN")
		if err != nil || !reflect.DeepEqual(got, before) {
			t.Errorf("LAN restore differs from original: %+v, %v", got, err)
		}
	}()
	want := backend.Desired(&Baseline{Services: []Service{before}}, Intent{HTTPHost: "127.0.0.1", HTTPPort: 18080})[0]
	applied, err := backend.ApplyService(ctx, want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := backend.ReadService(ctx, "LAN")
	if err != nil || !reflect.DeepEqual(got, applied) {
		t.Fatalf("LAN read differs from apply: %+v, %v", got, err)
	}
	// Desired has no native snapshot until WinINet reads back the write.
	got.Native = ""
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LAN after apply %+v, want %+v", got, want)
	}
}
