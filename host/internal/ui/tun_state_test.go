package ui

import (
	"testing"

	"noctis/internal/app"
	"noctis/internal/privileged"
)

// The list and the card speak of the same session, so a server whose capture
// fell is not "connected" in the one while the other says nothing gets through.
func TestServerStateFollowsTheCapture(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	s := app.ServerSummary{ID: m.connMeta.ServerID}
	for phase, want := range map[privileged.TUNPhase]string{
		privileged.PhaseActive:     "connected",
		privileged.PhaseBlocked:    "blocked",
		privileged.PhaseOff:        "ended",
		privileged.PhaseRecovering: "connecting",
	} {
		m.tunPhase = phase
		if got, _ := m.serverState(s); got != want {
			t.Errorf("%s: %q, want %q", phase, got, want)
		}
		if got, _ := m.serverState(app.ServerSummary{ID: "another"}); got != "" {
			t.Errorf("%s: another server says %q", phase, got)
		}
	}
}
