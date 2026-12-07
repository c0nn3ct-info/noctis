package app

import (
	"errors"
	"testing"
)

func TestRenameServer(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatal(err)
	}
	s, err := a.RenameServer("Amsterdam", "  Home NL  ")
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if s.Name != "Home NL" {
		t.Errorf("name = %q", s.Name)
	}
	// It resolves by the new name and no longer by the old.
	list, _ := a.ListServers()
	if list[0].Name != "Home NL" {
		t.Errorf("list = %+v", list)
	}
	if _, err := a.RenameServer("Amsterdam", "x"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("old name still resolves: %v", err)
	}
}

func TestRenameEmpty(t *testing.T) {
	a := testApp(t)
	a.AddServers([]string{linkNL})
	if _, err := a.RenameServer("Amsterdam", "   "); !errors.Is(err, ErrEmptyServerName) {
		t.Errorf("err = %v", err)
	}
}

func TestRenameMissing(t *testing.T) {
	a := testApp(t)
	if _, err := a.RenameServer("ghost", "x"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v", err)
	}
}

func TestRenameKeepsSelection(t *testing.T) {
	a := testApp(t)
	a.AddServers([]string{linkNL})
	list, _ := a.ListServers()
	if _, err := a.SelectServer(list[0].ID); err != nil {
		t.Fatal(err)
	}
	s, err := a.RenameServer(list[0].ID, "Chosen")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Selected {
		t.Errorf("rename dropped the selection: %+v", s)
	}
}
