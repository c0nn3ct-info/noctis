package service

import (
	"strconv"
	"testing"
)

func itoa(n int) string { return strconv.Itoa(n) }

const plistPath = "/Library/LaunchDaemons/info.c0nn3ct.noctis.broker.plist"

func TestReadPlistArgs(t *testing.T) {
	f := newFake()
	f.on("plutil -extract ProgramArguments json -o - "+plistPath,
		`["/usr/local/libexec/noctis/1.7.0-ba7816bf8f01/noctis-broker","--endpoint","/var/run/noctis/broker.sock","--state","/Library/Application Support/Noctis","--owner","501","--owner","502","--gateway-gid","380","--capture-core","/usr/local/libexec/noctis/1.7.0-ba7816bf8f01/sing-box","--capture-digest","ab"]`, nil)
	got, err := ReadPlistArgs(f, plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if got.Program != "/usr/local/libexec/noctis/1.7.0-ba7816bf8f01/noctis-broker" || got.State != "/Library/Application Support/Noctis" ||
		got.Endpoint != "/var/run/noctis/broker.sock" || len(got.Owners) != 2 || got.Owners[1] != "502" ||
		got.GID != 380 || got.Core != "/usr/local/libexec/noctis/1.7.0-ba7816bf8f01/sing-box" || got.Digest != "ab" {
		t.Fatalf("args = %+v", got)
	}
}

func TestReadPlistArgsWithoutTUN(t *testing.T) {
	f := newFake()
	f.on("plutil -extract ProgramArguments json -o - "+plistPath, `["/x/noctis-broker","--endpoint","/e","--state","/s","--owner","501"]`, nil)
	got, err := ReadPlistArgs(f, plistPath)
	if err != nil || got.GID != 0 || got.Core != "" || got.State != "/s" {
		t.Fatalf("args = %+v (%v)", got, err)
	}
}

func TestReadPlistArgsRefusesNonsense(t *testing.T) {
	for name, out := range map[string]string{
		"not json":   `nope`,
		"empty":      `[]`,
		"bad owner":  `["/x","--owner","me"]`,
		"bad gid":    `["/x","--gateway-gid","g"]`,
		"no value":   `["/x","--state"]`,
		"stray word": `["/x","stray"]`,
	} {
		f := newFake()
		f.on("plutil -extract ProgramArguments json -o - "+plistPath, out, nil)
		if _, err := ReadPlistArgs(f, plistPath); err == nil {
			t.Errorf("%s: read as fine", name)
		}
	}
	f := newFake()
	f.on("plutil -extract ProgramArguments json -o - "+plistPath, "", errNotFound)
	if _, err := ReadPlistArgs(f, plistPath); err == nil {
		t.Error("an unreadable plist read as fine")
	}
}
