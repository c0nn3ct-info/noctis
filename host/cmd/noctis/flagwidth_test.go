package main

import (
	"testing"

	"noctis/internal/present"
)

// fakeEnv is a getenv over a map, so a test names only the variables it means.
func fakeEnv(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestFlagWidthFromEnv(t *testing.T) {
	for _, c := range []struct {
		in string
		n  int
		ok bool
	}{
		{"1", 1, true}, {"2", 2, true}, {" 2 ", 2, true},
		{"", 0, false}, {"0", 0, false}, {"3", 0, false}, {"wide", 0, false},
	} {
		n, ok := flagWidthFromEnv(c.in)
		if n != c.n || ok != c.ok {
			t.Errorf("flagWidthFromEnv(%q) = %d,%v want %d,%v", c.in, n, ok, c.n, c.ok)
		}
	}
}

func TestFlagWidth(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		want int
	}{
		{"an unknown terminal keeps the width tables' answer", nil, flagWidthGrid},
		{"macOS Terminal shapes its lines", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, flagWidthShaped},
		{"so does the terminal in a JetBrains IDE", map[string]string{"TERMINAL_EMULATOR": "JetBrains-JediTerm"}, flagWidthShaped},
		{"Warp draws cell by cell", map[string]string{"TERM_PROGRAM": "WarpTerminal"}, flagWidthGrid},
		{"the override wins over a shaping terminal", map[string]string{"TERM_PROGRAM": "Apple_Terminal", "NOCTIS_FLAG_WIDTH": "2"}, flagWidthGrid},
		{"and over a gridding one", map[string]string{"TERM_PROGRAM": "WarpTerminal", "NOCTIS_FLAG_WIDTH": "1"}, flagWidthShaped},
		{"nonsense in the override is ignored", map[string]string{"NOCTIS_FLAG_WIDTH": "9"}, flagWidthGrid},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := flagWidth(fakeEnv(c.env)); got != c.want {
				t.Errorf("flagWidth = %d, want %d", got, c.want)
			}
		})
	}
}

func TestResolveFlagWidth(t *testing.T) {
	defer present.SetFlagWidth(0)
	t.Setenv("NOCTIS_FLAG_WIDTH", "1")
	resolveFlagWidth()
	if got := present.FlagWidth(); got != 1 {
		t.Errorf("FlagWidth = %d, want the environment's 1", got)
	}
}
