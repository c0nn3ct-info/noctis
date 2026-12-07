package backup

import (
	"fmt"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
	"noctis/internal/uuid"
)

// Merging is two steps on purpose: a Plan says what would happen, in the words
// a preview shows, and Apply does exactly that. Nothing local is overwritten:
// a server already here by tunnel, a subscription by URL and a profile by name
// are left as they are and counted as unchanged. Ids the file brings are kept
// when they are free and remapped when they collide, and every reference —
// membership, subscription back-pointers, fork parents — follows the remap, so
// no dangling link survives the import.

// Options are the two choices an import offers beyond the merge itself.
type Options struct {
	// IncludeSettings applies the carried settings. Off by default: a merge
	// brings the data and leaves this installation's preferences alone.
	IncludeSettings bool
	// AdoptIdentity takes the file's device id even over one already here.
	// A panel keys its device slot on it, so this is never done silently.
	AdoptIdentity bool
}

// Counts is one collection's outcome.
type Counts struct {
	Added     int `json:"added"`
	Unchanged int `json:"unchanged"`
	Remapped  int `json:"remapped"`
	Invalid   int `json:"invalid"`
}

// Identity outcomes.
const (
	IdentityAbsent  = "absent"  // the file carries none
	IdentityKept    = "kept"    // this installation keeps its own
	IdentityApplied = "applied" // taken, because this installation had none
	IdentityAdopted = "adopted" // taken on the user's explicit word
)

// Preview is what an import would do, in the shape the CLI prints and the
// TUI shows before asking.
type Preview struct {
	Servers       Counts `json:"servers"`
	Subscriptions Counts `json:"subscriptions"`
	Profiles      Counts `json:"profiles"`

	AddedServers       []string `json:"addedServers,omitempty"`
	AddedSubscriptions []string `json:"addedSubscriptions,omitempty"`
	AddedProfiles      []string `json:"addedProfiles,omitempty"`

	Identity string `json:"identity"`
	// Settings lists the preference changes an import with IncludeSettings
	// makes, as "name: before → after". Metadata names the browser-only
	// settings carried along for the next export.
	Settings []string `json:"settings,omitempty"`
	Metadata []string `json:"metadata,omitempty"`
	// Selection names the server that becomes the pick when there was none.
	Selection string `json:"selection,omitempty"`
	// Lossy explains what the merge could not carry over as it was; Invalid
	// what the file held that did not read.
	Lossy   []string `json:"lossy,omitempty"`
	Invalid []string `json:"invalid,omitempty"`
	// Empty: the file has nothing to merge.
	Empty bool `json:"empty,omitempty"`
}

// Changes reports whether applying would alter the store.
func (p *Preview) Changes() bool {
	return p.Servers.Added+p.Subscriptions.Added+p.Profiles.Added > 0 ||
		p.Identity == IdentityApplied || p.Identity == IdentityAdopted ||
		len(p.Settings) > 0 || len(p.Metadata) > 0 || p.Selection != ""
}

// Plan is a Preview plus the concrete mutations behind it.
type Plan struct {
	Preview
	servers   []*domain.Server
	subs      []*store.Subscription
	profiles  []*store.RoutingProfile
	hwid      string
	prefs     []func(*store.Preferences)
	metadata  map[string]any
	selection string
	now       time.Time
}

// NewPlan decides what an import of f into st would do. Pure: st is read, not
// written.
func NewPlan(st *store.State, f *File, opts Options, now time.Time) *Plan {
	p := &Plan{now: now, metadata: map[string]any{}}
	p.Invalid = f.Invalid
	p.Servers.Invalid, p.Subscriptions.Invalid, p.Profiles.Invalid = f.InvalidCounts.Servers, f.InvalidCounts.Subscriptions, f.InvalidCounts.Profiles
	p.Empty = f.Empty()

	serverIDs := p.planServers(st, f)
	subIDs := p.planSubscriptions(st, f, serverIDs)
	p.planProfiles(st, f, subIDs)
	p.planIdentity(st, f, opts)
	p.planSettings(st, f, opts)
	if st.Selection.SelectedServerID == "" && len(p.servers) > 0 {
		p.selection, p.Selection = p.servers[0].ID, p.servers[0].Name
	}
	return p
}

// planServers keeps every tunnel once. Returns the map from the file's server
// ids to the ids they have here.
func (p *Plan) planServers(st *store.State, f *File) map[string]string {
	byFingerprint := map[string]*domain.Server{}
	used := map[string]bool{}
	for _, s := range st.Servers {
		byFingerprint[s.Fingerprint] = s
		used[s.ID] = true
	}
	ids := map[string]string{}
	for _, s := range f.Servers {
		if local := byFingerprint[s.Fingerprint]; local != nil {
			ids[s.ID] = local.ID
			p.Servers.Unchanged++
			continue
		}
		fileID := s.ID
		if used[s.ID] || !uuid.Valid(s.ID) {
			s.ID = uuid.New()
			p.Servers.Remapped++
		}
		ids[fileID] = s.ID
		used[s.ID] = true
		byFingerprint[s.Fingerprint] = s
		p.servers = append(p.servers, s)
		p.Servers.Added++
		p.AddedServers = append(p.AddedServers, s.Name)
	}
	return ids
}

// planSubscriptions matches by URL and points arriving memberships at the ids
// the servers have here.
func (p *Plan) planSubscriptions(st *store.State, f *File, serverIDs map[string]string) map[string]string {
	byURL := map[string]*store.Subscription{}
	used := map[string]bool{}
	for _, s := range st.Subscriptions {
		byURL[s.URL] = s
		used[s.ID] = true
	}
	ids := map[string]string{}
	for _, s := range f.Subscriptions {
		if local := byURL[s.URL]; local != nil {
			ids[s.ID] = local.ID
			p.Subscriptions.Unchanged++
			continue
		}
		fileID := s.ID
		if used[s.ID] || !uuid.Valid(s.ID) {
			s.ID = uuid.New()
			p.Subscriptions.Remapped++
		}
		ids[fileID] = s.ID
		used[s.ID] = true
		byURL[s.URL] = s
		members := make([]string, 0, len(s.ServerIDs))
		dropped := 0
		for _, id := range s.ServerIDs {
			if mapped, ok := serverIDs[id]; ok {
				members = append(members, mapped)
			} else {
				dropped++
			}
		}
		if dropped > 0 {
			p.Lossy = append(p.Lossy, fmt.Sprintf("subscription %q: %d server references are not in the file", s.Name, dropped))
		}
		s.ServerIDs = members
		if s.Routing != nil {
			s.Routing.SourceSubscriptionID = s.ID
		}
		p.subs = append(p.subs, s)
		p.Subscriptions.Added++
		p.AddedSubscriptions = append(p.AddedSubscriptions, s.Name)
	}
	return ids
}

// planProfiles matches by name. An imported profile whose subscription is not
// here becomes the user's own: without the link it would look synced to a
// subscription this installation cannot refresh.
func (p *Plan) planProfiles(st *store.State, f *File, subIDs map[string]string) {
	byName := map[string]*store.RoutingProfile{}
	used := map[string]bool{}
	importedFor := map[string]bool{}
	for _, pr := range st.RoutingProfiles {
		byName[pr.Name] = pr
		used[pr.ID] = true
		if pr.Source == "imported" {
			importedFor[pr.SourceSubscriptionID] = true
		}
	}
	// Two passes: ids first, so a fork can point at a parent that comes
	// later in the file.
	ids := map[string]string{}
	var fresh []*store.RoutingProfile
	for _, pr := range f.Profiles {
		if local := byName[pr.Name]; local != nil {
			ids[pr.ID] = local.ID
			p.Profiles.Unchanged++
			continue
		}
		fileID := pr.ID
		if used[pr.ID] || !uuid.Valid(pr.ID) {
			pr.ID = uuid.New()
			p.Profiles.Remapped++
		}
		ids[fileID] = pr.ID
		used[pr.ID] = true
		byName[pr.Name] = pr
		fresh = append(fresh, pr)
	}
	for _, pr := range fresh {
		if pr.SourceSubscriptionID != "" {
			mapped, ok := subIDs[pr.SourceSubscriptionID]
			if ok && pr.Source == "imported" && importedFor[mapped] {
				ok = false
				p.Lossy = append(p.Lossy, fmt.Sprintf("routing profile %q: its subscription already maintains a profile here; kept as your own", pr.Name))
			} else if !ok {
				p.Lossy = append(p.Lossy, fmt.Sprintf("routing profile %q: its subscription is not here; kept as your own", pr.Name))
			}
			if ok {
				pr.SourceSubscriptionID = mapped
				if pr.Source == "imported" {
					importedFor[mapped] = true
				}
			} else {
				pr.Source, pr.SourceSubscriptionID = "user", ""
			}
		}
		pr.Routing.SourceSubscriptionID = pr.SourceSubscriptionID
		if pr.ForkedFromProfileID != "" {
			if mapped, ok := ids[pr.ForkedFromProfileID]; ok {
				pr.ForkedFromProfileID = mapped
			} else if st.RoutingProfileByID(pr.ForkedFromProfileID) == nil {
				pr.ForkedFromProfileID = ""
			}
		}
		p.profiles = append(p.profiles, pr)
		p.Profiles.Added++
		p.AddedProfiles = append(p.AddedProfiles, pr.Name)
	}
}

// planIdentity: kept by default, taken by an installation that has none, or
// adopted on the user's explicit word.
func (p *Plan) planIdentity(st *store.State, f *File, opts Options) {
	switch {
	case f.ClientHWID == "":
		p.Identity = IdentityAbsent
	case st.Identity.ClientHWID == f.ClientHWID:
		p.Identity = IdentityKept
	case opts.AdoptIdentity:
		p.hwid, p.Identity = f.ClientHWID, IdentityAdopted
	case st.Identity.ClientHWID == "":
		p.hwid, p.Identity = f.ClientHWID, IdentityApplied
	default:
		p.Identity = IdentityKept
	}
}

// planSettings translates the carried settings. Browser-only ones are kept
// as metadata for the next export whether or not settings are applied.
func (p *Plan) planSettings(st *store.State, f *File, opts Options) {
	for _, k := range []string{"accent", "webrtcLeakMitigation", "clipboardWatch"} {
		if v, ok := f.Settings[k]; ok && fmt.Sprint(st.ExchangeMetadata[k]) != fmt.Sprint(v) {
			p.metadata[k] = v
			p.Metadata = append(p.Metadata, k)
		}
	}
	if !opts.IncludeSettings {
		return
	}
	prefs := &st.Preferences
	change := func(name, before, after string, apply func(*store.Preferences)) {
		if before == after {
			return
		}
		p.Settings = append(p.Settings, fmt.Sprintf("%s: %s → %s", name, before, after))
		p.prefs = append(p.prefs, apply)
	}
	if v, ok := f.Settings["theme"].(string); ok {
		if v == "light" || v == "dark" {
			change("theme", prefs.Theme, v, func(pr *store.Preferences) { pr.Theme = v })
		} else {
			p.Lossy = append(p.Lossy, fmt.Sprintf("theme %q has no terminal equivalent; kept %q", v, prefs.Theme))
		}
	}
	if v, ok := f.Settings["language"].(string); ok {
		if v == "auto" {
			v = ""
		}
		change("language", orAuto(prefs.Language), orAuto(v), func(pr *store.Preferences) { pr.Language = v })
	}
	if v, ok := f.Settings["preferredCore"].(string); ok {
		change("preferredCore", prefs.PreferredCore, v, func(pr *store.Preferences) { pr.PreferredCore = v })
	}
	if v, ok := f.Settings["speedUnit"].(string); ok {
		change("speedUnit", prefs.SpeedUnit, v, func(pr *store.Preferences) { pr.SpeedUnit = v })
	}
	if v, ok := f.Settings["showLatency"].(bool); ok {
		change("showLatency", fmt.Sprint(prefs.ShowLatency), fmt.Sprint(v), func(pr *store.Preferences) { pr.ShowLatency = v })
	}
	if v, ok := f.Settings["keepServerOnSubscriptionDrop"].(bool); ok {
		change("keepServerOnSubscriptionDrop", fmt.Sprint(prefs.KeepServerOnSubscriptionDrop), fmt.Sprint(v),
			func(pr *store.Preferences) { pr.KeepServerOnSubscriptionDrop = v })
	}
}

func orAuto(v string) string {
	if v == "" {
		return "auto"
	}
	return v
}

// Apply performs the plan on the state it was made for. Under the store lock
// the caller re-plans against the current state rather than reusing an old
// plan, so this never sees a state other than its own.
func (p *Plan) Apply(st *store.State) {
	owned := map[string]bool{}
	for _, s := range p.subs {
		for _, id := range s.ServerIDs {
			owned[id] = true
		}
	}
	for _, s := range p.servers {
		if owned[s.ID] {
			s.Source = domain.SourceSubscription
		}
		st.Servers = append(st.Servers, s)
	}
	for _, s := range st.Servers {
		if owned[s.ID] {
			s.Source = domain.SourceSubscription
		}
	}
	st.Subscriptions = append(st.Subscriptions, p.subs...)
	st.RoutingProfiles = append(st.RoutingProfiles, p.profiles...)
	if p.hwid != "" {
		st.Identity = store.Identity{ClientHWID: p.hwid, Source: "adopted", EnrolledAt: p.now.Unix()}
	}
	for _, apply := range p.prefs {
		apply(&st.Preferences)
	}
	if len(p.metadata) > 0 {
		if st.ExchangeMetadata == nil {
			st.ExchangeMetadata = map[string]any{}
		}
		for k, v := range p.metadata {
			st.ExchangeMetadata[k] = v
		}
	}
	if p.selection != "" {
		st.Selection.SelectedServerID = p.selection
	}
}

// NewProfilePlan imports a single-profile file as the user's own profile.
func NewProfilePlan(st *store.State, pf *ProfileFile, now time.Time) *Plan {
	name := pf.Name
	if name == "" {
		name = "Imported profile"
	}
	f := &File{Profiles: []*store.RoutingProfile{{
		ID: uuid.New(), Name: name, Source: "user", Routing: normalizedRouting(pf.Routing),
		CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
	}}}
	f.Profiles[0].Routing.SourceSubscriptionID = ""
	return NewPlan(st, f, Options{}, now)
}
