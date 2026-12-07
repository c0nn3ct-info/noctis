package tun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"noctis/internal/privileged"
)

func TestFirstExecutable(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.WriteFile(a, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := firstExecutable([]string{dir + "/missing", a, b}); got != b {
		t.Fatalf("got %q, want %q", got, b)
	}
	if got := firstExecutable([]string{dir + "/missing", a}); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestNFTRunnerWithoutNFT(t *testing.T) {
	old := nftCandidates
	nftCandidates = []string{t.TempDir() + "/missing"}
	t.Cleanup(func() { nftCandidates = old })
	if _, _, err := NFTRunner()(context.Background(), ""); !errors.Is(err, ErrNoNFT) {
		t.Fatalf("got %v, want ErrNoNFT", err)
	}
}

func TestNewPFWithoutRunnerIsUnsupportedOnLinux(t *testing.T) {
	if _, err := NewPF(nil).Enable(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
}
