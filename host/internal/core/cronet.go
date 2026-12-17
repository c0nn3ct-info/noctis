package core

import (
	"os"
	"path/filepath"
)

// CronetReady reports whether a sing-box can start its naive outbound. The
// outbound runs on Chromium's network stack, which the Linux and Windows builds
// load from a library beside the binary and fail without ("cronet: library not
// found"); the macOS build has it linked in. Any other OS has no naive build.
//
// It looks for the file only. Whether the sing-box is new enough (1.13) is the
// caller's question, since it needs the version probe.
func CronetReady(singBoxPath, goos string, stat func(string) (os.FileInfo, error)) bool {
	var library string
	switch goos {
	case "darwin":
		return true
	case "linux":
		library = "libcronet.so"
	case "windows":
		library = "libcronet.dll"
	default:
		return false
	}
	// The library sits beside the real file: a sing-box found through a PATH
	// symlink has it next to its target, not next to the link.
	if resolved, err := filepath.EvalSymlinks(singBoxPath); err == nil {
		singBoxPath = resolved
	}
	fi, err := stat(filepath.Join(filepath.Dir(singBoxPath), library))
	return err == nil && !fi.IsDir()
}
