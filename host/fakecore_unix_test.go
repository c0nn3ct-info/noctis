//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fakeCoreBin writes an executable shell wrapper: it answers a version probe
// itself, and re-execs the test binary in fake-core mode for everything else.
//
// The version answer stays in the script on purpose. Starting the test binary
// costs a process launch that instrumentation makes expensive — under -race it
// outran probeVersion's own 2s exec budget on a loaded machine, and the version
// then read as unknown. Nothing about answering `version` needs Go, and every
// test that probes one is faster for not paying it.
func fakeCoreBin(t *testing.T, version string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	path := filepath.Join(t.TempDir(), "fake-core")
	script := fmt.Sprintf(
		"#!/bin/sh\ncase \"$1\" in\nversion|-v) echo \"fake core version %s (test)\"; exit 0;;\nesac\nNOCTIS_FAKE_CORE=1 NOCTIS_FAKE_VERSION=%q exec %q \"$@\"\n",
		version, version, exe,
	)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake core: %v", err)
	}
	return path
}

// removeFakeCores has nothing to do on unix: each script is in its test's own
// temp dir.
func removeFakeCores() {}
