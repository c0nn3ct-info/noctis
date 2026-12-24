//go:build unix

package tun

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

// On linux the tools are run with the C locale, since callers match their
// English error text; elsewhere the environment is passed on untouched.
func TestExecRunnerLocale(t *testing.T) {
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("LANGUAGE", "de")
	out, _, err := execRunner("/bin/sh")(context.Background(), "", "-c", `printf '%s %s' "$LC_ALL" "$LANGUAGE"`)
	if err != nil {
		t.Fatal(err)
	}
	want := "de_DE.UTF-8 de"
	if runtime.GOOS == "linux" {
		want = "C C"
	}
	if strings.TrimSpace(out) != want {
		t.Fatalf("the tool saw LC_ALL/LANGUAGE %q, want %q", out, want)
	}
}
