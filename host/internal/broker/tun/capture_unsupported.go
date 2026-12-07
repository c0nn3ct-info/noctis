package tun

import "noctis/internal/privileged"

type unsupportedProbe struct{}

func (unsupportedProbe) DefaultVia() (string, error)   { return "", privileged.ErrUnsupported }
func (unsupportedProbe) Interfaces() ([]string, error) { return nil, privileged.ErrUnsupported }
func (unsupportedProbe) Exists(string) bool            { return false }
func (unsupportedProbe) IsCapture(string, bool) bool   { return false }

type unsupportedCapture struct{}

func (unsupportedCapture) Start([]byte) (string, error) { return "", privileged.ErrUnsupported }
func (unsupportedCapture) Stop() error                  { return nil }
func (unsupportedCapture) Healthy() error               { return privileged.ErrUnsupported }
func (unsupportedCapture) Log() string                  { return "" }

// Exited is closed at once: there is no process whose exit to report.
func (unsupportedCapture) Exited() <-chan error {
	ch := make(chan error)
	close(ch)
	return ch
}
