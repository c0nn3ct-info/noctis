package tun

import (
	"errors"
	"fmt"
	"syscall"
	"testing"
)

func TestWFPDenied(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{syscall.Errno(5), true},
		{fmt.Errorf("opening the filter engine: %w", syscall.Errno(0x80070005)), true},
		{syscall.Errno(0x80320003), false},
		{errors.New("access is denied"), false},
		{nil, false},
	} {
		if got := wfpDenied(c.err); got != c.want {
			t.Errorf("wfpDenied(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
