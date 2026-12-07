package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"noctis/internal/backup"
	"noctis/internal/runtimefs"
	"noctis/internal/store"
)

// The exchange with the browser extension: a file out, a file in, and a
// preview before anything is written.

// ErrExists: the export target already exists. Overwriting a file that holds
// somebody's credentials is not a default.
var ErrExists = errors.New("the file already exists")

// absPath is a seam: filepath.Abs fails only when the working directory is
// gone, which a test cannot arrange on every platform.
var absPath = filepath.Abs

// ExportBackup renders the library as a noctis-backup. The bytes hold every
// credential the store has; the caller decides where they go.
func (a *App) ExportBackup() ([]byte, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	return backup.Export(st, a.now())
}

// WriteBackup exports to a file created private (0600) and never over an
// existing one unless asked. Returns the path written.
func (a *App) WriteBackup(path string, overwrite bool) (string, error) {
	if path == "" {
		path = backup.FileName(a.now())
	}
	data, err := a.ExportBackup()
	if err != nil {
		return "", err
	}
	abs, err := absPath(path)
	if err != nil {
		return "", err
	}
	if !overwrite {
		if _, err := os.Lstat(abs); err == nil {
			return "", fmt.Errorf("%w: %s", ErrExists, abs)
		}
	}
	if err := runtimefs.WriteAtomic(abs, data, runtimefs.FilePerm); err != nil {
		return "", err
	}
	return abs, nil
}

// ImportOptions are the import's choices.
type ImportOptions struct {
	backup.Options
	// Preview reports what would happen and writes nothing.
	Preview bool
}

// ImportResult is the preview, plus whether it was applied and at which
// revision.
type ImportResult struct {
	backup.Preview
	// Kind is "backup" or "profile".
	Kind     string `json:"kind"`
	Applied  bool   `json:"applied"`
	Revision uint64 `json:"revision,omitempty"`
}

// ImportBackup reads a backup or a single-profile file and merges it. The plan
// is made under the store lock against the state as it is at that moment, so
// what is applied is what the preview said for that state; a preview computed
// earlier is advice, not a contract.
func (a *App) ImportBackup(data []byte, opts ImportOptions) (*ImportResult, error) {
	parsed, err := backup.Parse(data)
	if err != nil {
		return nil, err
	}
	plan := func(st *store.State) *backup.Plan {
		if parsed.Profile != nil {
			return backup.NewProfilePlan(st, parsed.Profile, a.now())
		}
		return backup.NewPlan(st, parsed.Backup, opts.Options, a.now())
	}
	result := &ImportResult{Kind: "backup"}
	if parsed.Profile != nil {
		result.Kind = "profile"
	}
	if opts.Preview {
		st, err := a.Store.Read()
		if err != nil {
			return nil, err
		}
		result.Preview = plan(st).Preview
		return result, nil
	}
	final, err := a.Store.Update(0, func(st *store.State) error {
		p := plan(st)
		result.Preview = p.Preview
		p.Apply(st)
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.Applied, result.Revision = true, final.Revision
	return result, nil
}

// ErrNotAProfileFile: a file handed to profile import is not a single-profile
// file. A full backup goes through ImportBackup, not here.
var ErrNotAProfileFile = errors.New("not a routing-profile file")

// ExportProfile renders one profile as the extension's single-profile file. It
// carries no credentials, so unlike a full backup it is safe to write anywhere.
func (a *App) ExportProfile(ref string) (data []byte, name string, err error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, "", err
	}
	p, err := findProfile(st, ref)
	if err != nil {
		return nil, "", err
	}
	return backup.ExportProfile(p.Name, p.Routing), p.Name, nil
}

// ImportProfile reads a single-profile file and merges it, or previews it. A
// full backup file is refused; that is ImportBackup's job.
func (a *App) ImportProfile(data []byte, preview bool) (*ImportResult, error) {
	parsed, err := backup.Parse(data)
	if err != nil {
		return nil, err
	}
	if parsed.Profile == nil {
		return nil, ErrNotAProfileFile
	}
	return a.ImportBackup(data, ImportOptions{Preview: preview})
}

// WriteProfile writes one profile as a single-profile file, defaulting the name
// from the profile's own name and refusing to overwrite unless told.
func (a *App) WriteProfile(ref, path string, overwrite bool) (string, error) {
	data, name, err := a.ExportProfile(ref)
	if err != nil {
		return "", err
	}
	if path == "" {
		path = backup.ProfileFileName(name, a.now())
	}
	abs, err := absPath(path)
	if err != nil {
		return "", err
	}
	if !overwrite {
		if _, err := os.Lstat(abs); err == nil {
			return "", fmt.Errorf("%w: %s", ErrExists, abs)
		}
	}
	if err := runtimefs.WriteAtomic(abs, data, runtimefs.FilePerm); err != nil {
		return "", err
	}
	return abs, nil
}
