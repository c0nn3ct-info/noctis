package app

import (
	"errors"
	"noctis/internal/service"
	"os"
	"strings"
	"testing"

	"noctis/internal/runtimefs"
)

const (
	linkNL = "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=ws&path=%2Fws&security=tls&sni=nl.example#Amsterdam"
	linkDE = "trojan://hunter2@de.example:443?sni=de.example#Frankfurt"
	linkUS = "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC"
)

func testApp(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	a, err := Open(Options{Env: runtimefs.Env{
		GOOS:    "darwin",
		Getenv:  func(k string) string { return map[string]string{"HOME": home}[k] },
		Stat:    os.Stat,
		OwnerOK: func(string, os.FileInfo) bool { return true },
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The installed service is looked for in a scratch root, not this machine.
	a.Service = fakeProbe{lay: service.DarwinLayout(t.TempDir())}
	return a
}

func TestAddServers(t *testing.T) {
	a := testApp(t)
	result, err := a.AddServers([]string{linkNL, linkDE, linkUS})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if result.Added() != 3 || result.Failed() {
		t.Fatalf("got %+v", result)
	}
	// A batch is one revision, not one per link: a store another process is
	// reading is never caught halfway through a forty-link paste.
	if result.Revision != 1 {
		t.Errorf("revision = %d, want 1", result.Revision)
	}
	servers, err := a.ListServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 3 || servers[0].Name != "Amsterdam" {
		t.Fatalf("got %+v", servers)
	}
	if servers[0].Source != "manual" {
		t.Errorf("source = %q", servers[0].Source)
	}
}

// The same tunnel under a different name is not a second server. A
// subscription that reorders its query string must not arrive as a copy of
// something the user already renamed.
func TestAddDetectsTheSameTunnel(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkDE}); err != nil {
		t.Fatal(err)
	}
	result, err := a.AddServers([]string{"trojan://hunter2@de.example:443?sni=de.example#A different name"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Outcome != AddedDuplicate {
		t.Fatalf("got %+v", result.Entries)
	}
	if result.Entries[0].Name != "Frankfurt" {
		t.Errorf("the duplicate should name the server already stored, got %q", result.Entries[0].Name)
	}
	servers, _ := a.ListServers()
	if len(servers) != 1 {
		t.Errorf("got %d servers", len(servers))
	}
}

// A panel placeholder is not stored: it would put a row in the list that can
// never connect, and the reason it appeared would be nowhere.
func TestAddRejectsPlaceholders(t *testing.T) {
	a := testApp(t)
	result, err := a.AddServers([]string{"trojan://x@0.0.0.0:1#Limit of devices reached"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Entries[0].Outcome != AddedSentinel || result.Entries[0].Hint != "hwid" {
		t.Fatalf("got %+v", result.Entries[0])
	}
	servers, _ := a.ListServers()
	if len(servers) != 0 {
		t.Errorf("the placeholder was stored: %+v", servers)
	}
}

// A bad link among good ones is reported; the good ones still land.
func TestAddMixedBatch(t *testing.T) {
	a := testApp(t)
	result, err := a.AddServers([]string{linkNL, "ftp://x:21", linkDE})
	if err != nil {
		t.Fatal(err)
	}
	if result.Added() != 2 || !result.Failed() {
		t.Fatalf("got %+v", result)
	}
	// The link itself is never echoed back with the reason.
	for _, e := range result.Entries {
		if strings.Contains(e.Error, "ftp://") {
			t.Errorf("the link was quoted back: %q", e.Error)
		}
	}
}

// A batch of nothing but failures still leaves the store alone.
func TestAddAllFailed(t *testing.T) {
	a := testApp(t)
	result, err := a.AddServers([]string{"nope", "ftp://x:21"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Added() != 0 || !result.Failed() {
		t.Fatalf("got %+v", result)
	}
	if result.Revision != 0 {
		t.Errorf("revision = %d, want the store untouched", result.Revision)
	}
}

func TestResolveServer(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkDE}); err != nil {
		t.Fatal(err)
	}
	servers, _ := a.ListServers()
	full := servers[0].ID

	for _, ref := range []string{full, full[:8], "Amsterdam"} {
		got, err := a.ResolveServer(ref)
		if err != nil {
			t.Fatalf("%q: %v", ref, err)
		}
		if got.ID != full {
			t.Errorf("%q resolved to %s", ref, got.ID)
		}
	}
	if _, err := a.ResolveServer("nope"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v, want ErrNoMatch", err)
	}
	if _, err := a.ResolveServer(""); !errors.Is(err, ErrNoMatch) {
		t.Errorf("empty ref: err = %v", err)
	}
	// A prefix under four characters is not a prefix: on a library of thirty
	// servers `rm a` should say what it is unsure about.
	if _, err := a.ResolveServer(full[:2]); !errors.Is(err, ErrNoMatch) {
		t.Errorf("short prefix: err = %v", err)
	}
}

func TestResolveAmbiguous(t *testing.T) {
	a := testApp(t)
	// Two servers with the same name: a name is not an identity.
	if _, err := a.AddServers([]string{
		"trojan://a@a.example:443#Same",
		"trojan://b@b.example:443#Same",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := a.ResolveServer("Same")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err = %v, want ErrAmbiguous", err)
	}
	// The message has to name the candidates, or the user cannot pick.
	if !strings.Contains(err.Error(), "Same (") {
		t.Errorf("err = %v, want it to list the matches", err)
	}
}

func TestRemoveServers(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkDE, linkUS}); err != nil {
		t.Fatal(err)
	}
	result, err := a.RemoveServers([]string{"Amsterdam", "NYC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 2 {
		t.Fatalf("removed %v", result.Removed)
	}
	servers, _ := a.ListServers()
	if len(servers) != 1 || servers[0].Name != "Frankfurt" {
		t.Errorf("what is left: %+v", servers)
	}
}

// A batch where the third name is a typo removes nothing, rather than two
// servers and an error.
func TestRemoveIsAllOrNothing(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkDE}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RemoveServers([]string{"Amsterdam", "typo"}); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("err = %v", err)
	}
	servers, _ := a.ListServers()
	if len(servers) != 2 {
		t.Errorf("a server was removed anyway: %+v", servers)
	}
}

// Removing the selected server clears the selection; a pick pointing at
// nothing would read as "selected: " everywhere.
func TestRemoveClearsSelection(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkDE}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SelectServer("Amsterdam"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RemoveServers([]string{"Amsterdam"}); err != nil {
		t.Fatal(err)
	}
	servers, _ := a.ListServers()
	for _, s := range servers {
		if s.Selected {
			t.Errorf("%s is still selected", s.Name)
		}
	}
}

func TestSelectServer(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkDE}); err != nil {
		t.Fatal(err)
	}
	picked, err := a.SelectServer("Frankfurt")
	if err != nil {
		t.Fatal(err)
	}
	if picked.Name != "Frankfurt" {
		t.Fatalf("picked %q", picked.Name)
	}
	servers, _ := a.ListServers()
	selected := 0
	for _, s := range servers {
		if s.Selected {
			selected++
		}
	}
	if selected != 1 {
		t.Errorf("%d servers are selected", selected)
	}
	if _, err := a.SelectServer("nope"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("err = %v", err)
	}
}

// A store that will not decode fails every library call rather than being
// quietly replaced with an empty one.
func TestLibraryOnCorruptStore(t *testing.T) {
	a := testApp(t)
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ListServers(); err == nil {
		t.Error("ListServers succeeded on a corrupt store")
	}
	if _, err := a.AddServers([]string{linkNL}); err == nil {
		t.Error("AddServers succeeded on a corrupt store")
	}
	if _, err := a.RemoveServers([]string{"x"}); err == nil {
		t.Error("RemoveServers succeeded on a corrupt store")
	}
	if _, err := a.SelectServer("x"); err == nil {
		t.Error("SelectServer succeeded on a corrupt store")
	}
	if _, err := a.ResolveServer("x"); err == nil {
		t.Error("ResolveServer succeeded on a corrupt store")
	}
}

// A removal can be taken back, once, within the process (§5.8). The record goes
// back with its id, so anything that referred to it still does.
func TestUndoRemove(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL, linkUS}); err != nil {
		t.Fatalf("add: %v", err)
	}
	before, _ := a.ListServers()
	if len(before) != 2 {
		t.Fatalf("seeded %d servers", len(before))
	}
	id := before[0].ID
	if _, err := a.RemoveServers([]string{id}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if list, _ := a.ListServers(); len(list) != 1 {
		t.Fatalf("after remove: %d", len(list))
	}
	n, err := a.UndoRemove()
	if err != nil || n != 1 {
		t.Fatalf("undo = %d, %v", n, err)
	}
	after, _ := a.ListServers()
	if len(after) != 2 {
		t.Fatalf("after undo: %d", len(after))
	}
	var found bool
	for _, s := range after {
		if s.ID == id {
			found = true
		}
	}
	if !found {
		t.Error("the server came back with a different id")
	}
	// Only one step: a second undo has nothing behind it.
	if _, err := a.UndoRemove(); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("a second undo = %v, want ErrNothingToUndo", err)
	}
	// A removal that failed leaves nothing to undo.
	if _, err := a.RemoveServers([]string{"no-such-server"}); err == nil {
		t.Fatal("removing a missing server did not error")
	}
	if _, err := a.UndoRemove(); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("undo after a failed removal = %v", err)
	}
	// A server whose place was taken again is not stored twice.
	list, _ := a.ListServers()
	if _, err := a.RemoveServers([]string{list[0].ID}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := a.AddServers([]string{linkNL, linkUS}); err != nil {
		t.Fatalf("re-add: %v", err)
	}
	restored, err := a.UndoRemove()
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	final, _ := a.ListServers()
	if len(final) != 2 {
		t.Errorf("undo over a re-added server left %d (restored %d)", len(final), restored)
	}
}
