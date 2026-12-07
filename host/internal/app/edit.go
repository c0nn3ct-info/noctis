package app

import (
	"errors"
	"fmt"
	"strings"

	"noctis/internal/domain"
	"noctis/internal/store"
)

// Editing a stored server by hand (§5.7). Adding a server is parsing a share
// link; this is the other direction — the endpoint or the credential was typed
// wrong, or the panel published one that needs a correction, and retyping the
// whole link to fix one character is not an answer.
//
// Two things follow from a server being a parsed link rather than a form:
//
// The share link has to follow the edit. `Raw` is the link the panel sent, and
// once the endpoint or a credential changes it describes somewhere else — so it
// is rewritten in place (domain.RewriteURI), keeping the query, its ordering and
// its unknown tokens byte for byte. A link whose shape cannot be edited blind is
// dropped instead and reported, because handing out a link that no longer
// matches is worse than having none.
//
// A subscription's server becomes a manual one. A refresh replaces what the
// panel owns, matching by fingerprint, so an edited endpoint would come back as
// a stranger on the next fetch and the edit would be dropped. The edit detaches
// it — the same move the store already makes for a connected server a refresh
// drops — and says it did.

// EditServerInput is the fields an edit may set. A nil pointer leaves the field
// alone, which is what tells "not edited" apart from "cleared".
type EditServerInput struct {
	Name       *string
	Host       *string
	Port       *int
	UUID       *string
	Password   *string
	User       *string
	PrivateKey *string
}

// EditResult says what the edit did beyond changing the fields.
type EditResult struct {
	Server ServerSummary `json:"server"`
	// Detached is set when the server left its subscription to keep the edit.
	Detached bool `json:"detached,omitempty"`
	// LinkDropped is set when the stored share link stopped describing the
	// server and was cleared.
	LinkDropped bool   `json:"linkDropped,omitempty"`
	Revision    uint64 `json:"revision"`
}

// Errors an edit can raise, so a caller can tell a typo from a store failure.
var (
	ErrBadPort        = errors.New("a port is 1 to 65535")
	ErrNoEditableCred = errors.New("this protocol has no credential of that kind")
)

// EditServer changes a stored server's endpoint, credential or name.
func (a *App) EditServer(ref string, in EditServerInput) (EditResult, error) {
	var out EditResult
	final, err := a.Store.Update(0, func(st *store.State) error {
		s, err := resolve(st, ref)
		if err != nil {
			return err
		}
		endpointChanged, err := applyEdit(s, in)
		if err != nil {
			return err
		}
		// Both are derived from the fields: recompute them here so no caller can
		// leave a server claiming a core it can no longer run on, or a
		// fingerprint that names the endpoint it used to have.
		s.Unsupported = domain.UnsupportedReasons(s)
		s.Fingerprint = domain.FingerprintOf(s)
		if endpointChanged {
			if s.Raw != "" {
				if next, ok := domain.RewriteURI(s.Raw, s); ok {
					s.Raw = next
				} else {
					s.Raw = ""
					out.LinkDropped = true
				}
			}
			if detachFromSubscriptions(st, s) {
				out.Detached = true
			}
		}
		out.Server = Summarize(s, false)
		out.Server.Selected = s.ID == st.Selection.SelectedServerID
		out.Server.Source = string(s.Source)
		return nil
	})
	if err != nil {
		return EditResult{}, err
	}
	out.Revision = final.Revision
	return out, nil
}

// applyEdit writes the set fields onto the server and reports whether anything
// the share link encodes changed. A name is not one of those: renaming a server
// leaves it the same tunnel.
func applyEdit(s *domain.Server, in EditServerInput) (bool, error) {
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return false, ErrEmptyServerName
		}
		if name != s.Name {
			// A name the reader chose, which a refresh must not take back.
			s.Renamed = true
		}
		s.Name = name
	}
	changed := false
	if in.Host != nil {
		host := strings.TrimSpace(*in.Host)
		if host == "" {
			return false, fmt.Errorf("%w: a server needs an address", ErrBadValue)
		}
		changed = changed || host != s.Host
		s.Host = host
	}
	if in.Port != nil {
		if *in.Port < 1 || *in.Port > 65535 {
			return false, ErrBadPort
		}
		changed = changed || *in.Port != s.Port
		s.Port = *in.Port
	}
	// A credential is only editable where the protocol has one: setting a UUID
	// on shadowsocks would store a field no core reads and no reader can see.
	if in.UUID != nil {
		if s.UUID == "" {
			return false, fmt.Errorf("%w: %s has no uuid", ErrNoEditableCred, s.Protocol)
		}
		changed = changed || *in.UUID != s.UUID
		s.UUID = *in.UUID
	}
	if in.Password != nil {
		if s.Password == "" {
			return false, fmt.Errorf("%w: %s has no password", ErrNoEditableCred, s.Protocol)
		}
		changed = changed || *in.Password != s.Password
		s.Password = *in.Password
	}
	if in.User != nil {
		if s.User == "" {
			return false, fmt.Errorf("%w: %s has no user", ErrNoEditableCred, s.Protocol)
		}
		changed = changed || *in.User != s.User
		s.User = *in.User
	}
	if in.PrivateKey != nil {
		if s.PrivateKey == "" {
			return false, fmt.Errorf("%w: %s has no private key", ErrNoEditableCred, s.Protocol)
		}
		changed = changed || *in.PrivateKey != s.PrivateKey
		s.PrivateKey = *in.PrivateKey
	}
	return changed, nil
}

// detachFromSubscriptions takes an edited server out of whatever subscription
// owns it and marks it manual, so the next refresh cannot replace it with the
// panel's version. It reports whether it had to.
func detachFromSubscriptions(st *store.State, s *domain.Server) bool {
	detached := false
	for _, sub := range st.Subscriptions {
		kept := sub.ServerIDs[:0]
		for _, id := range sub.ServerIDs {
			if id == s.ID {
				detached = true
				continue
			}
			kept = append(kept, id)
		}
		sub.ServerIDs = kept
	}
	if detached || s.Source != domain.SourceManual {
		detached = detached || s.Source == domain.SourceSubscription
		s.Source = domain.SourceManual
	}
	return detached
}
