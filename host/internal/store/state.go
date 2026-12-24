// Package store owns store.json: the durable half of what noctis knows.
//
// What is *not* here matters as much as what is. No PIDs, no ports of a running
// session, no "connected", no traffic counters. Live state lives in the runtime
// registry and is rebuilt from the machine, never resurrected from a file — a
// store that remembers "connected" is a store that lies after a reboot.
package store

import (
	"noctis/internal/domain"
)

// SchemaVersion is the version this build writes. The extension's own
// `schemaVersion: 3` is a property of the exchange file, not of this store;
// they are separate numbers on purpose.
const SchemaVersion = 1

// State is the whole file.
type State struct {
	SchemaVersion int `json:"schemaVersion"`
	// Revision counts commits. A caller that read the store, thought about it
	// and now wants to write passes the revision it read; a TUI open beside a
	// CLI then loses neither edit silently.
	Revision uint64 `json:"revision"`

	Identity        Identity          `json:"identity"`
	Servers         []*domain.Server  `json:"servers"`
	Subscriptions   []*Subscription   `json:"subscriptions"`
	RoutingProfiles []*RoutingProfile `json:"routingProfiles"`
	Routing         Routing           `json:"routing"`
	Preferences     Preferences       `json:"preferences"`
	Selection       Selection         `json:"selection"`
	// KeptPorts are the listener ports picked once and used from then on, when
	// the preferences name none. They are this machine's, not the user's: a
	// backup does not carry them.
	KeptPorts Ports `json:"keptPorts"`
	// ExchangeMetadata carries the browser-only settings a backup round-trip
	// must not lose (accent, clipboard watch, WebRTC mitigation). Nothing here
	// changes what the CLI, the TUI or the network does.
	ExchangeMetadata map[string]any `json:"exchangeMetadata,omitempty"`
}

// Identity is the client identity a panel sees. Rotating it silently can cost
// the user their device slot, so every change is an explicit action (§3.9).
type Identity struct {
	ClientHWID string `json:"clientHwid,omitempty"`
	// Source distinguishes an identity we generated from one adopted out of a
	// backup, because only the second is another installation's.
	Source     string `json:"source"` // generated | adopted | none
	EnrolledAt int64  `json:"enrolledAt,omitempty"`
}

// SubscriptionError is the last failure, kept so the UI can say what went wrong
// without a fresh attempt.
type SubscriptionError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	At      int64  `json:"at"`
}

// Subscription is a remote list of servers.
type Subscription struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	// IntervalMs <= 0 turns automatic refresh off.
	IntervalMs   int64    `json:"intervalMs"`
	ServerIDs    []string `json:"serverIds"`
	ProfileTitle string   `json:"profileTitle,omitempty"`

	Usage   *domain.Usage   `json:"usage,omitempty"`
	Routing *domain.Routing `json:"routing,omitempty"`

	// Three timestamps, not one. "Last updated" that moves on a failed attempt
	// is how a subscription that has been broken for a week looks fresh.
	LastAttemptAt   int64              `json:"lastAttemptAt,omitempty"`
	LastSucceededAt int64              `json:"lastSucceededAt,omitempty"`
	LastError       *SubscriptionError `json:"lastError,omitempty"`
}

// RoutingProfile is a named rule set.
type RoutingProfile struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"` // imported | user | system
	// SourceSubscriptionID links a profile a subscription brought with it, so a
	// refresh can update the right one.
	SourceSubscriptionID string `json:"sourceSubscriptionId,omitempty"`
	// ForkedFromProfileID records that the user copied a profile to edit it.
	ForkedFromProfileID string         `json:"forkedFromProfileId,omitempty"`
	Routing             domain.Routing `json:"routing"`
	CreatedAt           int64          `json:"createdAt"`
	UpdatedAt           int64          `json:"updatedAt"`
}

// Routing is the active pick.
type Routing struct {
	Mode            domain.RoutingMode `json:"mode"`
	ActiveProfileID string             `json:"activeProfileId,omitempty"`
	// LastNonRulesMode is where clearing the active profile returns to.
	LastNonRulesMode domain.RoutingMode `json:"lastNonRulesMode,omitempty"`
	// LastProfileID is the way back after switching to global or direct;
	// ActiveProfileID cannot stand in for it, being cleared at that moment.
	LastProfileID string `json:"lastProfileId,omitempty"`
}

// Ports are the listener ports a session takes. Zero means "pick a free one",
// which is right for mode 0 and wrong for modes 2 and 3: a system setting
// points at a port, so those sessions hold theirs for the session's life.
type Ports struct {
	SOCKS int `json:"socks"`
	HTTP  int `json:"http"`
}

// TUNPolicy holds the two choices that change what TUN captures.
//
// strict_route is deliberately absent: it is computed by the qualified backend
// from the platform and the browser-coexistence requirement, not offered as an
// independent switch a user can turn on into a broken state.
type TUNPolicy struct {
	IPv6Policy string `json:"ipv6Policy,omitempty"` // proxy | block
	LANPolicy  string `json:"lanPolicy,omitempty"`  // respect-rules | bypass
}

// Preferences are the durable settings. Browser-only settings are not here;
// they survive a backup round-trip as ExchangeMetadata.
type Preferences struct {
	PreferredCore string `json:"preferredCore,omitempty"` // auto | sing-box | xray | mihomo
	BindInterface string `json:"bindInterface,omitempty"` // auto | none | <adapter name>

	// KeepServerOnSubscriptionDrop detaches a server the panel stopped
	// advertising instead of ending the connection, so a node that still
	// answers stays usable.
	KeepServerOnSubscriptionDrop bool `json:"keepServerOnSubscriptionDrop"`

	ShowLatency bool   `json:"showLatency"`
	SpeedUnit   string `json:"speedUnit,omitempty"` // bytes | bits
	Language    string `json:"language,omitempty"`

	Theme  string `json:"theme,omitempty"`  // auto | dark | light | mono | high-contrast
	Color  string `json:"color,omitempty"`  // auto | always | never
	Glyphs string `json:"glyphs,omitempty"` // unicode | ascii
	Mouse  bool   `json:"mouse"`
	Motion bool   `json:"motion"`

	// Clipboard allows the interface's y to copy a server's share link — which
	// carries its credentials — to the system clipboard (OSC 52). Off by
	// default: copying credentials is an explicit opt-in (§5.4).
	Clipboard bool `json:"clipboard"`

	// FetchRoute decides how subscription requests leave the machine. There is
	// no silent fallback to direct under a strict policy.
	FetchRoute  string `json:"fetchRoute,omitempty"` // auto | direct | tunnel
	DefaultMode int    `json:"defaultMode"`          // 0 | 2 | 3

	// NoConnectionCheck turns off the request the interface makes through the
	// server after connecting. It is stored as the refusal, so a store written
	// before it existed reads as the default: on.
	NoConnectionCheck bool `json:"noConnectionCheck,omitempty"`

	Ports Ports     `json:"ports"`
	TUN   TUNPolicy `json:"tun"`
}

// Selection is what the user picked, which is not the same as what is running.
// A running session is in the registry; this survives it.
type Selection struct {
	SelectedServerID string `json:"selectedServerId,omitempty"`
}

// NewState is a clean installation.
func NewState() *State {
	return &State{
		SchemaVersion:   SchemaVersion,
		Revision:        0,
		Identity:        Identity{Source: "none"},
		Servers:         []*domain.Server{},
		Subscriptions:   []*Subscription{},
		RoutingProfiles: []*RoutingProfile{},
		Routing:         Routing{Mode: domain.RoutingRules, LastNonRulesMode: domain.RoutingGlobal},
		Preferences: Preferences{
			PreferredCore:                "auto",
			BindInterface:                "auto",
			KeepServerOnSubscriptionDrop: true,
			ShowLatency:                  true,
			SpeedUnit:                    "bytes",
			Theme:                        "auto",
			Color:                        "auto",
			Glyphs:                       "unicode",
			Mouse:                        true,
			Motion:                       true,
			FetchRoute:                   "auto",
			DefaultMode:                  0,
		},
	}
}

// ServerByID finds a server, or nil.
func (s *State) ServerByID(id string) *domain.Server {
	for _, srv := range s.Servers {
		if srv.ID == id {
			return srv
		}
	}
	return nil
}

// SubscriptionByID finds a subscription, or nil.
func (s *State) SubscriptionByID(id string) *Subscription {
	for _, sub := range s.Subscriptions {
		if sub.ID == id {
			return sub
		}
	}
	return nil
}

// RoutingProfileByID finds a profile, or nil.
func (s *State) RoutingProfileByID(id string) *RoutingProfile {
	for _, p := range s.RoutingProfiles {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// RoutingInForce is the routing a session runs with when the command does not
// say: the stored mode and the profile in use, nil when there is none.
//
// Rules with no profile in use is global. It is how a store starts out, and what
// removing the subscription that brought the profile leaves behind; taken
// literally it sends everything direct, so the session comes up, says it is
// connected, and carries nothing. "direct" is there for whoever wants that. The
// store keeps "rules" all the same: it is what lets a profile the panel asks to
// have enabled take effect, and a mode the user picked is left alone.
func (s *State) RoutingInForce() (domain.RoutingMode, *RoutingProfile) {
	p := s.RoutingProfileByID(s.Routing.ActiveProfileID)
	if s.Routing.Mode == domain.RoutingRules && p == nil {
		return domain.RoutingGlobal, nil
	}
	return s.Routing.Mode, p
}

// ServerByFingerprint finds a server that is the same tunnel as this one, which
// is how an import decides between adding and updating.
func (s *State) ServerByFingerprint(fingerprint string) *domain.Server {
	if fingerprint == "" {
		return nil
	}
	for _, srv := range s.Servers {
		if srv.Fingerprint == fingerprint {
			return srv
		}
	}
	return nil
}
