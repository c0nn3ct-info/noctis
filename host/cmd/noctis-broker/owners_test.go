package main

import (
	"strconv"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// withOwnerGOOS runs the owner rules of goos, whatever machine runs the test.
func withOwnerGOOS(t *testing.T, goos string) {
	t.Helper()
	old := ownerGOOS
	t.Cleanup(func() { ownerGOOS = old })
	ownerGOOS = goos
}

// uidOwners is an owner list of uids, the unix form.
func uidOwners(uids ...int) ownerList {
	var o ownerList
	for _, u := range uids {
		o = append(o, strconv.Itoa(u))
	}
	return o
}

// Unix owners are uids; anything else, or a negative one, is refused.
func TestOwnerFlagUnix(t *testing.T) {
	withOwnerGOOS(t, "linux")
	var o ownerList
	for _, v := range []string{"501", " 0 ", "007"} {
		if err := o.Set(v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	if got := strings.Join(o, ","); got != "501,0,7" {
		t.Errorf("parsed %q", got)
	}
	for _, v := range []string{"nobody", "-3", "", "S-1-5-18"} {
		if err := o.Set(v); err == nil || !strings.Contains(err.Error(), "not a uid") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// Windows owners are SIDs, written S-1-…; a uid, a name or an SDDL
// abbreviation is refused.
func TestOwnerFlagWindows(t *testing.T) {
	withOwnerGOOS(t, "windows")
	var o ownerList
	for _, v := range []string{"S-1-5-21-1004336348-1177238915-682003330-1001", " S-1-5-18 "} {
		if err := o.Set(v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	if got := strings.Join(o, ","); got != "S-1-5-21-1004336348-1177238915-682003330-1001,S-1-5-18" {
		t.Errorf("parsed %q", got)
	}
	for _, v := range []string{"501", "nobody", "", "BA", "SY", "S-1-", "S-1-5-", "S-1-5-21-x", "S-1-5-18 extra"} {
		if err := o.Set(v); err == nil || !strings.Contains(err.Error(), "not a SID") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// Root and each named uid may drive a unix broker; nobody else may, and a
// peer with no uid never matches.
func TestOwnerOfUnix(t *testing.T) {
	withOwnerGOOS(t, "darwin")
	auth := ownerOf(uidOwners(501, 502))
	for _, uid := range []int{0, 501, 502} {
		if err := auth(privileged.Peer{UID: uid}); err != nil {
			t.Errorf("uid %d was refused: %v", uid, err)
		}
	}
	for _, p := range []privileged.Peer{{UID: 503}, {UID: -1}, {UID: -1, SID: "S-1-5-18", System: true, Admin: true}} {
		if err := auth(p); err == nil {
			t.Errorf("%+v was authorized", p)
		}
	}
}

// LocalSystem, an elevated Administrator and each named SID may drive a
// Windows broker; another user may not, and a uid means nothing there.
func TestOwnerOfWindows(t *testing.T) {
	withOwnerGOOS(t, "windows")
	owner := "S-1-5-21-1004336348-1177238915-682003330-1001"
	auth := ownerOf(ownerList{owner})
	for _, p := range []privileged.Peer{
		{UID: -1, SID: "S-1-5-18", System: true},
		{UID: -1, SID: "S-1-5-21-1004336348-1177238915-682003330-500", Admin: true},
		{UID: -1, SID: owner},
		{UID: -1, SID: strings.ToLower(owner)},
	} {
		if err := auth(p); err != nil {
			t.Errorf("%+v was refused: %v", p, err)
		}
	}
	for _, p := range []privileged.Peer{
		{UID: -1, SID: "S-1-5-21-1004336348-1177238915-682003330-1002"},
		{UID: -1},
		{UID: 0},
		{UID: 1001},
		{UID: -1, SID: "S-1-5-18"}, // the SID alone is not System: only peerOf sets that
	} {
		if err := auth(p); err == nil {
			t.Errorf("%+v was authorized", p)
		}
	}
}

// The service definitions name owners by uid; a SID list cannot be written
// into one.
func TestOwnerUIDs(t *testing.T) {
	got, err := uidOwners(1000, 1001).uids()
	if err != nil || len(got) != 2 || got[0] != 1000 || got[1] != 1001 {
		t.Errorf("uids = %v, %v", got, err)
	}
	if _, err := (ownerList{"S-1-5-18"}).uids(); err == nil {
		t.Error("a SID was written as a uid")
	}
}
