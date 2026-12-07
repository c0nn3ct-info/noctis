package service

import "testing"

// A service that will not come back by itself at boot is off: disabled, or on
// demand and not running now. One on demand that runs is on for now.
func TestServiceQueryOffAndRunning(t *testing.T) {
	for _, c := range []struct {
		q            ServiceQuery
		off, running bool
	}{
		{ServiceQuery{}, false, false},
		{ServiceQuery{Defined: true, StartType: startAutomatic, State: stateRunning}, false, true},
		{ServiceQuery{Defined: true, StartType: startAutomatic, State: stateStopped}, false, false},
		{ServiceQuery{Defined: true, StartType: startDisabled, State: stateStopped}, true, false},
		{ServiceQuery{Defined: true, StartType: startDisabled, State: stateRunning}, true, true},
		{ServiceQuery{Defined: true, StartType: startDemand, State: stateStopped}, true, false},
		{ServiceQuery{Defined: true, StartType: startDemand, State: stateRunning}, false, true},
	} {
		if c.q.Off() != c.off || c.q.Running() != c.running {
			t.Errorf("%+v: off %v running %v, want %v %v", c.q, c.q.Off(), c.q.Running(), c.off, c.running)
		}
	}
}

func TestServiceQueryWord(t *testing.T) {
	for q, want := range map[ServiceQuery]string{
		{}: "absent",
		{Defined: true, StartType: startAutomatic, State: stateRunning}:      "running",
		{Defined: true, StartType: startAutomatic, State: stateStopped}:      "stopped",
		{Defined: true, StartType: startAutomatic, State: stateStartPending}: "starting",
		{Defined: true, StartType: startAutomatic, State: stateStopPending}:  "stopping",
		{Defined: true, StartType: startAutomatic, State: 7}:                 "paused",
		{Defined: true, StartType: startDisabled, State: stateStopped}:       "disabled",
		{Defined: true, StartType: startDemand, State: stateStopped}:         "manual",
	} {
		if got := q.Word(); got != want {
			t.Errorf("%+v: %q, want %q", q, got, want)
		}
	}
}
