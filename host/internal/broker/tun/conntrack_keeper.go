package tun

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrNoNFT is what every nft call reports on a machine without nftables. It
// lives here, not in pf_linux.go, because the keeper reads it on every platform.
var ErrNoNFT = errors.New("nft is not installed; mode 3 needs nftables")

// ConntrackTable is the table that keeps connection tracking registered while the broker runs.
const ConntrackTable = "noctis-ct"

// RenderConntrackKeeper is the nft script that loads the keeper. Linux tracks
// connections only while some ruleset uses conntrack; without one, an open
// session is first seen mid-stream when mode 3's table loads, is tracked
// reversed, and the table's final reject resets it. `ct state invalid counter`
// has no verdict, so it changes no packet's fate: it exists so the kernel keeps
// conntrack registered. The empty declaration and delete make the load
// idempotent over a table a previous instance left.
func RenderConntrackKeeper() string {
	return "table inet " + ConntrackTable + " {}\n" +
		"delete table inet " + ConntrackTable + "\n" +
		"table inet " + ConntrackTable + " {\n" +
		"\tchain track {\n" +
		"\t\ttype filter hook prerouting priority -300; policy accept;\n" +
		"\t\tct state invalid counter\n" +
		"\t}\n" +
		"}\n"
}

// ConntrackKeeper loads and removes the keeper table through nft.
type ConntrackKeeper struct{ run Runner }

// NewConntrackKeeper returns a keeper that runs nft through run.
func NewConntrackKeeper(run Runner) *ConntrackKeeper { return &ConntrackKeeper{run: run} }

func (k *ConntrackKeeper) do(stdin string, args ...string) (string, error) {
	_, stderr, err := k.run(context.Background(), stdin, args...)
	if err != nil {
		return stderr, fmt.Errorf("nft %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr))
	}
	return stderr, nil
}

// Ensure loads the keeper table, replacing one already there.
func (k *ConntrackKeeper) Ensure() error {
	_, err := k.do(RenderConntrackKeeper(), "-f", "-")
	return err
}

// Remove deletes the keeper table; one that is already gone, or a machine
// without nft (no table can exist), is the wanted state.
func (k *ConntrackKeeper) Remove() error {
	stderr, err := k.do("", "delete", "table", "inet", ConntrackTable)
	if err != nil && (errors.Is(err, ErrNoNFT) || strings.Contains(stderr, "No such file or directory")) {
		return nil
	}
	return err
}
