//go:build !windows

package main

// canonicalSID has no OS parser to defer to off Windows; the S-1-… syntax
// parseOwner already demands is the whole check, which is enough to write a
// Windows owner from another host and to test the rules here.
func canonicalSID(s string) (string, error) { return s, nil }
