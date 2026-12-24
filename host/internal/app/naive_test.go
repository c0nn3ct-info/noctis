package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"noctis/internal/compile"
	"noctis/internal/testcore"
)

const (
	naiveLink      = "naive+https://user:pass@proxy.example.com:443?sni=front.example.com#Naive"
	noCronetText   = "NaïveProxy needs the cronet library next to sing-box. Reinstall noctis to get it."
	oldSingBoxText = "NaïveProxy needs sing-box 1.13 or newer"
	naiveMode3Text = "NaïveProxy does not run in system mode yet: the system install carries sing-box without the cronet library"
)

// coreOS is the system the cores are looked for as: linux, except on a Windows
// host, whose fake cores are .exe files that a search as another system does
// not find. cronetFile is the library's name there.
func coreOS() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return "linux"
}

func cronetFile() string {
	if coreOS() == "windows" {
		return "libcronet.dll"
	}
	return "libcronet.so"
}

func naiveApp(t *testing.T, goos string) (*App, string) {
	t.Helper()
	a, dir := upApp(t, "sing-box")
	a.Cores.GOOS = goos
	if _, err := a.AddServers([]string{naiveLink}); err != nil {
		t.Fatal(err)
	}
	return a, dir
}

// sing-box starts a naive outbound only with the cronet library beside it, and
// without it dies at launch with a line about a missing library. The session
// says what is missing and what to do, before anything starts.
func TestUpNaiveNeedsTheCronetLibrary(t *testing.T) {
	a, dir := naiveApp(t, coreOS())
	_, err := a.Up(context.Background(), UpInput{Ref: "Naive"})
	if err == nil || err.Error() != noCronetText {
		t.Fatalf("without the library: %v", err)
	}
	if !errors.Is(err, compile.ErrUnsupported) {
		t.Error("the refusal is not an unsupported-server error, so it would not exit with code 3")
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a refused start left a session: %+v", l.Entries)
	}

	if err := os.WriteFile(filepath.Join(dir, cronetFile()), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), UpInput{Ref: "Naive"})
	if err != nil {
		t.Fatalf("with the library: %v", err)
	}
	defer func() { r.Stop(context.Background()); <-r.Done() }()
	outbounds := configList(sessionConfig(t, a, r.ID), "outbounds")
	if outbounds[0]["type"] != "naive" || outbounds[0]["server"] != "proxy.example.com" {
		t.Errorf("outbound = %v", outbounds[0])
	}
}

func TestUpNaiveLibraryByOS(t *testing.T) {
	// macOS builds link cronet in; Windows names the library differently.
	if runtime.GOOS != "windows" {
		a, _ := naiveApp(t, "darwin")
		r, err := a.Up(context.Background(), UpInput{Ref: "Naive"})
		if err != nil {
			t.Fatalf("darwin: %v", err)
		}
		r.Stop(context.Background())
		<-r.Done()
	}

	a, dir := naiveApp(t, "windows")
	if err := os.WriteFile(filepath.Join(dir, "libcronet.so"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(context.Background(), UpInput{Ref: "Naive"}); err == nil || err.Error() != noCronetText {
		t.Errorf("windows with a .so: %v", err)
	}
}

// A server on another protocol never looks for the library.
func TestUpOtherProtocolsIgnoreCronet(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	a.Cores.GOOS = coreOS()
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	r.Stop(context.Background())
	<-r.Done()
}

// The system-mode install copies only the sing-box binary into its digest-checked
// directory, and a library loaded by that privileged process would sit outside
// the check. So mode 3 refuses naive, before the broker is asked anything and
// whether or not the library is there.
func TestModeThreeRefusesNaive(t *testing.T) {
	a, conn := mode3App(t)
	a.Cores.GOOS = coreOS()
	if _, err := a.AddServers([]string{naiveLink}); err != nil {
		t.Fatal(err)
	}
	for _, withLibrary := range []bool{false, true} {
		if withLibrary {
			if err := os.WriteFile(filepath.Join(a.Cores.InstallDirs[0], cronetFile()), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, err := a.Up(context.Background(), UpInput{Ref: "Naive", SystemMode: 3})
		if err == nil || err.Error() != naiveMode3Text {
			t.Errorf("library %v: %v", withLibrary, err)
		}
		if !errors.Is(err, compile.ErrUnsupported) {
			t.Errorf("library %v: not an unsupported-server error", withLibrary)
		}
		if got := conn.calls(); got != "" {
			t.Errorf("library %v: the refusal reached the broker: %s", withLibrary, got)
		}
	}
}

// sing-box 1.12 has no libcronet in its archive, and the answer that helps is
// the version, not a reinstall of the same old build. The extension orders it
// the same way.
func TestUpNaiveChecksTheVersionBeforeTheLibrary(t *testing.T) {
	a, dir := naiveApp(t, coreOS())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := testcore.Script(filepath.Join(dir, "sing-box"), "fake sing-box version 1.12.9", exe); err != nil {
		t.Fatal(err)
	}
	_, err = a.Up(context.Background(), UpInput{Ref: "Naive"})
	if err == nil || err.Error() != oldSingBoxText || !errors.Is(err, compile.ErrUnsupported) {
		t.Fatalf("1.12 without the library: %v", err)
	}
}
