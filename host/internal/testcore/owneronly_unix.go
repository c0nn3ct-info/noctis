//go:build !windows

package testcore

import (
	"fmt"
	"os"
)

// OwnerOnly says why path is not a file only its owner may read, or "" when
// it is: mode 0600 here; on Windows, a protected DACL for the current user,
// SYSTEM and the administrators alone.
func OwnerOnly(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return err.Error()
	}
	if fi.Mode().Perm() != 0o600 {
		return fmt.Sprintf("mode %v, want 0600", fi.Mode().Perm())
	}
	return ""
}
