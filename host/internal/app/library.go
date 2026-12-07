package app

import (
	"errors"
	"fmt"
	"strings"

	"noctis/internal/domain"
	"noctis/internal/store"
)

// The server library: adding, listing, removing and picking. Every one of these
// is a whole command from the CLI's point of view and a single action from the
// TUI's, which is why they live here and not in either.

// AddOutcome says what happened to one link.
type AddOutcome string

const (
	AddedNew AddOutcome = "added"
	// AddedDuplicate: the same tunnel is already in the library. Matched by
	// fingerprint, so a subscription that reordered its query string does not
	// arrive as a second copy of a server the user already renamed.
	AddedDuplicate AddOutcome = "duplicate"
	// AddedSentinel: a panel placeholder, not a server. Storing it would put a
	// row in the list that can never connect.
	AddedSentinel AddOutcome = "placeholder"
	AddedFailed   AddOutcome = "failed"
)

// AddEntry is one link's result.
type AddEntry struct {
	Outcome AddOutcome `json:"outcome"`
	// Name and ID are set when there is a server to name. Existing is the id of
	// the server a duplicate matched.
	Name     string `json:"name,omitempty"`
	ID       string `json:"id,omitempty"`
	Existing string `json:"existing,omitempty"`
	// Hint explains a placeholder, Error explains a failure. The link itself is
	// never quoted back: a failing paste is the one most likely to be copied
	// into a bug report, credentials and all.
	Hint  string `json:"hint,omitempty"`
	Error string `json:"error,omitempty"`
}

// AddResult is the whole call.
type AddResult struct {
	Entries  []AddEntry `json:"entries"`
	Revision uint64     `json:"revision"`
}

// Added counts the links that became servers.
func (r AddResult) Added() int { return r.count(AddedNew) }

func (r AddResult) count(o AddOutcome) int {
	n := 0
	for _, e := range r.Entries {
		if e.Outcome == o {
			n++
		}
	}
	return n
}

// Failed reports whether any link was rejected.
func (r AddResult) Failed() bool { return r.count(AddedFailed) > 0 }

// AddServers parses share links and stores the ones that are servers.
//
// Parsing happens before the lock, and the whole batch commits in one update:
// a paste of forty links is one revision, not forty, and a store another
// process is reading is never caught halfway through the batch.
func (a *App) AddServers(uris []string) (AddResult, error) {
	var result AddResult
	parsed := make([]*domain.Server, len(uris))
	for i, uri := range uris {
		s, err := domain.ParseURI(uri)
		if err != nil {
			result.Entries = append(result.Entries, AddEntry{Outcome: AddedFailed, Error: err.Error()})
			continue
		}
		parsed[i] = s
	}

	final, err := a.Store.Update(0, func(st *store.State) error {
		var servers []*domain.Server
		for _, s := range parsed {
			if s == nil {
				continue // already reported as a failure
			}
			if domain.IsSentinel(s) {
				result.Entries = append(result.Entries, AddEntry{
					Outcome: AddedSentinel,
					Name:    s.Name,
					Hint:    string(domain.HintForSentinel(s.Name)),
				})
				continue
			}
			servers = append(servers, s)
		}
		result.Entries = append(result.Entries, storeServers(st, servers)...)
		return nil
	})
	if err != nil {
		return AddResult{}, err
	}
	result.Revision = final.Revision
	return result, nil
}

// storeServers adds real servers as manual entries, under the lock, reporting
// each one. A tunnel already in the library is a duplicate whatever its name.
func storeServers(st *store.State, servers []*domain.Server) []AddEntry {
	var entries []AddEntry
	for _, s := range servers {
		if existing := st.ServerByFingerprint(s.Fingerprint); existing != nil {
			entries = append(entries, AddEntry{Outcome: AddedDuplicate, Name: existing.Name, Existing: existing.ID})
			continue
		}
		s.Source = domain.SourceManual
		st.Servers = append(st.Servers, s)
		entries = append(entries, AddEntry{Outcome: AddedNew, Name: s.Name, ID: s.ID})
	}
	return entries
}

// ListServers renders the library, in store order, each server naming the
// subscription it belongs to.
func (a *App) ListServers() ([]ServerSummary, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	subOf := map[string]*store.Subscription{}
	for _, sub := range st.Subscriptions {
		for _, id := range sub.ServerIDs {
			subOf[id] = sub
		}
	}
	out := make([]ServerSummary, 0, len(st.Servers))
	for _, s := range st.Servers {
		summary := Summarize(s, false)
		summary.Selected = s.ID == st.Selection.SelectedServerID
		summary.Source = string(s.Source)
		if sub := subOf[s.ID]; sub != nil {
			summary.SubscriptionID, summary.Subscription = sub.ID, sub.Name
		}
		out = append(out, summary)
	}
	return out, nil
}

// ErrNoMatch and ErrAmbiguous are what a reference that names no server, or
// more than one, comes back as.
var (
	ErrNoMatch   = errors.New("nothing matches")
	ErrAmbiguous = errors.New("more than one match")
)

// ErrNothingToUndo is UndoRemove with no removal behind it.
var ErrNothingToUndo = errors.New("nothing to undo")

// resolve turns a user's reference into exactly one server.
//
// A full id, an id prefix, or an exact name. The prefix has a floor of four
// characters, because `noctis rm a` on a library of thirty servers should say
// what it is unsure about rather than pick one.
func resolve(st *store.State, ref string) (*domain.Server, error) {
	if ref == "" {
		return nil, fmt.Errorf("%w: no server is called %q", ErrNoMatch, ref)
	}
	if s := st.ServerByID(ref); s != nil {
		return s, nil
	}
	var matches []*domain.Server
	for _, s := range st.Servers {
		if s.Name == ref || (len(ref) >= 4 && strings.HasPrefix(s.ID, ref)) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: no server is called %q", ErrNoMatch, ref)
	case 1:
		return matches[0], nil
	default:
		names := make([]string, 0, len(matches))
		for _, s := range matches {
			names = append(names, fmt.Sprintf("%s (%s)", s.Name, s.ID[:8]))
		}
		return nil, fmt.Errorf("%w: %d servers are called %q: %s", ErrAmbiguous, len(matches), ref, strings.Join(names, ", "))
	}
}

// ResolveServer finds one server by id, id prefix or exact name.
func (a *App) ResolveServer(ref string) (*domain.Server, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	return resolve(st, ref)
}

// RemoveResult names what went.
type RemoveResult struct {
	Removed  []string `json:"removed"`
	Revision uint64   `json:"revision"`
}

// RemoveServers deletes servers by reference.
//
// Every reference is resolved before anything is deleted: a batch where the
// third name is a typo removes nothing, rather than two servers and an error.
func (a *App) RemoveServers(refs []string) (RemoveResult, error) {
	var result RemoveResult
	var taken []*domain.Server
	final, err := a.Store.Update(0, func(st *store.State) error {
		taken = nil
		doomed := map[string]bool{}
		for _, ref := range refs {
			s, err := resolve(st, ref)
			if err != nil {
				return err
			}
			doomed[s.ID] = true
		}
		kept := st.Servers[:0]
		for _, s := range st.Servers {
			if doomed[s.ID] {
				result.Removed = append(result.Removed, s.Name)
				// Keep the record itself, not a copy of its name: putting a
				// server back has to restore the id everything else refers to.
				taken = append(taken, s)
				continue
			}
			kept = append(kept, s)
		}
		st.Servers = kept
		// A selection pointing at a server that is gone would show as
		// "selected: <nothing>" everywhere it is read.
		if doomed[st.Selection.SelectedServerID] {
			st.Selection.SelectedServerID = ""
		}
		return nil
	})
	if err != nil {
		return RemoveResult{}, err
	}
	a.undoRemoved = taken
	result.Revision = final.Revision
	return result, nil
}

// UndoRemove puts back what the last RemoveServers took, and reports how many
// went back. It is the one step of undo §5.8 asks for: within a session, a
// removal is a mistake you can take back, and only the last one — a stack of
// undos would be a second history to keep true.
//
// A server whose id has since come back (a subscription refresh re-fetched it)
// is left alone rather than stored twice; the buffer is cleared either way, so
// a second undo does not put the same entries back again.
func (a *App) UndoRemove() (int, error) {
	if len(a.undoRemoved) == 0 {
		return 0, ErrNothingToUndo
	}
	back := a.undoRemoved
	a.undoRemoved = nil
	restored := 0
	_, err := a.Store.Update(0, func(st *store.State) error {
		restored = 0
		for _, s := range back {
			if st.ServerByID(s.ID) != nil || st.ServerByFingerprint(s.Fingerprint) != nil {
				continue
			}
			st.Servers = append(st.Servers, s)
			restored++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return restored, nil
}

// SelectServer records the user's pick.
//
// A pick, not a connection: nothing starts, nothing stops. What is running
// lives in the runtime registry, and this survives it.
func (a *App) SelectServer(ref string) (*domain.Server, error) {
	var picked *domain.Server
	_, err := a.Store.Update(0, func(st *store.State) error {
		s, err := resolve(st, ref)
		if err != nil {
			return err
		}
		picked = s
		st.Selection.SelectedServerID = s.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return picked, nil
}

// ErrEmptyServerName rejects a rename to nothing.
var ErrEmptyServerName = errors.New("a server needs a name")

// RenameServer sets a server's display name. The name is the user's label; a
// subscription that lists this server may reset it on the next refresh, but
// until then it stands. The rename is the one server field it is safe to edit
// from the CLI — the endpoint and credentials come from the share link, and
// putting a credential on a command line would leak it into shell history.
func (a *App) RenameServer(ref, name string) (ServerSummary, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ServerSummary{}, ErrEmptyServerName
	}
	var out ServerSummary
	_, err := a.Store.Update(0, func(st *store.State) error {
		s, err := resolve(st, ref)
		if err != nil {
			return err
		}
		if name != s.Name {
			s.Renamed = true // a refresh must not take it back
		}
		s.Name = name
		out = Summarize(s, false)
		out.Selected = s.ID == st.Selection.SelectedServerID
		out.Source = string(s.Source)
		return nil
	})
	if err != nil {
		return ServerSummary{}, err
	}
	return out, nil
}
