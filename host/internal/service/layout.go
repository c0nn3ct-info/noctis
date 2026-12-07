// Package service places, inspects and removes the privileged component as the
// machine's own service. Everything it does to the machine goes through a
// System (the commands) and a Layout (the paths), so the whole of it runs in a
// test against a scratch root and a scripted command table; only the binaries
// that call it touch the real machine.
//
// macOS, Linux and Windows are laid out: the three systems mode 3 runs on. A
// service with nothing to do is not installed elsewhere.
package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"noctis/internal/privileged"
)

// ErrUnsupportedSystem is an OS the privileged component has no layout for.
var ErrUnsupportedSystem = errors.New("the privileged component is not available on this system")

// Label is the name launchd knows the service by.
const Label = "info.c0nn3ct.noctis.broker"

// Layout is every path the service occupies. Root is prefixed to all of them,
// "" on a real machine; SkipOwnerCheck turns off the root-ownership checks a
// scratch root cannot pass.
type Layout struct {
	Root           string
	Libexec        string // root-owned home of the version directories
	Receipt        string // install.json, world-readable
	Plist          string // the service definition: a LaunchDaemon plist, or a systemd unit; "" where the service manager holds it (Windows' SCM)
	Newsyslog      string // the log's rotation rule; "" where the log is the system's own
	NetworkdDropIn string // systemd-networkd's drop-in that keeps the capture's routing rules; "" where there is no networkd
	State          string // the service's journal directory
	Endpoint       string // the socket
	// RunDir is the socket's directory on unix. systemd removes it when the
	// service stops, launchd leaves it; either way the uninstall's recovery
	// runs the broker once more, which makes it (and on linux the capture
	// directory in it) again, and the uninstall then removes it. "" where the
	// endpoint is a pipe.
	RunDir string
	Log    string // the service's own log; "" under journald
	Exe    string // the executables' suffix: ".exe" on Windows
	// MoveAside moves an untrusted Libexec or State out of the way and makes
	// it afresh, where the system lets a user create it before the first
	// install (Windows' ProgramData does); elsewhere one is refused.
	MoveAside      bool
	SkipOwnerCheck bool
}

// DarwinLayout is macOS's layout under root.
func DarwinLayout(root string) Layout {
	// The system paths carry a test binary's moved root already; "" here means
	// that root, and the layout is rebuilt under whichever root it is given.
	sys := privileged.SystemRoot()
	if root == "" {
		root = sys
	}
	at := func(p string) string {
		p = strings.TrimPrefix(p, sys)
		if root == "" {
			return p
		}
		return filepath.Join(root, p)
	}
	libexec := at("/usr/local/libexec/noctis")
	return Layout{
		Root:      root,
		Libexec:   libexec,
		Receipt:   filepath.Join(libexec, "install.json"),
		Plist:     at("/Library/LaunchDaemons/" + Label + ".plist"),
		Newsyslog: at("/etc/newsyslog.d/noctis-broker.conf"),
		State:     at(privileged.SystemStateDir("darwin", func(string) string { return "" })),
		Endpoint:  at(privileged.DefaultEndpoint("darwin")),
		RunDir:    filepath.Dir(at(privileged.DefaultEndpoint("darwin"))),
		Log:       at("/var/log/noctis-broker.log"),
	}
}

// LinuxLayout is Linux's layout under root: a systemd unit, and journald for the log.
func LinuxLayout(root string) Layout {
	sys := privileged.SystemRoot()
	if root == "" {
		root = sys
	}
	at := func(p string) string {
		p = strings.TrimPrefix(p, sys)
		if root == "" {
			return p
		}
		return filepath.Join(root, p)
	}
	libexec := at("/usr/local/libexec/noctis")
	return Layout{
		Root:     root,
		Libexec:  libexec,
		Receipt:  filepath.Join(libexec, "install.json"),
		Plist:    at("/etc/systemd/system/" + Label + ".service"),
		State:    at(privileged.SystemStateDir("linux", func(string) string { return "" })),
		Endpoint: at(privileged.DefaultEndpoint("linux")),
		RunDir:   filepath.Dir(at(privileged.DefaultEndpoint("linux"))),

		NetworkdDropIn: at(privileged.NetworkdDropIn),
	}
}

// WindowsLayout is Windows' layout under root: the binaries under Program
// Files, the journal under ProgramData, the definition in the SCM and the
// endpoint a named pipe, which lives in no directory and so never moves with
// root. On a real machine (root "") the two directories follow the system's
// own %ProgramFiles% and %ProgramData%; under a root they are laid out below
// it as on a stock C:, so a test never touches the machine's.
func WindowsLayout(root string) Layout {
	if root == "" {
		root = privileged.SystemRoot()
	}
	// Joined with a backslash, not filepath.Join, so the machine's own paths
	// read the same from any host (UnblockCommandFor names one).
	libexec := windowsLibexec(os.Getenv)
	receipt := libexec + `\install.json`
	state := privileged.SystemStateDir("windows", os.Getenv)
	if root != "" {
		libexec = filepath.Join(root, "Program Files", "Noctis")
		receipt = filepath.Join(libexec, "install.json")
		state = filepath.Join(root, "ProgramData", "Noctis")
	}
	return Layout{
		Root:      root,
		Libexec:   libexec,
		Receipt:   receipt,
		State:     state,
		Endpoint:  privileged.DefaultEndpoint("windows"),
		Exe:       ".exe",
		MoveAside: true,
	}
}

// windowsLibexec is %ProgramFiles%\Noctis, under C:\Program Files when the
// environment does not say. A native 64-bit process reads the 64-bit
// directory there.
func windowsLibexec(getenv func(string) string) string {
	base := getenv("ProgramFiles")
	if base == "" {
		base = `C:\Program Files`
	}
	return base + `\Noctis`
}

// LayoutFor is the layout of the named OS (a runtime.GOOS value) under root.
func LayoutFor(goos, root string) (Layout, error) {
	switch goos {
	case "darwin":
		return DarwinLayout(root), nil
	case "linux":
		return LinuxLayout(root), nil
	case "windows":
		return WindowsLayout(root), nil
	}
	return Layout{}, ErrUnsupportedSystem
}

// VersionDir is where one build lives. The build id is in the name so two
// builds of one version (every development build is 0.0.0-dev) never share it.
func (l Layout) VersionDir(version, build string) string {
	return filepath.Join(l.Libexec, version+"-"+build)
}

// BrokerIn and CoreIn are the two executables of a version directory.
func (l Layout) BrokerIn(dir string) string { return filepath.Join(dir, "noctis-broker"+l.Exe) }
func (l Layout) CoreIn(dir string) string   { return filepath.Join(dir, "sing-box"+l.Exe) }

// qualifiedCores are the capture-core versions mode 3 has been proved with.
var qualifiedCores = map[string]bool{"1.13.13": true}

// QualifiedCore reports whether a sing-box version may be installed as the
// capture core.
func QualifiedCore(version string) bool { return qualifiedCores[version] }
