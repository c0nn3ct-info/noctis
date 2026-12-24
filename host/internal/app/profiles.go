package app

import (
	"errors"
	"fmt"
	"strings"

	"noctis/internal/domain"
	"noctis/internal/store"
	"noctis/internal/uuid"
)

// Routing profiles: named rule sets, one of them active. The CLI and the TUI
// both drive selection and lifecycle through here, so a profile picked on one
// surface is the profile the other runs.

// ProfileSummary is a profile in a list.
type ProfileSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"` // user | imported | system
	Active bool   `json:"active"`
	Rules  int    `json:"rules"`
	// Final is where the traffic no rule matched goes, proxy or direct: what a
	// session does with it, not the field of that name the extension stores.
	Final        string `json:"final,omitempty"`
	ForkedFrom   string `json:"forkedFrom,omitempty"`
	Subscription string `json:"subscription,omitempty"`
}

// ProfileDetail is one profile in full, its rules by bucket.
type ProfileDetail struct {
	ProfileSummary
	Mode          string   `json:"mode,omitempty"`
	RuleOrder     string   `json:"ruleOrder,omitempty"`
	ProxyDomains  []string `json:"proxyDomains,omitempty"`
	DirectDomains []string `json:"directDomains,omitempty"`
	BlockDomains  []string `json:"blockDomains,omitempty"`
	ProxyGeosite  []string `json:"proxyGeosite,omitempty"`
	DirectGeosite []string `json:"directGeosite,omitempty"`
	BlockGeosite  []string `json:"blockGeosite,omitempty"`
	ProxyGeoIP    []string `json:"proxyGeoip,omitempty"`
	DirectGeoIP   []string `json:"directGeoip,omitempty"`
	BlockGeoIP    []string `json:"blockGeoip,omitempty"`
}

// Errors a caller maps onto exit codes.
var (
	ErrNoProfile        = errors.New("no such profile")
	ErrAmbiguousProfile = errors.New("more than one profile matches")
	ErrDuplicateName    = errors.New("a profile by that name already exists")
	ErrEmptyName        = errors.New("a profile needs a name")
)

func ruleCount(r domain.Routing) int {
	return len(r.ProxyDomains) + len(r.DirectDomains) + len(r.BlockDomains) +
		len(r.ProxyGeosite) + len(r.DirectGeosite) + len(r.BlockGeosite) +
		len(r.ProxyGeoIP) + len(r.DirectGeoIP) + len(r.BlockGeoIP)
}

func summarize(st *store.State, p *store.RoutingProfile) ProfileSummary {
	s := ProfileSummary{
		ID: p.ID, Name: p.Name, Source: p.Source,
		Active: st.Routing.ActiveProfileID == p.ID,
		Rules:  ruleCount(p.Routing), Final: p.Routing.Rest(),
		ForkedFrom: p.ForkedFromProfileID,
	}
	if p.SourceSubscriptionID != "" {
		for _, sub := range st.Subscriptions {
			if sub.ID == p.SourceSubscriptionID {
				s.Subscription = sub.Name
				break
			}
		}
	}
	return s
}

// ListProfiles is every profile, the active one marked, in stored order.
func (a *App) ListProfiles() ([]ProfileSummary, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	out := make([]ProfileSummary, 0, len(st.RoutingProfiles))
	for _, p := range st.RoutingProfiles {
		out = append(out, summarize(st, p))
	}
	return out, nil
}

// findProfile resolves a ref by id, id prefix or exact name, telling apart
// "none matched" from "several matched" so the caller can pick an exit code.
func findProfile(st *store.State, ref string) (*store.RoutingProfile, error) {
	if p := st.RoutingProfileByID(ref); p != nil {
		return p, nil
	}
	var byPrefix, byName []*store.RoutingProfile
	for _, p := range st.RoutingProfiles {
		if strings.EqualFold(p.Name, ref) {
			byName = append(byName, p)
		}
		if ref != "" && strings.HasPrefix(p.ID, ref) {
			byPrefix = append(byPrefix, p)
		}
	}
	switch {
	case len(byName) == 1:
		return byName[0], nil
	case len(byName) > 1:
		return nil, fmt.Errorf("%w: %q", ErrAmbiguousProfile, ref)
	case len(byPrefix) == 1:
		return byPrefix[0], nil
	case len(byPrefix) > 1:
		return nil, fmt.Errorf("%w: %q", ErrAmbiguousProfile, ref)
	}
	return nil, fmt.Errorf("%w: %q", ErrNoProfile, ref)
}

// ShowProfile is one profile in full.
func (a *App) ShowProfile(ref string) (ProfileDetail, error) {
	st, err := a.Store.Read()
	if err != nil {
		return ProfileDetail{}, err
	}
	p, err := findProfile(st, ref)
	if err != nil {
		return ProfileDetail{}, err
	}
	return detailOf(st, p), nil
}

// SelectProfile makes a profile active and puts routing into rules mode,
// remembering the mode it left so a later clear can return to it.
func (a *App) SelectProfile(ref string) (ProfileSummary, error) {
	var out ProfileSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		p, err := findProfile(st, ref)
		if err != nil {
			return err
		}
		if st.Routing.Mode != domain.RoutingRules {
			st.Routing.LastNonRulesMode = st.Routing.Mode
		}
		st.Routing.Mode = domain.RoutingRules
		st.Routing.ActiveProfileID = p.ID
		st.Routing.LastProfileID = p.ID
		out = summarize(st, p)
		return nil
	})
	return out, err
}

// ClearProfile deactivates the active profile and returns routing to the mode
// it was in before a profile was selected.
func (a *App) ClearProfile() error {
	_, err := a.Store.Update(0, func(st *store.State) error {
		back := st.Routing.LastNonRulesMode
		if back == "" || back == domain.RoutingRules {
			back = domain.RoutingGlobal
		}
		st.Routing.Mode = back
		st.Routing.ActiveProfileID = ""
		return nil
	})
	return err
}

// uniqueName rejects a name another profile already uses, case-insensitively,
// so resolveProfile stays unambiguous. skip is a profile allowed to keep its
// own name (an edit that does not rename).
func uniqueName(st *store.State, name, skipID string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyName
	}
	for _, p := range st.RoutingProfiles {
		if p.ID != skipID && strings.EqualFold(p.Name, name) {
			return fmt.Errorf("%w: %q", ErrDuplicateName, name)
		}
	}
	return nil
}

// CreateProfile adds an empty user profile.
func (a *App) CreateProfile(name string) (ProfileSummary, error) {
	name = strings.TrimSpace(name)
	var out ProfileSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		if err := uniqueName(st, name, ""); err != nil {
			return err
		}
		now := a.now().Unix()
		p := &store.RoutingProfile{
			ID: uuid.New(), Name: name, Source: "user",
			Routing: *domain.NewRouting(), CreatedAt: now, UpdatedAt: now,
		}
		st.RoutingProfiles = append(st.RoutingProfiles, p)
		out = summarize(st, p)
		return nil
	})
	return out, err
}

// ForkProfile copies a profile into a new user profile the user can edit
// without touching the original — and without an imported profile being
// overwritten by the next refresh. An empty name gets a unique "copy" name.
func (a *App) ForkProfile(ref, name string) (ProfileSummary, error) {
	name = strings.TrimSpace(name)
	var out ProfileSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		src, err := findProfile(st, ref)
		if err != nil {
			return err
		}
		if name == "" {
			name = uniqueCopyName(st, src.Name)
		} else if err := uniqueName(st, name, ""); err != nil {
			return err
		}
		now := a.now().Unix()
		p := &store.RoutingProfile{
			ID: uuid.New(), Name: name, Source: "user",
			ForkedFromProfileID: src.ID, Routing: cloneRouting(src.Routing),
			CreatedAt: now, UpdatedAt: now,
		}
		st.RoutingProfiles = append(st.RoutingProfiles, p)
		out = summarize(st, p)
		return nil
	})
	return out, err
}

// uniqueCopyName is "<base> copy", then "<base> copy 2" and so on.
func uniqueCopyName(st *store.State, base string) string {
	cand := base + " copy"
	for n := 2; ; n++ {
		if uniqueName(st, cand, "") == nil {
			return cand
		}
		cand = fmt.Sprintf("%s copy %d", base, n)
	}
}

// cloneRouting is a deep copy, so editing a fork never reaches its source.
func cloneRouting(r domain.Routing) domain.Routing {
	cp := r
	cp.ProxyDomains = append([]string(nil), r.ProxyDomains...)
	cp.DirectDomains = append([]string(nil), r.DirectDomains...)
	cp.BlockDomains = append([]string(nil), r.BlockDomains...)
	cp.ProxyGeosite = append([]string(nil), r.ProxyGeosite...)
	cp.DirectGeosite = append([]string(nil), r.DirectGeosite...)
	cp.BlockGeosite = append([]string(nil), r.BlockGeosite...)
	cp.ProxyGeoIP = append([]string(nil), r.ProxyGeoIP...)
	cp.DirectGeoIP = append([]string(nil), r.DirectGeoIP...)
	cp.BlockGeoIP = append([]string(nil), r.BlockGeoIP...)
	return cp
}

// RemoveProfiles deletes profiles by ref. Removing the active one clears the
// selection and returns routing to its pre-profile mode. Every ref must
// resolve, or nothing is removed.
func (a *App) RemoveProfiles(refs []string) ([]ProfileSummary, error) {
	var removed []ProfileSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		ids := map[string]bool{}
		for _, ref := range refs {
			p, err := findProfile(st, ref)
			if err != nil {
				return err
			}
			if !ids[p.ID] {
				ids[p.ID] = true
				removed = append(removed, summarize(st, p))
			}
		}
		kept := st.RoutingProfiles[:0]
		clearedActive := false
		for _, p := range st.RoutingProfiles {
			if ids[p.ID] {
				if st.Routing.ActiveProfileID == p.ID {
					clearedActive = true
				}
				if st.Routing.LastProfileID == p.ID {
					st.Routing.LastProfileID = ""
				}
				continue
			}
			kept = append(kept, p)
		}
		st.RoutingProfiles = kept
		if clearedActive {
			back := st.Routing.LastNonRulesMode
			if back == "" || back == domain.RoutingRules {
				back = domain.RoutingGlobal
			}
			st.Routing.Mode = back
			st.Routing.ActiveProfileID = ""
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// EditProfileInput is a set of changes to one profile. A nil scalar leaves that
// field alone; the rule edits are applied in order.
type EditProfileInput struct {
	Name  *string
	Final *string
	Order *string
	Rules []RuleEdit
}

// RuleEdit adds or removes one rule from one bucket.
type RuleEdit struct {
	Bucket string // proxy | direct | block
	Kind   string // domain | geosite | geoip
	Value  string
	Remove bool
}

// Errors an edit can raise, mapped to a usage exit by the caller.
var (
	ErrBadBucket   = errors.New("a rule goes to proxy, direct or block")
	ErrBadKind     = errors.New("a rule is a domain, geosite or geoip")
	ErrBadFinal    = errors.New("the final action is proxy or direct")
	ErrBadOrder    = errors.New("not a rule order")
	ErrEmptyRule   = errors.New("a rule needs a value")
	ErrNothingToDo = errors.New("nothing to change")
)

// bucketSlice returns a pointer to the slice a (bucket, kind) names, so an edit
// reads and writes the one list it means to.
func bucketSlice(r *domain.Routing, bucket, kind string) (*[]string, error) {
	m := map[string]map[string]*[]string{
		"proxy":  {"domain": &r.ProxyDomains, "geosite": &r.ProxyGeosite, "geoip": &r.ProxyGeoIP},
		"direct": {"domain": &r.DirectDomains, "geosite": &r.DirectGeosite, "geoip": &r.DirectGeoIP},
		"block":  {"domain": &r.BlockDomains, "geosite": &r.BlockGeosite, "geoip": &r.BlockGeoIP},
	}
	byKind, ok := m[bucket]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrBadBucket, bucket)
	}
	slot, ok := byKind[kind]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrBadKind, kind)
	}
	return slot, nil
}

// addRule appends a value if it is not already present, case-insensitively.
func addRule(slot *[]string, value string) {
	for _, v := range *slot {
		if strings.EqualFold(v, value) {
			return
		}
	}
	*slot = append(*slot, value)
}

// removeRule drops every case-insensitive match.
func removeRule(slot *[]string, value string) {
	kept := (*slot)[:0]
	for _, v := range *slot {
		if !strings.EqualFold(v, value) {
			kept = append(kept, v)
		}
	}
	*slot = kept
}

// EditProfile applies a set of changes to a profile and returns it in full. A
// rename must keep the name unique; a bad bucket, kind, final or order is
// rejected and nothing is written.
func (a *App) EditProfile(ref string, in EditProfileInput) (ProfileDetail, error) {
	if in.Name == nil && in.Final == nil && in.Order == nil && len(in.Rules) == 0 {
		return ProfileDetail{}, ErrNothingToDo
	}
	var out ProfileDetail
	_, err := a.Store.Update(0, func(st *store.State) error {
		p, err := findProfile(st, ref)
		if err != nil {
			return err
		}
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if err := uniqueName(st, name, p.ID); err != nil {
				return err
			}
			p.Name = name
		}
		if in.Final != nil {
			f := strings.ToLower(strings.TrimSpace(*in.Final))
			if f != "proxy" && f != "direct" {
				return fmt.Errorf("%w: %q", ErrBadFinal, *in.Final)
			}
			p.Routing.Unmatched = f
		}
		if in.Order != nil {
			o := strings.TrimSpace(*in.Order)
			if o == "" {
				p.Routing.RuleOrder = ""
			} else if parsed := domain.ParseRuleOrder(o); parsed == "" {
				return fmt.Errorf("%w: %q", ErrBadOrder, o)
			} else {
				p.Routing.RuleOrder = parsed
			}
		}
		for _, e := range in.Rules {
			if e.Value == "" {
				return ErrEmptyRule
			}
			slot, err := bucketSlice(&p.Routing, e.Bucket, e.Kind)
			if err != nil {
				return err
			}
			if e.Remove {
				removeRule(slot, e.Value)
			} else {
				addRule(slot, e.Value)
			}
		}
		p.UpdatedAt = a.now().Unix()
		out = detailOf(st, p)
		return nil
	})
	return out, err
}

// detailOf builds a ProfileDetail from a stored profile.
func detailOf(st *store.State, p *store.RoutingProfile) ProfileDetail {
	r := p.Routing
	return ProfileDetail{
		ProfileSummary: summarize(st, p),
		Mode:           string(r.Mode), RuleOrder: string(r.RuleOrder),
		ProxyDomains: r.ProxyDomains, DirectDomains: r.DirectDomains, BlockDomains: r.BlockDomains,
		ProxyGeosite: r.ProxyGeosite, DirectGeosite: r.DirectGeosite, BlockGeosite: r.BlockGeosite,
		ProxyGeoIP: r.ProxyGeoIP, DirectGeoIP: r.DirectGeoIP, BlockGeoIP: r.BlockGeoIP,
	}
}
