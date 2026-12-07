//go:build !windows

package tun

import "errors"

// CountWFPFilters has no filtering platform to ask off Windows.
func CountWFPFilters() (int, error) {
	return 0, errors.New("there is no Windows Filtering Platform on this system")
}
