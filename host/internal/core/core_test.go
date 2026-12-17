package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"noctis/internal/domain"
)

// fakeEnv is a machine described in a map: which files exist and what each
// binary prints. Its paths are unix paths; the lookups take a path in the
// host's form (Locate joins with the host's separator) by its slash form.
type fakeEnv struct {
	goos    string
	install []string
	env     map[string]string
	exe     string
	files   map[string]bool
	path    map[string]string
	outputs map[string]string
	runErr  error
	ran     []string
}

func (f *fakeEnv) Env() Env {
	return Env{
		GOOS:        f.goos,
		InstallDirs: f.install,
		Getenv:      func(k string) string { return f.env[k] },
		Executable: func() (string, error) {
			if f.exe == "" {
				return "", errors.New("no executable")
			}
			return f.exe, nil
		},
		LookPath: func(name string) (string, error) {
			if p, ok := f.path[name]; ok {
				return p, nil
			}
			return "", errors.New("not on PATH")
		},
		Stat: func(p string) (os.FileInfo, error) {
			for _, k := range []string{p, filepath.ToSlash(p)} {
				if f.files[k] {
					return fakeInfo{dir: false}, nil
				}
				if f.files[k+"/"] {
					return fakeInfo{dir: true}, nil
				}
			}
			return nil, os.ErrNotExist
		},
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			if _, ok := f.outputs[path]; !ok {
				path = filepath.ToSlash(path)
			}
			f.ran = append(f.ran, path+" "+strings.Join(args, " "))
			if f.runErr != nil {
				return []byte(f.outputs[path]), f.runErr
			}
			return []byte(f.outputs[path]), nil
		},
	}
}

type fakeInfo struct {
	os.FileInfo
	dir bool
}

func (i fakeInfo) IsDir() bool { return i.dir }

func TestLocateOrder(t *testing.T) {
	f := &fakeEnv{goos: "linux", env: map[string]string{}, exe: "/opt/noctis/noctis", files: map[string]bool{}, path: map[string]string{}}
	if _, err := Locate(f.Env(), domain.CoreSingBox); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "SINGBOX_BIN") {
		t.Errorf("nothing installed: %v", err)
	}
	f.path["sing-box"] = "/usr/bin/sing-box"
	if p, err := Locate(f.Env(), domain.CoreSingBox); err != nil || filepath.ToSlash(p) != "/usr/bin/sing-box" {
		t.Errorf("PATH: %q %v", p, err)
	}
	f.install = []string{"/home/u/.local/share/noctis"}
	f.files["/home/u/.local/share/noctis/sing-box"] = true
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/home/u/.local/share/noctis/sing-box" {
		t.Errorf("legacy install dir beats PATH: %q", p)
	}
	f.files["/opt/noctis/embed/sing-box"] = true
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/opt/noctis/embed/sing-box" {
		t.Errorf("embed beats the install dir: %q", p)
	}
	f.files["/opt/noctis/sing-box"] = true
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/opt/noctis/sing-box" {
		t.Errorf("beside beats embed: %q", p)
	}
	f.env["SINGBOX_BIN"] = "/custom/sb"
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/opt/noctis/sing-box" {
		t.Errorf("an override that does not exist is ignored: %q", p)
	}
	f.files["/custom/sb"] = true
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/custom/sb" {
		t.Errorf("override beats all: %q", p)
	}
	// A directory is not a binary.
	f.env["SINGBOX_BIN"] = "/custom/dir"
	f.files["/custom/dir/"] = true
	if p, _ := Locate(f.Env(), domain.CoreSingBox); filepath.ToSlash(p) != "/opt/noctis/sing-box" {
		t.Errorf("a directory override is ignored: %q", p)
	}
	if _, err := Locate(f.Env(), "other"); err == nil {
		t.Error("unknown core located")
	}
}

func TestLocateWindowsAndAliases(t *testing.T) {
	// Forward slashes, so the test reads the same on every host filesystem.
	f := &fakeEnv{goos: "windows", env: map[string]string{}, exe: "C:/noctis/noctis.exe", files: map[string]bool{}, path: map[string]string{}}
	f.files[filepath.Join("C:/noctis", "xray.exe")] = true
	if p, err := Locate(f.Env(), domain.CoreXray); err != nil || !strings.HasSuffix(p, "xray.exe") {
		t.Errorf("windows .exe: %q %v", p, err)
	}
	f.path["clash.meta"] = "/usr/bin/clash.meta"
	if p, err := Locate(f.Env(), domain.CoreMihomo); err != nil || p != "/usr/bin/clash.meta" {
		t.Errorf("mihomo alias: %q %v", p, err)
	}
	// No executable path at all: only PATH is searched.
	f.exe = ""
	if p, err := Locate(f.Env(), domain.CoreMihomo); err != nil || p != "/usr/bin/clash.meta" {
		t.Errorf("no exe: %q %v", p, err)
	}
}

func TestLegacyInstallDirs(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := legacyInstallDirs("linux", env(map[string]string{"XDG_DATA_HOME": "/xdg"})); len(got) != 1 || got[0] != filepath.Join("/xdg", "noctis") {
		t.Errorf("xdg: %v", got)
	}
	if got := legacyInstallDirs("darwin", env(map[string]string{"HOME": "/Users/u"})); len(got) != 1 || got[0] != filepath.Join("/Users/u", ".local", "share", "noctis") {
		t.Errorf("home: %v", got)
	}
	if got := legacyInstallDirs("linux", env(nil)); got != nil {
		t.Errorf("no home: %v", got)
	}
	if got := legacyInstallDirs("windows", env(map[string]string{"LOCALAPPDATA": `C:/Users/u/AppData/Local`})); len(got) != 1 || !strings.HasSuffix(got[0], "noctis") {
		t.Errorf("windows: %v", got)
	}
	if got := legacyInstallDirs("windows", env(nil)); got != nil {
		t.Errorf("windows without LOCALAPPDATA: %v", got)
	}
	if len(OSEnv().InstallDirs) == 0 && os.Getenv("HOME") != "" {
		t.Error("OSEnv has no install dirs")
	}
}

func TestVersion(t *testing.T) {
	f := &fakeEnv{goos: "linux", outputs: map[string]string{
		"/bin/sing-box": "sing-box version 1.13.21\n\nEnvironment: go1.25",
		"/bin/xray":     "Xray 26.3.27 (Xray, Penetrates Everything.)",
		"/bin/mihomo":   "Mihomo Meta v1.19.27 darwin arm64",
		"/bin/broken":   "no numbers here",
	}}
	ctx := context.Background()
	if v, err := Version(ctx, f.Env(), domain.CoreSingBox, "/bin/sing-box"); err != nil || v != "1.13.21" {
		t.Errorf("sing-box: %q %v", v, err)
	}
	if v, err := Version(ctx, f.Env(), domain.CoreXray, "/bin/xray"); err != nil || v != "26.3.27" {
		t.Errorf("xray: %q %v", v, err)
	}
	if v, err := Version(ctx, f.Env(), domain.CoreMihomo, "/bin/mihomo"); err != nil || v != "1.19.27" {
		t.Errorf("mihomo: %q %v", v, err)
	}
	if f.ran[2] != "/bin/mihomo -v" || f.ran[0] != "/bin/sing-box version" {
		t.Errorf("args: %v", f.ran)
	}
	if _, err := Version(ctx, f.Env(), domain.CoreSingBox, "/bin/broken"); err == nil || !strings.Contains(err.Error(), "no version") {
		t.Errorf("broken: %v", err)
	}
	f.runErr = errors.New("exec failed")
	if _, err := Version(ctx, f.Env(), domain.CoreSingBox, "/bin/broken"); err == nil || !strings.Contains(err.Error(), "exec failed") {
		t.Errorf("exec error: %v", err)
	}
	// A failing exec that still printed a version is a version.
	if v, err := Version(ctx, f.Env(), domain.CoreSingBox, "/bin/sing-box"); err != nil || v != "1.13.21" {
		t.Errorf("exit code with output: %q %v", v, err)
	}
}

func TestArgs(t *testing.T) {
	if got := RunArgs(domain.CoreSingBox, "c.json", "d"); strings.Join(got, " ") != "run -c c.json" {
		t.Errorf("sing-box run: %v", got)
	}
	if got := RunArgs(domain.CoreMihomo, "c.yaml", "d"); strings.Join(got, " ") != "-d d -f c.yaml" {
		t.Errorf("mihomo run: %v", got)
	}
	if got := CheckArgs(domain.CoreSingBox, "c.json", "d"); strings.Join(got, " ") != "check -c c.json" {
		t.Errorf("sing-box check: %v", got)
	}
	if got := CheckArgs(domain.CoreXray, "c.json", "d"); strings.Join(got, " ") != "run -test -c c.json" {
		t.Errorf("xray check: %v", got)
	}
	if got := CheckArgs(domain.CoreMihomo, "c.yaml", "d"); strings.Join(got, " ") != "-t -d d -f c.yaml" {
		t.Errorf("mihomo check: %v", got)
	}
	if ConfigExt(domain.CoreMihomo) != "yaml" || ConfigExt(domain.CoreXray) != "json" {
		t.Error("ConfigExt")
	}
}

func TestInstalled(t *testing.T) {
	f := &fakeEnv{goos: "linux", env: map[string]string{}, exe: "/opt/noctis/noctis", files: map[string]bool{"/opt/noctis/sing-box": true},
		path: map[string]string{"xray": "/usr/bin/xray"}, outputs: map[string]string{"/opt/noctis/sing-box": "sing-box version 1.13.21", "/usr/bin/xray": "garbage"}}
	got := Installed(context.Background(), f.Env())
	if len(got) != 3 || got[0].ID != domain.CoreSingBox || got[1].ID != domain.CoreXray || got[2].ID != domain.CoreMihomo {
		t.Fatalf("order: %+v", got)
	}
	if !got[0].Available || got[0].Version != "1.13.21" || filepath.ToSlash(got[0].Path) != "/opt/noctis/sing-box" || got[0].Error != "" {
		t.Errorf("sing-box: %+v", got[0])
	}
	// Available but the version is unknown, and it says so.
	if !got[1].Available || got[1].Version != "" || !strings.Contains(got[1].Error, "no version") {
		t.Errorf("xray: %+v", got[1])
	}
	if got[2].Available || !strings.Contains(got[2].Error, "not found") {
		t.Errorf("mihomo: %+v", got[2])
	}
}

// The real environment runs a real process: the version probe is bounded.
func TestOSEnvVersionProbeIsBounded(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	script := filepath.Join(t.TempDir(), "slow")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := VersionTimeout
	VersionTimeout = 100 * time.Millisecond
	start := time.Now()
	if _, err := Version(context.Background(), OSEnv(), domain.CoreSingBox, script); err == nil {
		t.Error("a hung probe should fail")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("the probe was not bounded")
	}
	VersionTimeout = old
	fast := filepath.Join(t.TempDir(), "fast")
	if err := os.WriteFile(fast, []byte("#!/bin/sh\necho 'fake 1.2.3'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if v, err := Version(context.Background(), OSEnv(), domain.CoreXray, fast); err != nil || v != "1.2.3" {
		t.Errorf("fast: %q %v", v, err)
	}
	env := OSEnv()
	if env.GOOS == "" || env.Getenv == nil || env.Executable == nil || env.LookPath == nil || env.Stat == nil {
		t.Error("OSEnv is incomplete")
	}
}

func TestCronetReady(t *testing.T) {
	cases := []struct {
		goos  string
		files map[string]bool
		want  bool
	}{
		{"darwin", nil, true},
		{"linux", map[string]bool{"/opt/noctis/libcronet.so": true}, true},
		{"linux", map[string]bool{"/opt/noctis/libcronet.dll": true}, false},
		{"windows", map[string]bool{"/opt/noctis/libcronet.dll": true}, true},
		{"windows", map[string]bool{"/opt/noctis/libcronet.so": true}, false},
		{"plan9", map[string]bool{"/opt/noctis/libcronet.so": true}, false},
	}
	for _, tc := range cases {
		f := &fakeEnv{goos: tc.goos, files: tc.files}
		if got := CronetReady(filepath.FromSlash("/opt/noctis/sing-box"), tc.goos, f.Env().Stat); got != tc.want {
			t.Errorf("%s %v: got %v, want %v", tc.goos, tc.files, got, tc.want)
		}
	}
}

// sing-box found through a PATH symlink has its library beside the real file,
// and a directory with the library's name is not the library.
func TestCronetReadyResolvesLinksAndWantsAFile(t *testing.T) {
	real, link := t.TempDir(), t.TempDir()
	bin := filepath.Join(real, "sing-box")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(link, "sing-box")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.WriteFile(filepath.Join(real, "libcronet.so"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !CronetReady(filepath.Join(link, "sing-box"), "linux", os.Stat) {
		t.Error("a symlinked sing-box lost its library")
	}
	// A dangling link falls back to the path as given.
	if CronetReady(filepath.Join(link, "gone"), "linux", os.Stat) {
		t.Error("a missing binary reads as ready")
	}
	dirOnly := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirOnly, "libcronet.so"), 0o755); err != nil {
		t.Fatal(err)
	}
	if CronetReady(filepath.Join(dirOnly, "sing-box"), "linux", os.Stat) {
		t.Error("a directory named libcronet.so counts as the library")
	}
}
