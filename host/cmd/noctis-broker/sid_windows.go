//go:build windows

package main

import "golang.org/x/sys/windows"

// canonicalSID parses a SID with the OS's own parser, so an owner the service
// is given is one Windows itself would accept, and returns the form a token's
// SID prints as.
func canonicalSID(s string) (string, error) {
	sid, err := windows.StringToSid(s)
	if err != nil {
		return "", err
	}
	return sid.String(), nil
}
