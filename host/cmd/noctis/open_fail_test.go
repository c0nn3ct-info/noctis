package main

import "testing"

// TestOpenFailureAcrossCommands drives the store-open error branch of the new
// commands: with no home and no XDG roots, opening the app fails, and every
// command that opens the store must report it rather than crash.
func TestOpenFailureAcrossCommands(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	const uuid = "d342d11e-d424-4583-b36e-524ab1f0afa4"
	cmds := [][]string{
		{"config"},
		{"config", "get", "theme"},
		{"config", "set", "theme", "light"},
		{"identity"},
		{"identity", "generate"},
		{"identity", "adopt", uuid},
		{"profiles"},
		{"profiles", "show", "x"},
		{"profiles", "select", "x"},
		{"profiles", "create", "x"},
		{"profiles", "fork", "x"},
		{"profiles", "remove", "x"},
		{"profiles", "edit", "--final", "proxy", "x"},
		{"profiles", "export", "--out", "-", "x"},
		{"ping"},
		{"rename", "x", "y"},
		{"report"},
	}
	for _, args := range cmds {
		if _, _, code := exec(t, args...); code != exitError {
			t.Errorf("%v: exit %d, want %d (store open should fail)", args, code, exitError)
		}
	}
}
