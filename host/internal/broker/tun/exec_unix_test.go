//go:build linux

package tun

import (
	"context"
	"strings"
	"testing"
)

// nft, ip and resolvectl print strerror text in the caller's language, and the
// broker matches the English text, so every command runs in the C locale.
func TestExecRunnerUsesTheCLocale(t *testing.T) {
	t.Setenv("LC_ALL", "ru_RU.UTF-8")
	out, _, err := execRunner("/usr/bin/env")(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "LC_ALL=C\n") || !strings.Contains(out, "LANGUAGE=C\n") || strings.Contains(out, "ru_RU") {
		t.Errorf("locale not forced:\n%s", out)
	}
}
