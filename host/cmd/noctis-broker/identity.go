package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"

	"noctis/internal/privileged"
)

// version is the release this binary belongs to, set at build time with
// -ldflags "-X main.version=1.2.3", the same value the CLI carries.
var version = "0.0.0-dev"

// buildID is the first twelve hex characters of a file's SHA-256: enough to
// tell two builds of one version apart, which a development version cannot.
func buildID(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// selfBuild is this binary's own build id, or "" when it cannot be read: the
// identity is a convenience for the client, never a reason to refuse to run.
var selfBuild = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	id, _ := buildID(exe)
	return id
}

// stamped answers a status with the service's identity added.
type stamped struct {
	privileged.Effects
	version, build string
	bootNotice     string // bootNetworkNotice at this start
}

func (s stamped) Status() (privileged.StatusInfo, error) {
	info, err := s.Effects.Status()
	info.BrokerVersion, info.BrokerBuild = s.version, s.build
	info.BootNotice = s.bootNotice
	return info, err
}
