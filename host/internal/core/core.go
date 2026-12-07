// Package core knows the proxy engines as programs on disk: where a binary is,
// which version it reports, how it is launched and how its config is checked.
//
// Nothing here starts a tunnel or talks to a terminal. The engine package
// launches; this package answers the questions it asks first.
package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"noctis/internal/domain"
)

// Env is the machine the lookups run against. A seam: the tests describe a
// layout instead of building one.
type Env struct {
	GOOS   string
	Getenv func(string) string
	// InstallDirs are the directories the installers have put cores in, in
	// the order they are searched after the executable's own.
	InstallDirs []string
	Executable  func() (string, error)
	LookPath    func(string) (string, error)
	Stat        func(string) (os.FileInfo, error)
	// Run executes a binary and returns its combined output; the version
	// probe is the only caller.
	Run func(ctx context.Context, path string, args ...string) ([]byte, error)
}

// OSEnv is the real machine.
func OSEnv() Env {
	return Env{
		GOOS: runtime.GOOS, Getenv: os.Getenv, Executable: os.Executable, LookPath: exec.LookPath, Stat: os.Stat,
		InstallDirs: legacyInstallDirs(runtime.GOOS, os.Getenv),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, path, args...)
			// A killed probe must not hold the caller until its own children
			// let go of the pipe.
			cmd.WaitDelay = 200 * time.Millisecond
			return cmd.CombinedOutput()
		},
	}
}

// legacyInstallDirs are where the browser helper's installers put the cores:
// $XDG_DATA_HOME/noctis (default ~/.local/share/noctis) on Unix and
// %LOCALAPPDATA%\noctis on Windows. Read here so an existing installation
// serves noctis without a second copy (§3.3 migration/discovery contract).
func legacyInstallDirs(goos string, getenv func(string) string) []string {
	if goos == "windows" {
		if local := getenv("LOCALAPPDATA"); local != "" {
			return []string{filepath.Join(local, "noctis")}
		}
		return nil
	}
	if xdg := getenv("XDG_DATA_HOME"); xdg != "" {
		return []string{filepath.Join(xdg, "noctis")}
	}
	if home := getenv("HOME"); home != "" {
		return []string{filepath.Join(home, ".local", "share", "noctis")}
	}
	return nil
}

// binaries names each core's executable and the environment variable that
// overrides the lookup. mihomo has shipped under three names.
var binaries = map[domain.Core]struct {
	envVar string
	names  []string
}{
	domain.CoreSingBox: {"SINGBOX_BIN", []string{"sing-box"}},
	domain.CoreXray:    {"XRAY_BIN", []string{"xray"}},
	domain.CoreMihomo:  {"MIHOMO_BIN", []string{"mihomo", "clash-meta", "clash.meta"}},
}

// ErrNotFound: the core is not installed anywhere noctis looks.
var ErrNotFound = errors.New("core binary not found")

// Locate finds a core's binary: the environment override first, then beside
// this executable (and under embed/, where the installers put it), then on
// PATH. On Windows the installed file carries .exe and the executable's own
// directory is not on PATH, so both spellings are tried there.
func Locate(env Env, id domain.Core) (string, error) {
	b, ok := binaries[id]
	if !ok {
		return "", fmt.Errorf("unknown core %q", id)
	}
	if override := env.Getenv(b.envVar); override != "" {
		if fi, err := env.Stat(override); err == nil && !fi.IsDir() {
			return override, nil
		}
	}
	var dirs []string
	if exe, err := env.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, env.InstallDirs...)
	for _, dir := range dirs {
		for _, name := range b.names {
			for _, n := range nameVariants(name, env.GOOS) {
				for _, candidate := range []string{filepath.Join(dir, n), filepath.Join(dir, "embed", n)} {
					if fi, err := env.Stat(candidate); err == nil && !fi.IsDir() {
						return candidate, nil
					}
				}
			}
		}
	}
	for _, name := range b.names {
		if path, err := env.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: %s (set %s or place it beside noctis)", ErrNotFound, b.names[0], b.envVar)
}

func nameVariants(name, goos string) []string {
	if goos == "windows" {
		return []string{name, name + ".exe"}
	}
	return []string{name}
}

var semverRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// VersionTimeout bounds one probe. A cold first exec of a core binary
// (Gatekeeper on macOS, a scanner on Windows) can take seconds, and a loaded
// machine multiplies that.
var VersionTimeout = 6 * time.Second

// Version runs the binary's version command and reads the semver out of it.
// sing-box and xray say `version`; mihomo says `-v`.
func Version(ctx context.Context, env Env, id domain.Core, path string) (string, error) {
	args := []string{"version"}
	if id == domain.CoreMihomo {
		args = []string{"-v"}
	}
	ctx, cancel := context.WithTimeout(ctx, VersionTimeout)
	defer cancel()
	out, err := env.Run(ctx, path, args...)
	v := semverRe.FindString(string(out))
	if v == "" {
		if err != nil {
			return "", fmt.Errorf("%s: version probe failed: %w", id, err)
		}
		return "", fmt.Errorf("%s: no version in %q", id, strings.TrimSpace(string(out)))
	}
	return v, nil
}

// ConfigExt is the file extension a core's config carries.
func ConfigExt(id domain.Core) string {
	if id == domain.CoreMihomo {
		return "yaml"
	}
	return "json"
}

// RunArgs are the arguments that launch a core on a config. mihomo reads its
// geo databases out of the directory passed to -d.
func RunArgs(id domain.Core, cfgPath, dataDir string) []string {
	if id == domain.CoreMihomo {
		return []string{"-d", dataDir, "-f", cfgPath}
	}
	return []string{"run", "-c", cfgPath}
}

// CheckArgs are the arguments that validate a config without starting it.
func CheckArgs(id domain.Core, cfgPath, dataDir string) []string {
	switch id {
	case domain.CoreXray:
		return []string{"run", "-test", "-c", cfgPath}
	case domain.CoreMihomo:
		return []string{"-t", "-d", dataDir, "-f", cfgPath}
	default:
		return []string{"check", "-c", cfgPath}
	}
}

// Info is one core as found on this machine.
type Info struct {
	ID        domain.Core `json:"id"`
	Available bool        `json:"available"`
	Path      string      `json:"path,omitempty"`
	Version   string      `json:"version,omitempty"`
	// Error says why it is unavailable, or why its version is unknown.
	Error string `json:"error,omitempty"`
}

// Installed reports every core in priority order: located, and probed for a
// version concurrently within the context's deadline. A core whose probe fails
// is still available; the version is what is unknown, and the caller says so.
func Installed(ctx context.Context, env Env) []Info {
	out := make([]Info, len(domain.Cores))
	var wg sync.WaitGroup
	for i, id := range domain.Cores {
		out[i] = Info{ID: id}
		path, err := Locate(env, id)
		if err != nil {
			out[i].Error = err.Error()
			continue
		}
		out[i].Available, out[i].Path = true, path
		wg.Add(1)
		go func(i int, id domain.Core, path string) {
			defer wg.Done()
			v, err := Version(ctx, env, id, path)
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			out[i].Version = v
		}(i, id, path)
	}
	wg.Wait()
	return out
}
