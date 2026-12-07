package wf

import (
	"os"
	"strings"
	"testing"
)

// The generated wrappers must keep only the low 32 bits of the returned
// DWORD (see syscall.go): a regeneration that drops the edit makes every
// "not found" and "already exists" code unmatched on windows/arm64, and the
// guard's teardown of an absent sublayer fails. A source check, so it runs on
// any OS.
func TestReturnCodesAreTruncated(t *testing.T) {
	b, err := os.ReadFile("zsyscall_windows.go")
	if os.IsNotExist(err) {
		t.Skip("no source next to the test binary")
	}
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "syscall.Errno(r0)") {
		t.Fatal("zsyscall_windows.go makes an Errno from the whole register; truncate it to uint32 (see syscall.go)")
	}
	if n := strings.Count(src, "ret = syscall.Errno(uint32(r0))"); n < 20 {
		t.Fatalf("only %d truncated returns in zsyscall_windows.go", n)
	}
}
