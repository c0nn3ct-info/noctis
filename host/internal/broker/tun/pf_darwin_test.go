package tun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeBin(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pfctl")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecRunnerPassesArgsAndStdin(t *testing.T) {
	run := execRunner(fakeBin(t, "echo \"args:$*\"; cat; echo oops >&2"))
	out, errOut, err := run(context.Background(), "rule one\n", "-a", "x", "-f", "-")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "args:-a x -f -") || !strings.Contains(out, "rule one") || strings.Contains(out, "oops") || strings.TrimSpace(errOut) != "oops" {
		t.Fatalf("%q %q", out, errOut)
	}
}

func TestExecRunnerReportsFailure(t *testing.T) {
	if _, _, err := execRunner(fakeBin(t, "echo bad; exit 3"))(context.Background(), ""); err == nil {
		t.Fatal("exit 3 accepted")
	}
}

func TestExecRunnerTimesOut(t *testing.T) {
	old := pfTimeout
	pfTimeout = 50 * time.Millisecond
	defer func() { pfTimeout = old }()
	if _, _, err := execRunner(fakeBin(t, "exec sleep 5"))(context.Background(), ""); err == nil {
		t.Fatal("no timeout")
	}
}

func TestRealRunnerIsPfctl(t *testing.T) {
	if realRunner() == nil {
		t.Fatal("no runner on darwin")
	}
	if NewPF(nil) == nil {
		t.Fatal("nil PF")
	}
}
