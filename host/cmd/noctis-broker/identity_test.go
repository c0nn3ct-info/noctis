package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

func TestBuildIDIsTwelveHexOfTheFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(p, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := buildID(p)
	if err != nil || got != "ba7816bf8f01" {
		t.Fatalf("buildID = %q (%v)", got, err)
	}
	if _, err := buildID(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing file has a build id")
	}
}

type statusOnly struct {
	privileged.Unsupported
	info privileged.StatusInfo
}

func (s statusOnly) Status() (privileged.StatusInfo, error) { return s.info, nil }

func TestStampedStatusCarriesIdentity(t *testing.T) {
	inner := statusOnly{info: privileged.StatusInfo{Scopes: []privileged.ScopeStatus{{Scope: "machine/tun"}}}}
	got, err := stamped{Effects: inner, version: "1.7.0", build: "ba7816bf8f01", bootNotice: "early"}.Status()
	if err != nil || got.BrokerVersion != "1.7.0" || got.BrokerBuild != "ba7816bf8f01" || got.BootNotice != "early" || len(got.Scopes) != 1 {
		t.Fatalf("status = %+v (%v)", got, err)
	}
}

func TestVersionFlag(t *testing.T) {
	var out, errw strings.Builder
	if err := run([]string{"--version"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^noctis-broker 0\.0\.0-dev [0-9a-f]{12}\n$`).MatchString(out.String()) {
		t.Errorf("--version printed %q", out.String())
	}
}
