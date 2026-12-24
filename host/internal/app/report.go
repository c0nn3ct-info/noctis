package app

import (
	"context"
	"runtime"

	"noctis/internal/backup"
	"noctis/internal/journal"
	"noctis/internal/observe"
	"noctis/internal/store"
)

// A local, redacted problem report — what a maintainer needs to place a bug,
// and nothing that identifies the reporter. It is built from the typed model,
// not by stripping a rendered page: no share links, no device id, no
// credentials, no filesystem paths (which carry a username). The user reads it
// locally and pastes it; nothing is sent.

// Report is the whole bundle.
type Report struct {
	Version  string        `json:"version"`
	Platform string        `json:"platform"`
	Schemas  ReportSchemas `json:"schemas"`
	Cores    []ReportCore  `json:"cores"`
	// Preferred is the preferences' core; it is a setting, not a secret.
	Preferred   string      `json:"preferred"`
	SystemProxy ReportProxy `json:"systemProxy"`
	// Privileged is the mode-3 component's state. The endpoint is a system
	// path, so it identifies no one.
	Privileged PrivilegedStatus `json:"privileged"`
	Policy     ReportPolicy     `json:"policy"`
	Identity   ReportIdentity   `json:"identity"`
	Counts     ReportCounts     `json:"counts"`
	Sessions   []ReportSession  `json:"sessions"`
	// SessionProblems counts registry files that would not read, so a broken
	// record shows as a number without leaking its contents.
	SessionProblems int `json:"sessionProblems,omitempty"`
}

// ReportSchemas is the on-disk layout versions, so a maintainer knows what a
// mismatched build would read.
type ReportSchemas struct {
	Store    int `json:"store"`
	Backup   int `json:"backup"`
	Journal  int `json:"journal"`
	Registry int `json:"registry"`
}

// ReportCore is a core's presence and version, without its path.
type ReportCore struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ReportProxy is whether mode 2 is available and how, without the machine's
// current proxy values.
type ReportProxy struct {
	Supported bool   `json:"supported"`
	Backend   string `json:"backend,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ReportPolicy is the routing and interface policy, all of it from settings.
type ReportPolicy struct {
	DefaultMode   int    `json:"defaultMode"`
	Mode          string `json:"mode"`
	ActiveProfile bool   `json:"activeProfile"`
	BindInterface string `json:"bindInterface"`
	FetchRoute    string `json:"fetchRoute"`
	TUNIPv6       string `json:"tunIPv6,omitempty"`
	TUNLan        string `json:"tunLan,omitempty"`
}

// ReportIdentity says whether a device id exists and where it came from, never
// the id itself.
type ReportIdentity struct {
	Present bool   `json:"present"`
	Source  string `json:"source"`
}

// ReportCounts is the size of the library, not its contents.
type ReportCounts struct {
	Servers       int `json:"servers"`
	Unsupported   int `json:"unsupported"`
	Subscriptions int `json:"subscriptions"`
	Profiles      int `json:"profiles"`
}

// ReportSession is a live session stripped to what a maintainer can act on: no
// server name, no endpoints, no owner pid.
type ReportSession struct {
	SessionID string `json:"sessionID"`
	Surface   string `json:"surface"`
	Core      string `json:"core,omitempty"`
	Mode      int    `json:"mode"`
	Lifecycle string `json:"lifecycle"`
	Stale     bool   `json:"stale"`
}

// Report gathers the bundle. It reads the store, probes the installed cores and
// the system-proxy capability, and lists the sessions; it starts nothing and
// changes nothing.
func (a *App) Report(ctx context.Context) (*Report, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	rep := &Report{
		Version:  Version,
		Platform: runtime.GOOS + "-" + runtime.GOARCH,
		Schemas: ReportSchemas{
			Store: store.SchemaVersion, Backup: backup.Format,
			Journal: journal.Version, Registry: observe.SchemaMajor,
		},
		Preferred: st.Preferences.PreferredCore,
	}
	// Cores: presence and version, never the path — a core's path is under the
	// user's home and names them.
	if d, err := a.Doctor(ctx); err == nil {
		for _, c := range d.Cores {
			rep.Cores = append(rep.Cores, ReportCore{ID: string(c.ID), Available: c.Available, Version: c.Version, Error: c.Error})
		}
	}
	caps := a.proxyBackend().Capabilities(ctx)
	rep.SystemProxy = ReportProxy{Supported: caps.Supported, Backend: caps.Backend, Scope: caps.Scope, Reason: caps.Reason}
	rep.Privileged = a.PrivilegedComponent()
	rep.Policy = reportPolicy(st)
	rep.Identity = ReportIdentity{Present: st.Identity.ClientHWID != "", Source: st.Identity.Source}
	rep.Counts = reportCounts(st)
	rep.Sessions, rep.SessionProblems = reportSessions(a)
	return rep, nil
}

func reportPolicy(st *store.State) ReportPolicy {
	mode, _ := st.RoutingInForce()
	p := ReportPolicy{
		DefaultMode:   st.Preferences.DefaultMode,
		Mode:          string(mode),
		ActiveProfile: st.Routing.ActiveProfileID != "",
		BindInterface: orAutoStr(st.Preferences.BindInterface),
		FetchRoute:    orAutoStr(st.Preferences.FetchRoute),
		TUNIPv6:       st.Preferences.TUN.IPv6Policy,
		TUNLan:        st.Preferences.TUN.LANPolicy,
	}
	return p
}

func reportCounts(st *store.State) ReportCounts {
	c := ReportCounts{
		Subscriptions: len(st.Subscriptions),
		Profiles:      len(st.RoutingProfiles),
	}
	for _, s := range st.Servers {
		c.Servers++
		if len(s.Unsupported) > 0 {
			c.Unsupported++
		}
	}
	return c
}

func reportSessions(a *App) ([]ReportSession, int) {
	listing, err := a.Status()
	if err != nil || listing == nil {
		return nil, 0
	}
	out := make([]ReportSession, 0, len(listing.Entries))
	for _, e := range listing.Entries {
		out = append(out, ReportSession{
			SessionID: e.Record.SessionID, Surface: e.Record.Surface,
			Core: string(e.Record.Core.ID), Mode: e.Record.Mode,
			Lifecycle: e.Record.Lifecycle, Stale: !e.Alive,
		})
	}
	return out, len(listing.Problems)
}
