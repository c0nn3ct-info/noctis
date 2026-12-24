package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
	"noctis/internal/subs"
	"noctis/internal/uuid"
)

// Subscriptions: a remote list of servers the library keeps in step with.
//
// The order of work is fixed by the store's rules: fetch and parse outside the
// lock, then one update that re-checks the subscription is still the one that
// was fetched and commits everything — servers, membership, routing profile,
// timestamps — as a single revision.

// Fetcher gets a subscription URL. The real one is subs.Client; tests plant
// answers.
type Fetcher interface {
	Fetch(ctx context.Context, url string, h subs.Headers) (*subs.Result, error)
}

// DefaultInterval is how often a subscription refreshes when the user did not
// say.
const DefaultInterval = 24 * time.Hour

// Errors a caller tells apart.
var (
	ErrSubscriptionExists    = errors.New("a subscription with this URL already exists")
	ErrEmptySubscriptionName = errors.New("a subscription needs a name")
	// ErrStale: the subscription was removed or its URL changed while its
	// body was in flight. Nothing was written.
	ErrStale = errors.New("the subscription changed while it was being fetched")
	// ErrRefreshInFlight: this process is already refreshing it.
	ErrRefreshInFlight = errors.New("this subscription is already being refreshed")
)

// SubscriptionSummary is a subscription on the way out of the service.
type SubscriptionSummary struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	Servers      int    `json:"servers"`
	IntervalMs   int64  `json:"intervalMs"`
	ProfileTitle string `json:"profileTitle,omitempty"`
	// Three timestamps, unix seconds: a "last updated" that moved on a failed
	// attempt is how a subscription broken for a week looks fresh.
	LastAttemptAt   int64                    `json:"lastAttemptAt,omitempty"`
	LastSucceededAt int64                    `json:"lastSucceededAt,omitempty"`
	LastError       *store.SubscriptionError `json:"lastError,omitempty"`
	Usage           *domain.Usage            `json:"usage,omitempty"`
	// RoutingProfile names the imported profile this subscription maintains.
	RoutingProfile string `json:"routingProfile,omitempty"`
}

// ListSubscriptions renders them in store order.
func (a *App) ListSubscriptions() ([]SubscriptionSummary, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	out := make([]SubscriptionSummary, 0, len(st.Subscriptions))
	for _, sub := range st.Subscriptions {
		out = append(out, summarizeSubscription(st, sub))
	}
	return out, nil
}

// Subscription reads one subscription by reference (id, id prefix or name), for
// an editor that needs its current URL and interval, which the library snapshot
// does not carry.
func (a *App) Subscription(ref string) (SubscriptionSummary, error) {
	st, err := a.Store.Read()
	if err != nil {
		return SubscriptionSummary{}, err
	}
	sub, err := resolveSubscription(st, ref)
	if err != nil {
		return SubscriptionSummary{}, err
	}
	return summarizeSubscription(st, sub), nil
}

// summarizeSubscription is the read-model of one subscription, shared by
// ListSubscriptions and EditSubscription so the two cannot describe the same
// record differently.
func summarizeSubscription(st *store.State, sub *store.Subscription) SubscriptionSummary {
	s := SubscriptionSummary{
		ID: sub.ID, Name: sub.Name, URL: sub.URL, Servers: len(sub.ServerIDs), IntervalMs: sub.IntervalMs,
		ProfileTitle: sub.ProfileTitle, LastAttemptAt: sub.LastAttemptAt, LastSucceededAt: sub.LastSucceededAt,
		LastError: sub.LastError, Usage: sub.Usage,
	}
	if p := importedProfile(st, sub.ID); p != nil {
		s.RoutingProfile = p.Name
	}
	return s
}

// resolveSubscription finds one subscription by id, id prefix or exact name.
func resolveSubscription(st *store.State, ref string) (*store.Subscription, error) {
	if ref == "" {
		return nil, fmt.Errorf("%w: no subscription is called %q", ErrNoMatch, ref)
	}
	if s := st.SubscriptionByID(ref); s != nil {
		return s, nil
	}
	var matches []*store.Subscription
	for _, s := range st.Subscriptions {
		if s.Name == ref || (len(ref) >= 4 && strings.HasPrefix(s.ID, ref)) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: no subscription is called %q", ErrNoMatch, ref)
	case 1:
		return matches[0], nil
	default:
		names := make([]string, 0, len(matches))
		for _, s := range matches {
			names = append(names, fmt.Sprintf("%s (%s)", s.Name, s.ID[:8]))
		}
		return nil, fmt.Errorf("%w: %d subscriptions are called %q: %s", ErrAmbiguous, len(matches), ref, strings.Join(names, ", "))
	}
}

// importedProfile is the routing profile a subscription maintains, or nil.
func importedProfile(st *store.State, subID string) *store.RoutingProfile {
	for _, p := range st.RoutingProfiles {
		if p.Source == "imported" && p.SourceSubscriptionID == subID {
			return p
		}
	}
	return nil
}

// ensureIdentity generates the device id on first use. A panel keys its device
// slot on this, so it is generated once and never rotated silently; a backup
// may still adopt another installation's id until the first request goes out
// (§3.9), which is why it is created here and not at install.
func (a *App) ensureIdentity() (string, error) {
	st, err := a.Store.Update(0, func(st *store.State) error {
		if st.Identity.ClientHWID == "" {
			st.Identity = store.Identity{ClientHWID: uuid.New(), Source: "generated", EnrolledAt: a.now().Unix()}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return st.Identity.ClientHWID, nil
}

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// AddSubscriptionInput is what `subs add` takes.
type AddSubscriptionInput struct {
	URL  string
	Name string
	// Interval <= 0 with IntervalSet turns automatic refresh off; unset means
	// DefaultInterval.
	Interval    time.Duration
	IntervalSet bool
}

// RefreshResult is what one refresh did.
type RefreshResult struct {
	ID           string `json:"id"`
	Subscription string `json:"subscription"`
	// Counts, and the names behind them. Added and Removed are servers that
	// arrived or left; Updated are the same tunnels with a changed name or
	// link; Kept are unchanged. Detached are servers that left the list but
	// stayed in the library as manual entries, because they were selected and
	// the preference says not to pull the ground from under a pick.
	Added, Updated, Removed, Kept, Detached int
	AddedNames                              []string `json:"addedNames,omitempty"`
	UpdatedNames                            []string `json:"updatedNames,omitempty"`
	RemovedNames                            []string `json:"removedNames,omitempty"`
	DetachedNames                           []string `json:"detachedNames,omitempty"`
	// Skipped explains entries that did not become servers, and Sentinels
	// counts the panel placeholders that came with the list.
	Skipped   []string `json:"skipped,omitempty"`
	Sentinels int      `json:"sentinels,omitempty"`

	Usage          *domain.Usage `json:"usage,omitempty"`
	ProfileTitle   string        `json:"profileTitle,omitempty"`
	RoutingProfile string        `json:"routingProfile,omitempty"`
	Revision       uint64        `json:"revision"`
}

// Changed reports whether the library is different from before.
func (r *RefreshResult) Changed() bool {
	return r.Added+r.Updated+r.Removed+r.Detached > 0
}

// AddSubscription stores a new subscription with its first fetch. Nothing is
// written before the fetch succeeds: a URL that does not answer is not a
// subscription the user has to remove again.
func (a *App) AddSubscription(ctx context.Context, in AddSubscriptionInput) (*RefreshResult, error) {
	rawURL := strings.TrimSpace(in.URL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, subs.ErrScheme
	}
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	for _, s := range st.Subscriptions {
		if s.URL == rawURL {
			return nil, ErrSubscriptionExists
		}
	}
	hwid, err := a.ensureIdentity()
	if err != nil {
		return nil, err
	}
	fetched, err := a.fetchSubscription(ctx, rawURL, hwid)
	if err != nil {
		return nil, err
	}
	interval := DefaultInterval
	if in.IntervalSet {
		interval = max(in.Interval, 0)
	}
	sub := &store.Subscription{
		ID: uuid.New(), Name: strings.TrimSpace(in.Name), URL: rawURL,
		IntervalMs: interval.Milliseconds(), ServerIDs: []string{},
	}
	if sub.Name == "" {
		sub.Name = u.Hostname()
	}
	var result *RefreshResult
	final, err := a.Store.Update(0, func(st *store.State) error {
		for _, s := range st.Subscriptions {
			if s.URL == rawURL {
				return ErrSubscriptionExists
			}
		}
		st.Subscriptions = append(st.Subscriptions, sub)
		result = applyFetched(st, sub, fetched, a.now())
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.Revision = final.Revision
	return result, nil
}

// EditSubscriptionInput is the fields an edit may set. A nil pointer leaves the
// field alone, telling "not edited" apart from "cleared".
type EditSubscriptionInput struct {
	Name     *string
	URL      *string
	Interval *time.Duration
}

// EditSubscription renames a subscription, re-points its URL or changes its
// refresh interval without fetching. Re-pointing only records the new URL: the
// next refresh reconciles the library against it by fingerprint, the same as any
// other fetch, so a mistyped URL is a refresh error to fix rather than a library
// wiped on the spot. A URL already held by another subscription is refused.
func (a *App) EditSubscription(ref string, in EditSubscriptionInput) (SubscriptionSummary, error) {
	newURL := ""
	if in.URL != nil {
		newURL = strings.TrimSpace(*in.URL)
		u, err := url.Parse(newURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return SubscriptionSummary{}, subs.ErrScheme
		}
	}
	var out SubscriptionSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		sub, err := resolveSubscription(st, ref)
		if err != nil {
			return err
		}
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if name == "" {
				return ErrEmptySubscriptionName
			}
			sub.Name = name
		}
		if in.URL != nil {
			for _, s := range st.Subscriptions {
				if s.ID != sub.ID && s.URL == newURL {
					return ErrSubscriptionExists
				}
			}
			sub.URL = newURL
		}
		if in.Interval != nil {
			sub.IntervalMs = max(*in.Interval, 0).Milliseconds()
		}
		out = summarizeSubscription(st, sub)
		return nil
	})
	if err != nil {
		return SubscriptionSummary{}, err
	}
	return out, nil
}

// RefreshSubscription fetches one subscription and reconciles the library.
func (a *App) RefreshSubscription(ctx context.Context, ref string) (*RefreshResult, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	sub, err := resolveSubscription(st, ref)
	if err != nil {
		return nil, err
	}
	return a.refresh(ctx, sub.ID, sub.URL)
}

// refresh is the one-flight, fetch-then-commit body both Add and RefreshAll
// share. A failed fetch is still recorded on the subscription: the attempt
// time and the error, never the success time.
func (a *App) refresh(ctx context.Context, id, rawURL string) (*RefreshResult, error) {
	if !a.beginFlight(id) {
		return nil, ErrRefreshInFlight
	}
	defer a.endFlight(id)

	hwid, err := a.ensureIdentity()
	if err != nil {
		return nil, err
	}
	fetched, fetchErr := a.fetchSubscription(ctx, rawURL, hwid)
	var result *RefreshResult
	final, err := a.Store.Update(0, func(st *store.State) error {
		sub := st.SubscriptionByID(id)
		if sub == nil || sub.URL != rawURL {
			return ErrStale
		}
		if fetchErr != nil {
			sub.LastAttemptAt = a.now().Unix()
			sub.LastError = &store.SubscriptionError{Code: errorCode(fetchErr), Message: fetchErr.Error(), At: sub.LastAttemptAt}
			return nil
		}
		result = applyFetched(st, sub, fetched, a.now())
		return nil
	})
	if err != nil {
		return nil, err
	}
	if fetchErr != nil {
		return nil, fetchErr
	}
	result.Revision = final.Revision
	return result, nil
}

func (a *App) beginFlight(id string) bool {
	a.flightMu.Lock()
	defer a.flightMu.Unlock()
	if a.inFlight == nil {
		a.inFlight = map[string]bool{}
	}
	if a.inFlight[id] {
		return false
	}
	a.inFlight[id] = true
	return true
}

func (a *App) endFlight(id string) {
	a.flightMu.Lock()
	defer a.flightMu.Unlock()
	delete(a.inFlight, id)
}

// errorCode is the stable name of a fetch failure, for the store and for
// `--json`. The message beside it is for people.
func errorCode(err error) string {
	var he *subs.HTTPError
	var nse *subs.NoServersError
	switch {
	case errors.As(err, &he):
		return fmt.Sprintf("http_%d", he.Status)
	case errors.As(err, &nse):
		return nse.Code
	case errors.Is(err, ErrNoFetchRoute):
		return "not_connected"
	case errors.Is(err, subs.ErrScheme):
		return "bad_url"
	case errors.Is(err, subs.ErrTooLarge):
		return "too_large"
	case errors.Is(err, subs.ErrRedirects):
		return "redirects"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "network"
}

// applyFetched reconciles a fetched list into the state, under the lock.
//
// Identity is the fingerprint: the same tunnel keeps its id whatever the panel
// renamed it or however it reordered the query string. A server that left the
// list is removed — unless it is the user's pick and the preference says to
// keep it, in which case it stays as a manual entry. A manual server that turns
// out to be in the list joins the subscription under its existing id.
func applyFetched(st *store.State, sub *store.Subscription, f *subs.Result, now time.Time) *RefreshResult {
	r := &RefreshResult{ID: sub.ID, Subscription: sub.Name, Skipped: f.Payload.Skipped, Sentinels: len(f.Payload.Sentinels)}

	owned := map[string]bool{}
	for _, id := range sub.ServerIDs {
		owned[id] = true
	}
	byFingerprint := map[string]*domain.Server{}
	for _, s := range st.Servers {
		byFingerprint[s.Fingerprint] = s
	}

	members := make([]string, 0, len(f.Payload.Servers))
	seen := map[string]bool{}
	for _, next := range f.Payload.Servers {
		next.Source = domain.SourceSubscription
		existing := byFingerprint[next.Fingerprint]
		if existing == nil {
			st.Servers = append(st.Servers, next)
			byFingerprint[next.Fingerprint] = next
			members = append(members, next.ID)
			seen[next.ID] = true
			r.Added++
			r.AddedNames = append(r.AddedNames, next.Name)
			continue
		}
		members = append(members, existing.ID)
		seen[existing.ID] = true
		// The id survives, and so does a name the reader chose: everything else
		// is what the panel says now. A rename is the one field a user sets on
		// purpose, and a refresh that took it back every time would make
		// renaming a subscription's server pointless.
		keptName, renamed := next.Name, existing.Renamed
		if renamed {
			keptName = existing.Name
		}
		changed := keptName != existing.Name || existing.Raw != next.Raw || existing.Source != domain.SourceSubscription
		next.ID = existing.ID
		*existing = *next
		existing.Name, existing.Renamed = keptName, renamed
		if changed {
			r.Updated++
			r.UpdatedNames = append(r.UpdatedNames, existing.Name)
		} else {
			r.Kept++
		}
	}

	// Whatever was ours and is not in the new list has left.
	kept := st.Servers[:0]
	for _, s := range st.Servers {
		if !owned[s.ID] || seen[s.ID] {
			kept = append(kept, s)
			continue
		}
		if s.ID == st.Selection.SelectedServerID && st.Preferences.KeepServerOnSubscriptionDrop {
			s.Source = domain.SourceManual
			kept = append(kept, s)
			r.Detached++
			r.DetachedNames = append(r.DetachedNames, s.Name)
			continue
		}
		if s.ID == st.Selection.SelectedServerID {
			st.Selection.SelectedServerID = ""
		}
		r.Removed++
		r.RemovedNames = append(r.RemovedNames, s.Name)
	}
	st.Servers = kept
	sub.ServerIDs = members

	ts := now.Unix()
	sub.LastAttemptAt, sub.LastSucceededAt, sub.LastError = ts, ts, nil
	if f.Usage != nil {
		sub.Usage = f.Usage
	}
	if f.ProfileTitle != "" {
		sub.ProfileTitle = f.ProfileTitle
	}
	r.Usage, r.ProfileTitle = sub.Usage, sub.ProfileTitle

	sub.Routing = nil
	if f.Routing != nil {
		routing := *f.Routing
		routing.SourceSubscriptionID = sub.ID
		sub.Routing = &routing
		r.RoutingProfile = syncImportedProfile(st, sub, &routing, f.RoutingDefaultEnabled, ts)
	}
	return r
}

// syncImportedProfile keeps the routing profile that mirrors a subscription in
// step with it. The panel's wish to enable it is honoured only on first import
// and only when the user has not picked a profile: a chosen one is never
// overridden.
func syncImportedProfile(st *store.State, sub *store.Subscription, routing *domain.Routing, defaultEnabled *bool, ts int64) string {
	name := sub.ProfileTitle
	if name == "" {
		name = sub.Name
	}
	if existing := importedProfile(st, sub.ID); existing != nil {
		existing.Name, existing.Routing, existing.UpdatedAt = name, *routing, ts
		return name
	}
	created := &store.RoutingProfile{
		ID: uuid.New(), Name: name, Source: "imported", SourceSubscriptionID: sub.ID,
		Routing: *routing, CreatedAt: ts, UpdatedAt: ts,
	}
	st.RoutingProfiles = append(st.RoutingProfiles, created)
	if st.Routing.ActiveProfileID == "" && defaultEnabled != nil && *defaultEnabled {
		st.Routing.ActiveProfileID = created.ID
	}
	return name
}

// RefreshOutcome is one subscription's part of a RefreshAll.
type RefreshOutcome struct {
	ID           string         `json:"id"`
	Subscription string         `json:"subscription"`
	Result       *RefreshResult `json:"result,omitempty"`
	Error        string         `json:"error,omitempty"`
	Code         string         `json:"code,omitempty"`
}

// RefreshConcurrency is how many subscriptions fetch at once.
const RefreshConcurrency = 2

// RefreshAll refreshes every subscription, two at a time, and reports each
// outcome. It fails only when the store cannot be read: one panel being down is
// that subscription's outcome, not everybody's.
func (a *App) RefreshAll(ctx context.Context) ([]RefreshOutcome, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	outcomes := make([]RefreshOutcome, len(st.Subscriptions))
	sem := make(chan struct{}, RefreshConcurrency)
	var wg sync.WaitGroup
	for i, sub := range st.Subscriptions {
		wg.Add(1)
		go func(i int, id, name, url string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out := RefreshOutcome{ID: id, Subscription: name}
			res, err := a.refresh(ctx, id, url)
			if err != nil {
				out.Error, out.Code = err.Error(), errorCode(err)
			} else {
				out.Result = res
			}
			outcomes[i] = out
		}(i, sub.ID, sub.Name, sub.URL)
	}
	wg.Wait()
	return outcomes, nil
}

// RemoveSubscriptionResult names what went.
type RemoveSubscriptionResult struct {
	Removed  []string `json:"removed"`
	Servers  int      `json:"servers"`
	Profiles int      `json:"profiles"`
	Revision uint64   `json:"revision"`
}

// RemoveSubscriptions deletes subscriptions with the servers they own and the
// routing profiles they maintain. Detached servers are manual by then and stay.
// Every reference resolves before anything is deleted.
func (a *App) RemoveSubscriptions(refs []string) (RemoveSubscriptionResult, error) {
	var result RemoveSubscriptionResult
	final, err := a.Store.Update(0, func(st *store.State) error {
		doomed := map[string]bool{}
		for _, ref := range refs {
			sub, err := resolveSubscription(st, ref)
			if err != nil {
				return err
			}
			doomed[sub.ID] = true
		}
		ownedServers := map[string]bool{}
		keptSubs := st.Subscriptions[:0]
		for _, sub := range st.Subscriptions {
			if !doomed[sub.ID] {
				keptSubs = append(keptSubs, sub)
				continue
			}
			result.Removed = append(result.Removed, sub.Name)
			for _, id := range sub.ServerIDs {
				ownedServers[id] = true
			}
		}
		st.Subscriptions = keptSubs

		keptServers := st.Servers[:0]
		for _, s := range st.Servers {
			if ownedServers[s.ID] && s.Source == domain.SourceSubscription {
				result.Servers++
				continue
			}
			keptServers = append(keptServers, s)
		}
		st.Servers = keptServers
		if ownedServers[st.Selection.SelectedServerID] && st.ServerByID(st.Selection.SelectedServerID) == nil {
			st.Selection.SelectedServerID = ""
		}

		keptProfiles := st.RoutingProfiles[:0]
		for _, p := range st.RoutingProfiles {
			if p.Source == "imported" && doomed[p.SourceSubscriptionID] {
				result.Profiles++
				if st.Routing.ActiveProfileID == p.ID {
					st.Routing.ActiveProfileID = ""
				}
				if st.Routing.LastProfileID == p.ID {
					st.Routing.LastProfileID = ""
				}
				continue
			}
			keptProfiles = append(keptProfiles, p)
		}
		st.RoutingProfiles = keptProfiles
		return nil
	})
	if err != nil {
		return RemoveSubscriptionResult{}, err
	}
	result.Revision = final.Revision
	return result, nil
}

// ImportText stores the servers out of a pasted or piped subscription body, in
// every format a URL would be read in. They land as manual servers: there is
// no URL to refresh from. This is the escape hatch when the panel is reachable
// from a browser but not from here.
func (a *App) ImportText(text string) (AddResult, error) {
	payload := domain.ParsePayload(text)
	var result AddResult
	for _, reason := range payload.Skipped {
		result.Entries = append(result.Entries, AddEntry{Outcome: AddedFailed, Error: reason})
	}
	for _, s := range payload.Sentinels {
		result.Entries = append(result.Entries, AddEntry{Outcome: AddedSentinel, Name: s.Name, Hint: string(domain.HintForSentinel(s.Name))})
	}
	if payload.Empty() {
		// A recognised format that could not be read has already said why.
		if payload.Format == "" {
			result.Entries = append(result.Entries, AddEntry{Outcome: AddedFailed,
				Error: fmt.Sprintf("no proxy entries: the text was %s (tried %s)", domain.DescribePayload(text, ""), domain.SupportedFormats)})
		}
		return result, nil
	}
	// The CLI has no dialog to ask for a login in, so a .ovpn that asks for one
	// it does not carry is refused instead of imported as a server that cannot
	// start.
	kept := payload.Servers[:0:0]
	for _, s := range payload.Servers {
		if s.Protocol == domain.OpenVPN && s.AskCredentials && s.Username == "" {
			result.Entries = append(result.Entries, AddEntry{Outcome: AddedFailed, Name: s.Name, Error: domain.ErrOpenVPNLogin.Error()})
			continue
		}
		kept = append(kept, s)
	}
	payload.Servers = kept
	if len(payload.Servers) == 0 {
		return result, nil
	}
	final, err := a.Store.Update(0, func(st *store.State) error {
		result.Entries = append(result.Entries, storeServers(st, payload.Servers)...)
		return nil
	})
	if err != nil {
		return AddResult{}, err
	}
	result.Revision = final.Revision
	return result, nil
}
