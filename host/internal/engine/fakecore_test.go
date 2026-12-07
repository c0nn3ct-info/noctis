package engine

import (
	"os"
	"testing"

	"noctis/internal/testcore"
)

// The test binary doubles as the core under test; see internal/testcore.
func TestMain(m *testing.M) {
	if testcore.IsFake() {
		os.Exit(testcore.Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}
