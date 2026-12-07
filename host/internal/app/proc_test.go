package app

import "testing"

func TestWindowsExitSignal(t *testing.T) {
	for _, tc := range []struct {
		code uint32
		sig  int
		ok   bool
	}{
		{0xc000013a, 2, true},
		{0xc0000005, 0, false},
		{0, 0, false},
		{130, 0, false},
	} {
		if sig, ok := windowsExitSignal(tc.code); sig != tc.sig || ok != tc.ok {
			t.Errorf("windowsExitSignal(%#x) = (%d, %t), want (%d, %t)", tc.code, sig, ok, tc.sig, tc.ok)
		}
	}
}
