package ui

import (
	"strings"
	"testing"

	"noctis/internal/i18n"
)

func TestRegistryIDsUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range actionList() {
		if seen[a.id] {
			t.Errorf("duplicate action id %q", a.id)
		}
		seen[a.id] = true
		if a.key == "" || a.label == "" || a.titleKey == "" {
			t.Errorf("action %q has an empty field: %+v", a.id, a)
		}
	}
}

func TestRegistryTitlesResolve(t *testing.T) {
	for _, a := range actionList() {
		if got := i18n.Default.T(a.titleKey); got == "" || strings.HasPrefix(got, "[") {
			t.Errorf("action %q title %q does not resolve: %q", a.id, a.titleKey, got)
		}
		if a.cmdKey == "" {
			continue
		}
		if got := i18n.Default.T(a.cmdKey); got == "" || strings.HasPrefix(got, "[") {
			t.Errorf("action %q command name %q does not resolve: %q", a.id, a.cmdKey, got)
		}
	}
}

// The palette names commands, not key descriptions: every entry it offers must
// carry a command name of its own (§5.5).
func TestPaletteEntriesAreNamed(t *testing.T) {
	for _, e := range paletteAll() {
		if e.nameKey == "" {
			t.Errorf("palette entry with key %q has no command name", e.key)
			continue
		}
		if got := i18n.Default.T(e.nameKey); got == "" || strings.HasPrefix(got, "[") {
			t.Errorf("palette name %q does not resolve: %q", e.nameKey, got)
		}
	}
}

// TestPaletteKeysInRegistry checks every palette action (past the six screens)
// names a key the registry defines — the palette cannot offer a key the registry
// (and thus the keyboard) does not know.
func TestPaletteKeysInRegistry(t *testing.T) {
	keys := map[string]bool{}
	for _, a := range actionList() {
		keys[a.key] = true
	}
	for _, e := range paletteAll() {
		if e.key == "" {
			continue // a command with no key, run directly
		}
		if e.key >= "1" && e.key <= "6" {
			continue // the screen switches
		}
		if !keys[e.key] {
			t.Errorf("palette entry %q has key %q, not in the registry", e.nameKey, e.key)
		}
	}
}

// TestHelpEntriesInRegistry checks every help row (past navigation and the
// screen switch) matches a registry action by label and description.
func TestHelpEntriesInRegistry(t *testing.T) {
	type lk struct{ label, title string }
	reg := map[lk]bool{}
	for _, a := range actionList() {
		reg[lk{a.label, a.titleKey}] = true
	}
	nav := map[string]bool{"↑↓ / jk": true, "home/end": true, "1-6": true}
	check := func(g helpGroup) {
		if got := i18n.Default.T(g.captionKey); got == "" || strings.HasPrefix(got, "[") {
			t.Errorf("help caption %q does not resolve: %q", g.captionKey, got)
		}
		for _, e := range g.entries {
			if nav[e.key] {
				continue
			}
			if !reg[lk{e.key, e.descKey}] {
				t.Errorf("help row {%q, %q} has no matching registry action", e.key, e.descKey)
			}
		}
	}
	check(globalHelp)
	for _, s := range []Screen{ScreenServers, ScreenRoutes, ScreenTraffic, ScreenLog, ScreenTunnels, ScreenSettings, screenRules} {
		for _, g := range screenHelp(s) {
			check(g)
		}
	}
}

// TestRegistryScreensValid checks each action's screens are real.
func TestRegistryScreensValid(t *testing.T) {
	for _, a := range actionList() {
		for _, s := range a.screens {
			if (s < ScreenServers || s > screenCount) && s != screenRules {
				t.Errorf("action %q references invalid screen %d", a.id, s)
			}
		}
	}
}

func TestActPanicsOnUnknown(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("act did not panic on an unknown id")
		}
	}()
	_ = act("no.such.action")
}
