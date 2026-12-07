package app

import (
	"errors"
	"fmt"
	"strings"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/store"
)

// CompileInput is what `noctis compile` takes: which server, on which core, in
// which schema, with which routing.
type CompileInput struct {
	Ref string
	// Core is empty for "the one the preferences and the server pick".
	Core domain.Core
	// Legacy asks for the pre-1.12 sing-box schema.
	Legacy bool
	// Mode and Profile override the store's routing pick; empty keeps it.
	Mode    domain.RoutingMode
	Profile string
	// Ports for the listeners. sing-box and mihomo get one mixed endpoint;
	// xray gets a socks and an http one.
	Port     int
	HTTPPort int
	// IncludeSecrets builds from the real server; otherwise from a redacted
	// copy, so the output can be pasted into a bug report.
	IncludeSecrets bool
	BindInterface  string
}

// CompileResult is the config and what was decided to produce it.
type CompileResult struct {
	Server  string             `json:"server"`
	Core    domain.Core        `json:"core"`
	Variant compile.Variant    `json:"variant"`
	Format  string             `json:"format"`
	Mode    domain.RoutingMode `json:"mode"`
	Profile string             `json:"profile,omitempty"`
	Digest  string             `json:"digest"`
	// Redacted says the credentials in Config are placeholders.
	Redacted  bool               `json:"redacted"`
	Endpoints []compile.Endpoint `json:"endpoints"`
	Warnings  []string           `json:"warnings,omitempty"`
	Config    string             `json:"config"`
}

// ErrNoCore: no core at all can run the server.
var ErrNoCore = errors.New("no core can run this server")

// resolveProfile finds a routing profile by id, id prefix or exact name.
func resolveProfile(st *store.State, ref string) (*store.RoutingProfile, error) {
	if p := st.RoutingProfileByID(ref); p != nil {
		return p, nil
	}
	var matches []*store.RoutingProfile
	for _, p := range st.RoutingProfiles {
		if p.Name == ref || (len(ref) >= 4 && strings.HasPrefix(p.ID, ref)) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: no routing profile is called %q", ErrNoMatch, ref)
	case 1:
		return matches[0], nil
	default:
		return nil, fmt.Errorf("%w: %d routing profiles are called %q", ErrAmbiguous, len(matches), ref)
	}
}

// Compile builds the config the session would run for a server, without
// running anything. The core defaults to what the preferences and the server's
// features pick, with every core treated as installed: this is the question
// "what would noctis emit", not "what is on this machine".
func (a *App) Compile(in CompileInput) (*CompileResult, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	s, err := resolve(st, in.Ref)
	if err != nil {
		return nil, err
	}
	core := in.Core
	if core == "" {
		picked, ok := domain.SelectCore(s, domain.Core(st.Preferences.PreferredCore), domain.Cores)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoCore, strings.Join(s.Unsupported, "; "))
		}
		core = picked
	}
	mode := st.Routing.Mode
	if in.Mode != "" {
		mode = in.Mode
	}
	var routing *domain.Routing
	profileName := ""
	switch {
	case in.Profile != "":
		p, err := resolveProfile(st, in.Profile)
		if err != nil {
			return nil, err
		}
		routing, profileName = &p.Routing, p.Name
		if in.Mode == "" {
			mode = domain.RoutingRules
		}
	case st.Routing.ActiveProfileID != "":
		if p := st.RoutingProfileByID(st.Routing.ActiveProfileID); p != nil {
			routing, profileName = &p.Routing, p.Name
		}
	}

	port := in.Port
	if port == 0 {
		port = 1080
	}
	httpPort := in.HTTPPort
	if httpPort == 0 {
		httpPort = port + 1
	}
	var endpoints []compile.Endpoint
	if core == domain.CoreXray {
		endpoints = []compile.Endpoint{
			{Tag: "socks-in", Kind: compile.EndpointSOCKS, Port: port},
			{Tag: "http-in", Kind: compile.EndpointHTTP, Port: httpPort},
		}
	} else {
		endpoints = []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Port: port}}
	}
	version := ""
	if core == domain.CoreSingBox {
		// The schema is chosen by the flag here; the session chooses it by
		// the version the binary reports.
		version = "1.13.0"
		if in.Legacy {
			version = "1.11.0"
		}
	}
	subject := s
	if !in.IncludeSecrets {
		subject = domain.Redact(s)
	}
	res, err := compile.Build(subject, compile.Options{
		Core: core, CoreVersion: version, Endpoints: endpoints, Mode: mode, Routing: routing,
		BindInterface: in.BindInterface,
	})
	if err != nil {
		return nil, err
	}
	return &CompileResult{
		Server: s.Name, Core: res.Core, Variant: res.Variant, Format: res.Format, Mode: mode, Profile: profileName,
		Digest: res.Digest, Redacted: !in.IncludeSecrets, Endpoints: res.Endpoints, Warnings: res.Warnings,
		Config: string(res.Config),
	}, nil
}
