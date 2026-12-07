package tun

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type nftPF struct{ run Runner }

// NewNFT returns the nftables filter. The runner runs the nft binary (NFTRunner
// on linux); a nil runner reports ErrUnsupported from every method.
func NewNFT(run Runner) PF {
	if run == nil {
		return unsupportedPF{}
	}
	return &nftPF{run: run}
}

// do runs nft. Unlike pf there is no enable token to keep out of the message.
func (p *nftPF) do(stdin string, args ...string) (string, string, error) {
	stdout, stderr, err := p.run(context.Background(), stdin, args...)
	if err != nil {
		return stdout, stderr, fmt.Errorf("nft %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr))
	}
	return stdout, stderr, nil
}

func (p *nftPF) Render(iface string, gatewayGID int, lan string) (string, error) {
	return RenderTable(iface, gatewayGID, lan)
}

func (p *nftPF) Verify(rendered, readBack string) error {
	return VerifyTable(rendered, readBack)
}

// Enable only probes that nft runs: nftables has no global enable switch, so
// there is no token to take. A missing binary or kernel support stops the
// start here, before the filter is touched.
func (p *nftPF) Enable() (string, error) {
	if _, _, err := p.do("", "-j", "list", "tables"); err != nil {
		return "", err
	}
	return "nft", nil
}

func (p *nftPF) Load(anchor, rules string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	_, _, err := p.do(rules, "-f", "-")
	return err
}

func (p *nftPF) Rules(anchor string) (string, error) {
	if err := ownAnchor(anchor); err != nil {
		return "", err
	}
	out, _, err := p.do("", "-j", "list", "table", "inet", NFTTable)
	return out, err
}

// Flush deletes the whole table. A table that is already gone is the state the
// caller wanted, so it is not an error (pf's flush of an empty anchor is not
// one either).
func (p *nftPF) Flush(anchor string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	_, stderr, err := p.do("", "delete", "table", "inet", NFTTable)
	if err != nil && strings.Contains(stderr, "No such file or directory") {
		return nil
	}
	return err
}

// Release does nothing: nft has no enable references to drop.
func (p *nftPF) Release(string) error { return nil }

// KillStates does nothing for "foreign": nftables evaluates every packet, so no
// established state lets a flow bypass the rules, unlike pf's state table
// (spec section 2).
func (p *nftPF) KillStates(policy string) error {
	if policy == "foreign" {
		return nil
	}
	return fmt.Errorf("nft: unknown state policy %q", policy)
}

// Hooked fails unless the output chain is attached to the output hook, so a
// loaded table that nothing evaluates is not mistaken for a working filter.
func (p *nftPF) Enabled() (bool, error) {
	// nftables has no global switch: a loaded table is evaluated.
	return true, nil
}

func (p *nftPF) Hooked() error {
	out, _, err := p.do("", "-j", "list", "chain", "inet", NFTTable, "output")
	if err != nil {
		return err
	}
	if strings.Contains(out, `"hook": "output"`) || strings.Contains(out, `"hook":"output"`) {
		return nil
	}
	return errors.New("nft: the noctis output chain is not attached to the output hook")
}
