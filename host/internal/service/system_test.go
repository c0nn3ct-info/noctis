package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExecSystem(t *testing.T) {
	shell, ok, fails, nl := "sh", "echo hi", "echo why >&2; exit 3", "\n"
	if runtime.GOOS == "windows" {
		shell, ok, fails, nl = "cmd", "echo hi", "echo why 1>&2 & exit /b 3", "\r\n"
	}
	flag := map[bool]string{true: "/c", false: "-c"}[runtime.GOOS == "windows"]
	out, err := ExecSystem{}.Run(shell, flag, ok)
	if err != nil || string(out) != "hi"+nl {
		t.Fatalf("out %q (%v)", out, err)
	}
	_, err = ExecSystem{}.Run(shell, flag, fails)
	if err == nil || !strings.Contains(err.Error(), "why") {
		t.Fatalf("a failure lost its reason: %v", err)
	}
}

func TestReceiptErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadReceipt(dir); err == nil {
		t.Error("a directory read as a receipt")
	}
	if err := (Receipt{}).Save(filepath.Join(dir, "none", "install.json")); err == nil {
		t.Error("saved into a missing directory")
	}
	if err := os.Mkdir(filepath.Join(dir, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (Receipt{}).Save(filepath.Join(dir, "x")); err == nil {
		t.Error("a receipt replaced a directory")
	}
}
