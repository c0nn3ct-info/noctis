package tun

import (
	"context"
	"io"
	"os"
	"os/exec"
)

// nftCandidates are where distributions put nft: Debian/Ubuntu /usr/sbin, Arch /usr/bin.
var nftCandidates = []string{"/usr/sbin/nft", "/usr/bin/nft", "/sbin/nft"}

// realRunner is pf's runner seam on linux: there is no pfctl, so NewPF(nil) stays unsupported.
func realRunner() Runner { return nil }

// NFTRunner runs the first nft found in nftCandidates, or reports ErrNoNFT on every call.
func NFTRunner() Runner {
	path := firstExecutable(nftCandidates)
	if path == "" {
		return func(context.Context, string, ...string) (string, string, error) {
			return "", "", ErrNoNFT
		}
	}
	return execRunner(path)
}

// firstExecutable returns the first path that is a regular file with an
// executable bit set, or "" when there is none.
func firstExecutable(paths []string) string {
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// NFTMonitor starts `nft monitor` from the first nft in nftCandidates; ErrNoNFT when there is none.
func NFTMonitor() (io.ReadCloser, func() error, error) {
	path := firstExecutable(nftCandidates)
	if path == "" {
		return nil, nil, ErrNoNFT
	}
	cmd := exec.Command(path, "monitor")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return out, func() error {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil
	}, nil
}
