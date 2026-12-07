//go:build !windows

package tun

import (
	"os"

	"noctis/internal/runtimefs"
)

// readJournal is a bounded read: on unix the state directory's own check
// (root's, writable by nobody else) is what makes its files trusted.
func readJournal(path string) ([]byte, error) { return runtimefs.ReadLimited(path, maxSize) }

// prepareJournalFile has nothing to do on unix: a temp file is its creator's,
// and the broker that writes the journal is root.
func prepareJournalFile(*os.File) error { return nil }
