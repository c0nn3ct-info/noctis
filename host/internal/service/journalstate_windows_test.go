package service

import (
	"os"
	"path/filepath"
	"testing"

	"noctis/internal/privileged"
)

// journalState is a state directory whose capture journal the broker trusts:
// on Windows one with the service's descriptor and records the administrators
// own, as the service's are (anything else is refused, review H5). Giving it
// that descriptor takes an elevated test.
func journalState(t *testing.T) (dir string, write func(body string)) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "state")
	if err := privileged.SecureStateDir(dir); err != nil {
		t.Skipf("the state directory needs the service's descriptor, which takes an elevated administrator: %v", err)
	}
	return dir, func(body string) {
		t.Helper()
		p := filepath.Join(dir, "tun.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := privileged.SetOwnerAdministrators(p); err != nil {
			t.Fatal(err)
		}
	}
}
