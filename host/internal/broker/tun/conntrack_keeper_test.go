package tun

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRenderConntrackKeeper(t *testing.T) {
	want := "table inet noctis-ct {}\n" +
		"delete table inet noctis-ct\n" +
		"table inet noctis-ct {\n" +
		"\tchain track {\n" +
		"\t\ttype filter hook prerouting priority -300; policy accept;\n" +
		"\t\tct state invalid counter\n" +
		"\t}\n" +
		"}\n"
	if got := RenderConntrackKeeper(); got != want {
		t.Errorf("script:\n%q\nwant:\n%q", got, want)
	}
}

func TestConntrackKeeperArgv(t *testing.T) {
	type call struct{ stdin, args string }
	var calls []call
	var fail error
	var failStderr string
	k := NewConntrackKeeper(func(_ context.Context, stdin string, args ...string) (string, string, error) {
		calls = append(calls, call{stdin, strings.Join(args, " ")})
		return "", failStderr, fail
	})
	if err := k.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := k.Remove(); err != nil {
		t.Fatal(err)
	}
	want := []call{{RenderConntrackKeeper(), "-f -"}, {"", "delete table inet noctis-ct"}}
	if len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("calls = %q, want %q", calls, want)
	}
	fail, failStderr = errors.New("exit status 1"), "Error: No such file or directory\n"
	if err := k.Remove(); err != nil {
		t.Errorf("an absent table is success: %v", err)
	}
	failStderr = "Error: Operation not permitted\n"
	err := k.Remove()
	if err == nil || !strings.Contains(err.Error(), "nft delete table inet noctis-ct") || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Errorf("Remove error = %v", err)
	}
	if err := k.Ensure(); err == nil || !strings.Contains(err.Error(), "nft -f -") {
		t.Errorf("Ensure error = %v", err)
	}
}

// A machine without nft has no keeper table to remove, so the uninstall has
// nothing to report.
func TestConntrackKeeperRemoveWithoutNFT(t *testing.T) {
	k := NewConntrackKeeper(func(context.Context, string, ...string) (string, string, error) {
		return "", "", ErrNoNFT
	})
	if err := k.Remove(); err != nil {
		t.Errorf("Remove without nft = %v, want nil", err)
	}
}
