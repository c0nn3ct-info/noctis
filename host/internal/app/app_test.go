package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/i18n"
	"noctis/internal/runtimefs"
)

func testEnv(t *testing.T, goos string, vars map[string]string) runtimefs.Env {
	t.Helper()
	return runtimefs.Env{
		GOOS:    goos,
		Getenv:  func(k string) string { return vars[k] },
		Stat:    os.Stat,
		OwnerOK: func(string, os.FileInfo) bool { return true },
	}
}

func TestOpenAndPaths(t *testing.T) {
	home := t.TempDir()
	a, err := Open(Options{Env: testEnv(t, "darwin", map[string]string{"HOME": home})})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := a.Paths()
	if len(p.Roots) != 3 {
		t.Fatalf("got %d roots", len(p.Roots))
	}
	if p.Roots[0].Path != filepath.Join(home, "Library", "Application Support", "Noctis") {
		t.Errorf("data root = %q", p.Roots[0].Path)
	}
	for _, r := range p.Roots {
		if r.Name == "" || strings.HasPrefix(r.Name, "[") {
			t.Errorf("root name %q is not a catalog message", r.Name)
		}
		if r.Description == "" || strings.HasPrefix(r.Description, "[") {
			t.Errorf("root %s description %q is not a catalog message", r.Name, r.Description)
		}
	}
	if p.RunFellBack || p.Note != "" {
		t.Errorf("darwin reported a runtime-dir fallback: %+v", p)
	}
}

// The fallback is not silent: it changes when the registry is cleared, so it
// comes with a sentence explaining itself.
func TestPathsReportsRuntimeFallback(t *testing.T) {
	home := t.TempDir()
	a, err := Open(Options{Env: testEnv(t, "linux", map[string]string{"HOME": home})})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := a.Paths()
	if !p.RunFellBack {
		t.Fatal("want the fallback reported")
	}
	if p.Note == "" || strings.HasPrefix(p.Note, "[") {
		t.Errorf("note = %q, want a catalog message", p.Note)
	}
}

func TestOpenPropagatesError(t *testing.T) {
	if _, err := Open(Options{Env: testEnv(t, "darwin", nil)}); err == nil {
		t.Fatal("want the resolve failure")
	}
}

// A zero Options means the real machine and the default catalog.
func TestOpenDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	a, err := Open(Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if a.Cat != i18n.Default {
		t.Error("want the default catalog")
	}
	if a.Dirs.Data == "" {
		t.Error("want a resolved data root")
	}
}

func TestT(t *testing.T) {
	a := &App{Cat: i18n.Default}
	if got := a.T("paths.data"); got != "data" {
		t.Errorf("got %q", got)
	}
}

// An unknown locale falls back rather than failing the command.
func TestOpenUnknownLocale(t *testing.T) {
	home := t.TempDir()
	cat := i18n.New(map[string]map[string]string{i18n.Base: i18n.English})
	a, err := Open(Options{Env: testEnv(t, "darwin", map[string]string{"HOME": home}), Cat: cat, Locale: "xx"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if a.Cat.Active() != i18n.Base {
		t.Errorf("active locale = %q", a.Cat.Active())
	}
}
