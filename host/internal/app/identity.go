package app

import (
	"errors"
	"fmt"
	"strings"

	"noctis/internal/store"
	"noctis/internal/uuid"
)

// The device identity a panel keys its device slot on. It is generated once on
// first subscription use and never rotated silently; these calls make the two
// deliberate changes the plan allows (§3.9): adopting another installation's id
// from a backup, and generating a fresh one on purpose.

// IdentityInfo is the identity as shown.
type IdentityInfo struct {
	ClientHWID string `json:"clientHwid"`
	Source     string `json:"source"` // generated | adopted | none
	EnrolledAt int64  `json:"enrolledAt,omitempty"`
}

// Identity reads the current device identity without creating one.
func (a *App) Identity() (IdentityInfo, error) {
	st, err := a.Store.Read()
	if err != nil {
		return IdentityInfo{}, err
	}
	return IdentityInfo{ClientHWID: st.Identity.ClientHWID, Source: st.Identity.Source, EnrolledAt: st.Identity.EnrolledAt}, nil
}

// ErrBadHWID rejects an identity that is not a device id we would generate.
var ErrBadHWID = errors.New("not a device id")

// AdoptIdentity takes an explicit device id, marking it adopted so a later
// export says it came from elsewhere. It replaces whatever is here.
func (a *App) AdoptIdentity(hwid string) (IdentityInfo, error) {
	hwid = strings.TrimSpace(hwid)
	if !uuid.Valid(hwid) {
		return IdentityInfo{}, fmt.Errorf("%w: %q", ErrBadHWID, hwid)
	}
	st, err := a.Store.Update(0, func(st *store.State) error {
		st.Identity = store.Identity{ClientHWID: hwid, Source: "adopted", EnrolledAt: a.now().Unix()}
		return nil
	})
	if err != nil {
		return IdentityInfo{}, err
	}
	return IdentityInfo{ClientHWID: st.Identity.ClientHWID, Source: st.Identity.Source, EnrolledAt: st.Identity.EnrolledAt}, nil
}

// GenerateIdentity makes a fresh device id on purpose, replacing whatever is
// here. Unlike first use, this is an explicit rotation the user asked for.
func (a *App) GenerateIdentity() (IdentityInfo, error) {
	st, err := a.Store.Update(0, func(st *store.State) error {
		st.Identity = store.Identity{ClientHWID: uuid.New(), Source: "generated", EnrolledAt: a.now().Unix()}
		return nil
	})
	if err != nil {
		return IdentityInfo{}, err
	}
	return IdentityInfo{ClientHWID: st.Identity.ClientHWID, Source: st.Identity.Source, EnrolledAt: st.Identity.EnrolledAt}, nil
}
