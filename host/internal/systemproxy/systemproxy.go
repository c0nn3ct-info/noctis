// Package systemproxy is mode 2: the machine's own proxy settings, read,
// changed and put back (§4.3). It is a contract — baseline, prepare, apply,
// verify, compare-and-restore — over a per-OS backend, and it answers in typed
// state, never a bare "on".
//
// Nothing here decides when to apply or owns a lease; that is the session's and
// the broker's job. This package reads and writes the settings and says what it
// found, so a caller can journal every step (§3.4) and put the machine back the
// way it was.
package systemproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// Proxy is one proxy endpoint the OS stores: where it points and whether it is
// on. Absent and off look different on purpose — restoring "off" is not the
// same as restoring "off, pointing at what it used to".
type Proxy struct {
	Server  string `json:"server,omitempty"`
	Port    int    `json:"port,omitempty"`
	Enabled bool   `json:"enabled"`
}

// Service is one network service's full proxy state: the three proxies, the
// auto-config URL and its switch, auto-discovery, and the bypass list. Every
// key noctis might touch is here, so a restore can put back exactly what was
// there and leave the rest alone.
type Service struct {
	// Name is the service as the OS names it (macOS: "Wi-Fi"); ID is a stable
	// identifier where the OS has one, so a rename does not orphan a baseline.
	Name string `json:"name"`
	ID   string `json:"id,omitempty"`

	Web       Proxy `json:"web"`
	SecureWeb Proxy `json:"secureWeb"`
	SOCKS     Proxy `json:"socks"`

	PACURL        string `json:"pacUrl,omitempty"`
	PACEnabled    bool   `json:"pacEnabled"`
	AutoDiscovery bool   `json:"autoDiscovery"`

	Bypass []string `json:"bypass,omitempty"`

	// Native is the backend's own encoding of the settings, written back verbatim
	// on restore. Backends that do not need it leave it empty.
	Native string `json:"native,omitempty"`
}

// Baseline is the whole machine's proxy state at one moment, service by
// service, in the order the OS contacts them.
type Baseline struct {
	Services []Service `json:"services"`
}

// Capabilities says what this machine's backend can do, so a caller refuses
// before it mutates rather than halfway through.
type Capabilities struct {
	// Supported is false on an OS or desktop noctis does not drive; Reason
	// says which.
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
	// Backend names the mechanism (macOS: "networksetup").
	Backend string `json:"backend"`
	// Scope names what a change covers, for the preview: on macOS the network
	// services, machine-wide.
	Scope string `json:"scope,omitempty"`
	// PerUser is true where the settings belong to one login session rather
	// than to the machine — GNOME's are the session's own. It is not a detail
	// for the preview: a service running as root would read and write its own
	// session's settings, not the user's, and would report success having
	// changed nothing the user can see. Code that runs elevated has to refuse
	// such a backend rather than drive it.
	PerUser bool `json:"perUser,omitempty"`
}

// Intent is what a session wants the machine pointed at: an HTTP CONNECT
// listener the OS proxy settings can use. macOS and Windows proxy settings
// speak HTTP, not SOCKS, so this is the HTTP endpoint (§3.7).
type Intent struct {
	HTTPHost string
	HTTPPort int
	// ExtraBypass is added to each service's existing bypass list; loopback is
	// always added.
	ExtraBypass []string
}

// Backend is one OS's mode-2 implementation.
type Backend interface {
	// Capabilities reports whether this machine can be driven, without
	// changing anything.
	Capabilities(ctx context.Context) Capabilities
	// ReadBaseline reads the current settings of every in-scope service.
	ReadBaseline(ctx context.Context) (*Baseline, error)
	// Desired is what Apply would write for an intent over a baseline: the
	// services and their new state, so a caller can journal before-and-after
	// per key before a single write.
	Desired(baseline *Baseline, intent Intent) []Service
	// ApplyService writes one service's proxy state and reads it back, so a
	// journal step is verified against the OS, not against an API's word.
	ApplyService(ctx context.Context, want Service) (Service, error)
	// ReadService reads one service's current state, for compare-and-restore.
	ReadService(ctx context.Context, name string) (Service, error)
	// RestoreService writes one service back to a baseline state.
	RestoreService(ctx context.Context, want Service) (Service, error)
}

// Errors a caller tells apart.
var (
	// ErrUnsupported: this OS or desktop is not driven. Refuse before the
	// first mutation, and offer modes 0 and 1 instead.
	ErrUnsupported = errors.New("system proxy is not supported on this machine")
	// ErrConflict: a value changed under us — the user, an MDM, another
	// client. Not overwritten (§3.4).
	ErrConflict = errors.New("a proxy setting was changed by something else")
	// ErrNotRestorable: a baseline cannot be put back as it was — an
	// authenticated proxy whose credential the getter does not return. Refused
	// before the first mutation.
	ErrNotRestorable = errors.New("the current proxy settings cannot be fully restored")
)

// New returns the backend for this machine.
func New() Backend { return newBackend(runtime.GOOS) }

// newBackend is a seam: a test drives the macOS backend on any host by naming
// the OS, and the unsupported path by naming another.
func newBackend(goos string) Backend {
	switch goos {
	case "darwin":
		return &macBackend{run: defaultRunner}
	case "windows":
		return newWindowsBackend()
	case "linux":
		return &linuxBackend{run: defaultGSettings, dconf: func() bool { return hasDconf(os.Getenv, filepath.Glob) }}
	default:
		return unsupported{goos: goos}
	}
}

// unsupported reports why an OS cannot drive the system proxy.
type unsupported struct{ goos string }

func (u unsupported) Capabilities(context.Context) Capabilities {
	return Capabilities{Supported: false, Reason: "mode 2 is not implemented on " + u.goos + " yet; use mode 0 or `noctis run`"}
}
func (u unsupported) ReadBaseline(context.Context) (*Baseline, error) { return nil, ErrUnsupported }
func (u unsupported) Desired(*Baseline, Intent) []Service             { return nil }
func (u unsupported) ApplyService(context.Context, Service) (Service, error) {
	return Service{}, ErrUnsupported
}
func (u unsupported) ReadService(context.Context, string) (Service, error) {
	return Service{}, ErrUnsupported
}
func (u unsupported) RestoreService(context.Context, Service) (Service, error) {
	return Service{}, ErrUnsupported
}
