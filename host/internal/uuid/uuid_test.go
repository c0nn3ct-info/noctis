package uuid

import (
	"errors"
	"strings"
	"testing"
)

func TestNewShape(t *testing.T) {
	id := New()
	if !Valid(id) {
		t.Fatalf("New() = %q, which Valid rejects", id)
	}
	// Version 4 and the RFC 4122 variant are in fixed positions.
	if id[14] != '4' {
		t.Errorf("version nibble = %q", id[14])
	}
	if !strings.ContainsRune("89ab", rune(id[19])) {
		t.Errorf("variant nibble = %q", id[19])
	}
}

func TestNewIsRandom(t *testing.T) {
	seen := make(map[string]bool, 100)
	for range 100 {
		id := New()
		if seen[id] {
			t.Fatalf("New() repeated %q", id)
		}
		seen[id] = true
	}
}

// The entropy source is documented never to fail on the platforms noctis
// supports. If it ever did, an id built from a half-filled buffer would be
// worse than a panic that names the cause.
func TestNewPanicsOnEntropyFailure(t *testing.T) {
	old := Read
	Read = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	t.Cleanup(func() { Read = old })

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("want a panic")
		}
		if !strings.Contains(r.(string), "no entropy") {
			t.Errorf("panic = %v, want it to name the cause", r)
		}
	}()
	New()
}

func TestValid(t *testing.T) {
	good := []string{
		"00000000-0000-4000-8000-000000000000",
		"3FA9C1BE-1234-4abc-89EF-0123456789ab",
	}
	bad := []string{
		"",
		"3fa9c1be-1234-4abc-89ef-0123456789a",   // too short
		"3fa9c1be-1234-4abc-89ef-0123456789abc", // too long
		"3fa9c1be_1234-4abc-89ef-0123456789ab",  // wrong separator
		"3fa9c1be-1234-4abc-89ef-0123456789ag",  // not hex
		"../../../etc/passwd/aaaaaaaaaaaaaaaa",  // a path, which is why Valid exists
	}
	for _, s := range good {
		if !Valid(s) {
			t.Errorf("Valid(%q) = false", s)
		}
	}
	for _, s := range bad {
		if Valid(s) {
			t.Errorf("Valid(%q) = true", s)
		}
	}
}
