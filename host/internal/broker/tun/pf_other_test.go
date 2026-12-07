//go:build !darwin && !linux

package tun

import (
	"errors"
	"testing"

	"noctis/internal/privileged"
)

func TestNewPFWithoutRunnerIsUnsupported(t *testing.T) {
	if _, err := NewPF(nil).Enable(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
}
