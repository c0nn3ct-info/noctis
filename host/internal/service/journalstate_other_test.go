//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"testing"
)

// journalState is a state directory whose capture journal the broker trusts:
// on unix any directory of the test's (the broker's check is the directory's).
func journalState(t *testing.T) (dir string, write func(body string)) {
	t.Helper()
	dir = t.TempDir()
	return dir, func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "tun.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
