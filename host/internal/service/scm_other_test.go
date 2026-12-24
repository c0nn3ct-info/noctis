//go:build !windows

package service

import (
	"errors"
	"testing"
)

// Off Windows there is no SCM: the platform's own connection fails with the
// system-unsupported error rather than reaching for something else.
func TestNoSCMOffWindows(t *testing.T) {
	if err := (WindowsPlatform{}).PlaceDefinition(nil, Layout{}, testLine); !errors.Is(err, ErrUnsupportedSystem) {
		t.Errorf("PlaceDefinition: %v", err)
	}
	if (WindowsPlatform{}).Defined(nil) {
		t.Error("a service is defined without an SCM")
	}
	if _, err := QueryService("noctis-broker"); !errors.Is(err, ErrUnsupportedSystem) {
		t.Errorf("QueryService: %v", err)
	}
}
