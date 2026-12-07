//go:build unix

package tun

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// pfTimeout bounds one pfctl call so a wedged filter cannot hang the broker.
var pfTimeout = 15 * time.Second

func execRunner(bin string) Runner {
	return func(ctx context.Context, stdin string, args ...string) (string, string, error) {
		ctx, cancel := context.WithTimeout(ctx, pfTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		if runtime.GOOS == "linux" {
			// nft, ip and resolvectl localize their errors, and callers match
			// the English text.
			cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=C")
		}
		cmd.Stdin = strings.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
}
