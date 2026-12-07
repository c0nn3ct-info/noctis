package app

import (
	"errors"
	"testing"

	"noctis/internal/domain"
)

func TestSetRoutingMode(t *testing.T) {
	a := testApp(t)
	for _, mode := range []string{"global", "rules", "direct"} {
		if err := a.SetRoutingMode(mode); err != nil {
			t.Fatalf("set %s: %v", mode, err)
		}
		st, _ := a.Store.Read()
		if string(st.Routing.Mode) != mode {
			t.Errorf("mode = %q, want %q", st.Routing.Mode, mode)
		}
	}
	// An unknown mode is rejected and writes nothing.
	if err := a.SetRoutingMode("sideways"); !errors.Is(err, ErrBadValue) {
		t.Errorf("bad mode: %v", err)
	}
	st, _ := a.Store.Read()
	if st.Routing.Mode != domain.RoutingDirect { // still the last valid one
		t.Errorf("bad mode changed the store: %q", st.Routing.Mode)
	}
}
