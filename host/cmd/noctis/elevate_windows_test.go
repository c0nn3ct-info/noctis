//go:build windows

package main

import (
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The owner the install passes is this token's user, a SID Windows parses.
func TestUserSIDReads(t *testing.T) {
	sid, err := systemElevation{}.UserSID()
	if err != nil || !strings.HasPrefix(sid, "S-1-") {
		t.Fatalf("UserSID = %q, %v", sid, err)
	}
	if _, err := windows.StringToSid(sid); err != nil {
		t.Fatalf("%q does not parse: %v", sid, err)
	}
	if _, err := (systemElevation{}).Elevated(); err != nil {
		t.Fatal(err)
	}
}

// SHELLEXECUTEINFOW is 112 bytes on 64-bit Windows and 60 on 32-bit; a
// different size makes ShellExecuteExW refuse the call.
func TestShellExecuteInfoSize(t *testing.T) {
	want := uintptr(112)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 60
	}
	if got := unsafe.Sizeof(shellExecuteInfo{}); got != want {
		t.Fatalf("sizeof = %d, want %d", got, want)
	}
}
