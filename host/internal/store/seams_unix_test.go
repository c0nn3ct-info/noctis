//go:build unix

package store

import (
	"errors"
	"testing"
	"time"
)

// A flock failure that is not "somebody else has it" is a real error, not a
// reason to spin until the deadline.
func TestAcquireRealFailure(t *testing.T) {
	swap(t, &flock, func(int, int) error { return errSeam })
	swap(t, &LockWait, time.Hour) // if this were treated as busy, the test would hang
	if _, err := newStore(t).Update(0, func(*State) error { return nil }); !errors.Is(err, errSeam) {
		t.Fatalf("err = %v, want the flock failure", err)
	}
}
