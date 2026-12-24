// Package app is the service layer. Every command the CLI and the TUI can run
// is a method here, so the two surfaces cannot drift into different behaviour,
// different error codes or different JSON.
//
// Nothing in this package writes to a terminal or knows one exists. Callers
// render; the service answers in values.
package app

import (
	"sync"
	"time"

	"noctis/internal/core"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/runtimefs"
	"noctis/internal/store"
	"noctis/internal/subs"
	"noctis/internal/systemproxy"
)

// Version is the noctis version, set at build time with
// -ldflags "-X noctis/internal/app.Version=1.2.3".
var Version = "0.0.0-dev"

// App is one process's view of the machine: resolved directories and a string
// catalog. Cheap to construct and safe to share.
type App struct {
	Dirs  *runtimefs.Dirs
	Cat   *i18n.Catalog
	Store *store.Store
	// Subs fetches subscription URLs. Tests plant one that does not touch
	// the network.
	Subs Fetcher
	// SubsVia is the same through a running session's SOCKS listener.
	SubsVia func(socks string) Fetcher
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Cores is the machine the core lookups run against.
	Cores core.Env
	// SystemProxy is the mode-2 backend; nil means the real machine's.
	SystemProxy systemproxy.Backend
	// Broker is how mode 3 reaches the privileged component; nil means this
	// machine's own endpoint.
	Broker BrokerLink
	// Service is where the installed component is looked for besides its
	// socket; nil means this machine.
	Service ServiceProbe

	flightMu sync.Mutex
	inFlight map[string]bool

	// undoRemoved holds what the last RemoveServers took, so it can be put
	// back (§5.8). It lives for the process, which is the whole of a TUI
	// session and one command's worth of a CLI run — undo is a thing you do
	// because you just did the removal, not tomorrow.
	undoRemoved []*domain.Server

	// tunRun is this process's mode-3 session, for Retry and Restore to act on
	// (tunctl.go); nil when there is none. tunMu guards it and the session's
	// lease, which a Restore and the owner's own Stop can both reach for.
	tunMu  sync.Mutex
	tunRun *Running
	// tunReleased and tunReleaseErr are what the last mode-3 session's end
	// came to (TUNReleased), under tunMu.
	tunReleased   bool
	tunReleaseErr error
	// watchConn is the connection the TUN watch long-polls on. It is not the
	// lease's: a watch holds its connection for the whole wait, and a lease
	// connection that times out is one whose end the broker reads as the owner
	// leaving. watchMu serialises the watches; watchConnMu guards the pointer
	// alone, so a session's Stop can close the connection under a watch that
	// is still waiting on it.
	watchMu     sync.Mutex
	watchConnMu sync.Mutex
	watchConn   BrokerConn
	// reconnMu serialises lease reconnects, and the stops a restore asks on a
	// fresh connection, so neither acts on a lease the other is moving.
	reconnMu sync.Mutex
}

// Options configures Open. The zero value is the real machine.
type Options struct {
	Env    runtimefs.Env
	Cat    *i18n.Catalog
	Locale string
}

// Open resolves the directory roots and creates them.
func Open(opts Options) (*App, error) {
	env := opts.Env
	if env.Getenv == nil {
		env = runtimefs.OSEnv()
	}
	cat := opts.Cat
	if cat == nil {
		cat = i18n.Default
	}
	cat.Use(opts.Locale)
	dirs, err := runtimefs.Open(env)
	if err != nil {
		return nil, err
	}
	return &App{Dirs: dirs, Cat: cat, Store: store.Open(dirs.Data), Cores: core.OSEnv(),
		Subs: subs.NewClient(), SubsVia: func(socks string) Fetcher { return subs.NewClientVia(socks) }}, nil
}

// T renders a catalog message.
func (a *App) T(key string, args ...any) string { return a.Cat.T(key, args...) }

// Root is one directory root and what it is for.
type Root struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Description is already rendered in the active locale: JSON consumers get
	// a human string too, and the key is an implementation detail.
	Description string `json:"description"`
}

// Paths is the answer to "where does any of this live".
type Paths struct {
	Roots []Root `json:"roots"`
	// RunFellBack is true when the runtime root is not the one the platform
	// convention names. Reported rather than hidden: it changes when the
	// registry is cleared, which changes what a stale session record means.
	RunFellBack bool   `json:"runFellBack"`
	Note        string `json:"note,omitempty"`
}

// Paths reports the three directory roots.
func (a *App) Paths() Paths {
	p := Paths{
		Roots: []Root{
			{Name: a.T("paths.data"), Path: a.Dirs.Data, Description: a.T("paths.desc.data")},
			{Name: a.T("paths.state"), Path: a.Dirs.State, Description: a.T("paths.desc.state")},
			{Name: a.T("paths.run"), Path: a.Dirs.Run, Description: a.T("paths.desc.run")},
		},
		RunFellBack: a.Dirs.RunFellBack,
	}
	if p.RunFellBack {
		p.Note = a.T("paths.fellback")
	}
	return p
}
