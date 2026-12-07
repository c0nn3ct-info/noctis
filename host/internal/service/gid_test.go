package service

import "testing"

func TestPickGIDReusesExisting(t *testing.T) {
	f := newFake()
	f.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "PrimaryGroupID: 380\n", nil)
	gid, created, err := PickGID(f)
	if err != nil || gid != 380 || created {
		t.Fatalf("gid %d created %v (%v)", gid, created, err)
	}
	if f.ranPrefix("dscl", ".", "-create") {
		t.Error("an existing group was created again")
	}
}

func groupsAndUsers(f *fakeSystem, groups, users string) {
	f.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
	f.on("dscl . -list /Groups PrimaryGroupID", groups, nil)
	f.on("dscl . -list /Users UniqueID", users, nil)
	f.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 2 && argv[2] == "-create" {
			return "", nil, true
		}
		return "", nil, false
	}
}

func TestPickGIDSkipsTakenIDs(t *testing.T) {
	f := newFake()
	groupsAndUsers(f, "a 380\nb 381\nc 382\nd    383\nstaff 20\n", "_x 384\nivan 501\n")
	gid, created, err := PickGID(f)
	if err != nil || gid != 385 || !created {
		t.Fatalf("gid %d created %v (%v)", gid, created, err)
	}
	for _, argv := range [][]string{
		{"dscl", ".", "-create", "/Groups/noctis-gw"},
		{"dscl", ".", "-create", "/Groups/noctis-gw", "PrimaryGroupID", "385"},
		{"dscl", ".", "-create", "/Groups/noctis-gw", "RealName", "Noctis gateway"},
		{"dscl", ".", "-create", "/Groups/noctis-gw", "Password", "*"},
	} {
		if !f.ran(argv...) {
			t.Errorf("did not run %q", argv)
		}
	}
}

func TestPickGIDFallsBackTo300Range(t *testing.T) {
	f := newFake()
	var groups string
	for id := 380; id <= 399; id++ {
		groups += "g " + itoa(id) + "\n"
	}
	groupsAndUsers(f, groups+"h 300\n", "")
	gid, _, err := PickGID(f)
	if err != nil || gid != 301 {
		t.Fatalf("gid %d (%v)", gid, err)
	}
}

func TestPickGIDNoneFree(t *testing.T) {
	f := newFake()
	var groups string
	for id := 300; id <= 499; id++ {
		groups += "g " + itoa(id) + "\n"
	}
	groupsAndUsers(f, groups, "")
	if _, _, err := PickGID(f); err == nil {
		t.Fatal("picked a gid from a full range")
	}
}

func TestPickGIDListFails(t *testing.T) {
	f := newFake()
	f.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
	f.on("dscl . -list /Groups PrimaryGroupID", "", errNotFound)
	if _, _, err := PickGID(f); err == nil {
		t.Fatal("picked a gid without reading the groups")
	}
}

func TestPickGIDUnreadableExisting(t *testing.T) {
	f := newFake()
	f.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "PrimaryGroupID:\n", nil)
	if _, _, err := PickGID(f); err == nil {
		t.Fatal("an unreadable existing group was accepted")
	}
}

func TestPickGIDCreateFails(t *testing.T) {
	f := newFake()
	groupsAndUsers(f, "", "")
	f.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 2 && argv[2] == "-create" {
			return "", errNotFound, true
		}
		return "", nil, false
	}
	if _, _, err := PickGID(f); err == nil {
		t.Fatal("a failed create was reported as made")
	}
}
