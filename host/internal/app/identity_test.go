package app

import (
	"errors"
	"testing"
	"time"

	"noctis/internal/uuid"
)

func TestIdentityStartsEmpty(t *testing.T) {
	a := testApp(t)
	info, err := a.Identity()
	if err != nil {
		t.Fatal(err)
	}
	if info.ClientHWID != "" || info.Source != "none" {
		t.Errorf("got %+v, want empty none", info)
	}
}

func TestAdoptIdentity(t *testing.T) {
	a := testApp(t)
	a.Now = func() time.Time { return time.Unix(1700000000, 0) }
	id := uuid.New()
	info, err := a.AdoptIdentity("  " + id + "  ")
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if info.ClientHWID != id || info.Source != "adopted" {
		t.Errorf("got %+v", info)
	}
	if info.EnrolledAt != 1700000000 {
		t.Errorf("enrolledAt = %d", info.EnrolledAt)
	}
	// It persisted.
	again, _ := a.Identity()
	if again.ClientHWID != id || again.Source != "adopted" {
		t.Errorf("not persisted: %+v", again)
	}
}

func TestAdoptIdentityBadID(t *testing.T) {
	a := testApp(t)
	if _, err := a.AdoptIdentity("not-a-uuid"); !errors.Is(err, ErrBadHWID) {
		t.Errorf("err = %v, want ErrBadHWID", err)
	}
}

func TestGenerateIdentity(t *testing.T) {
	a := testApp(t)
	info, err := a.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if !uuid.Valid(info.ClientHWID) || info.Source != "generated" {
		t.Errorf("got %+v", info)
	}
	// A second generate rotates to a different id.
	second, _ := a.GenerateIdentity()
	if second.ClientHWID == info.ClientHWID {
		t.Errorf("generate did not rotate")
	}
}
