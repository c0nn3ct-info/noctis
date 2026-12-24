package service

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"noctis/internal/runtimefs"
)

// Receipt is what an install did, so status, the next install and uninstall
// know it without guessing. It names no secret and is world-readable.
type Receipt struct {
	Version      string    `json:"version"`
	Build        string    `json:"build"`
	Dir          string    `json:"dir"`
	BrokerSHA256 string    `json:"brokerSha256"`
	CoreSHA256   string    `json:"coreSha256"`
	CoreVersion  string    `json:"coreVersion"`
	UID          int       `json:"uid,omitempty"`
	GID          int       `json:"gid"`
	GroupCreated bool      `json:"groupCreated"`
	Owners       Owners    `json:"owners"`
	Installed    time.Time `json:"installed"`
}

// LoadReceipt reads a receipt; none there is nil and no error.
func LoadReceipt(path string) (*Receipt, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Receipt
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Save writes the receipt whole or not at all.
func (r Receipt) Save(path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'), 0o644)
}

// writeAtomic writes a file beside its destination and renames it into place,
// so a reader sees the old file or the new one, never half of either.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return runtimefs.ReplaceFile(name, path)
}
