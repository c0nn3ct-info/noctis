package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"noctis/internal/domain"
)

// An edit changes the fields and the two things derived from them, and says
// what else it had to do to keep the change (§5.7).
func TestEditServerEndpoint(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ := a.ListServers()
	id := list[0].ID
	before, _ := a.ResolveServer(id)
	oldPrint, oldRaw := before.Fingerprint, before.Raw
	if oldRaw == "" {
		t.Fatal("the fixture has no share link to lose")
	}

	host, port := "nl2.example", 8443
	res, err := a.EditServer(id, EditServerInput{Host: &host, Port: &port})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	after, _ := a.ResolveServer(id)
	if after.Host != host || after.Port != port {
		t.Errorf("the edit did not take: %s:%d", after.Host, after.Port)
	}
	if after.Fingerprint == oldPrint {
		t.Error("the fingerprint still names the old endpoint")
	}
	// The link follows the edit rather than being dropped or left stale: it
	// describes where the server is now, and the query the panel sent is still
	// in it.
	if res.LinkDropped {
		t.Error("the link was dropped instead of rewritten")
	}
	if !strings.Contains(after.Raw, "nl2.example:8443") {
		t.Errorf("the link did not follow the edit: %q", after.Raw)
	}
	if !strings.Contains(after.Raw, "path=%2Fws") {
		t.Errorf("the panel's query was lost: %q", after.Raw)
	}
	if after.Raw == oldRaw {
		t.Errorf("the link did not change at all: %q", after.Raw)
	}
	// It parses back to this server.
	back, err := domain.ParseURI(after.Raw)
	if err != nil {
		t.Fatalf("the rewritten link does not parse: %v (%s)", err, after.Raw)
	}
	if back.Host != host || back.Port != port || back.UUID != after.UUID {
		t.Errorf("the rewritten link is a different server: %+v", back)
	}

	// A name is not part of the link, so changing it keeps one.
	if _, err := a.AddServers([]string{linkUS}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ = a.ListServers()
	var other string
	for _, s := range list {
		if s.ID != id {
			other = s.ID
		}
	}
	name := "renamed"
	if res, err := a.EditServer(other, EditServerInput{Name: &name}); err != nil || res.LinkDropped {
		t.Errorf("a rename dropped the link: %v %v", err, res.LinkDropped)
	}
	if s, _ := a.ResolveServer(other); s.Name != "renamed" || s.Raw == "" {
		t.Errorf("rename: name=%q raw=%q", s.Name, s.Raw)
	}
}

// The values an edit will not take, each named rather than lumped together.
func TestEditServerRefusals(t *testing.T) {
	a := testApp(t)
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ := a.ListServers()
	id := list[0].ID

	empty := "  "
	if _, err := a.EditServer(id, EditServerInput{Name: &empty}); !errors.Is(err, ErrEmptyServerName) {
		t.Errorf("empty name = %v", err)
	}
	if _, err := a.EditServer(id, EditServerInput{Host: &empty}); !errors.Is(err, ErrBadValue) {
		t.Errorf("empty host = %v", err)
	}
	for _, bad := range []int{0, -1, 70000} {
		if _, err := a.EditServer(id, EditServerInput{Port: &bad}); !errors.Is(err, ErrBadPort) {
			t.Errorf("port %d = %v", bad, err)
		}
	}
	// A credential the protocol does not have is refused rather than stored
	// where nothing reads it.
	pw := "x"
	if _, err := a.EditServer(id, EditServerInput{Password: &pw}); !errors.Is(err, ErrNoEditableCred) {
		t.Errorf("password on vless = %v", err)
	}
	user := "x"
	if _, err := a.EditServer(id, EditServerInput{User: &user}); !errors.Is(err, ErrNoEditableCred) {
		t.Errorf("user on vless = %v", err)
	}
	// The one it does have is taken.
	uuid := "11111111-2222-3333-4444-555555555555"
	if _, err := a.EditServer(id, EditServerInput{UUID: &uuid}); err != nil {
		t.Errorf("uuid on vless = %v", err)
	}
	if s, _ := a.ResolveServer(id); s.UUID != uuid {
		t.Errorf("uuid = %q", s.UUID)
	}
	// A shadowsocks server has a password and no uuid.
	if _, err := a.AddServers([]string{linkUS}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ = a.ListServers()
	var ss string
	for _, s := range list {
		if s.Protocol == "shadowsocks" {
			ss = s.ID
		}
	}
	if ss == "" {
		t.Fatal("no shadowsocks server in the library")
	}
	if _, err := a.EditServer(ss, EditServerInput{UUID: &uuid}); !errors.Is(err, ErrNoEditableCred) {
		t.Errorf("uuid on shadowsocks = %v", err)
	}
	if _, err := a.EditServer(ss, EditServerInput{Password: &pw}); err != nil {
		t.Errorf("password on shadowsocks = %v", err)
	}
	// A reference that names nothing.
	if _, err := a.EditServer("no-such", EditServerInput{Name: &pw}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("missing ref = %v", err)
	}
}

// An edited subscription server leaves the subscription, so the next refresh
// cannot replace it with the panel's version and drop the edit (§5.7).
func TestEditServerDetachesFromItsSubscription(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE + "\n"
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL}); err != nil {
		t.Fatalf("add subscription: %v", err)
	}
	list, _ := a.ListServers()
	if len(list) != 2 {
		t.Fatalf("the subscription brought %d servers", len(list))
	}
	var id string
	for _, s := range list {
		if s.Source == "subscription" {
			id = s.ID
		}
	}
	if id == "" {
		t.Fatalf("nothing came from the subscription: %+v", list)
	}
	host := "moved.example"
	res, err := a.EditServer(id, EditServerInput{Host: &host})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if !res.Detached {
		t.Error("the edit did not detach the server")
	}
	after, _ := a.ResolveServer(id)
	if after.Source != domain.SourceManual {
		t.Errorf("source = %q, want manual", after.Source)
	}
	// The refresh brings the panel's version back and leaves the edited one.
	if _, err := a.RefreshAll(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	final, _ := a.ListServers()
	if len(final) != 3 {
		t.Errorf("after refresh: %d servers, want the edited one plus the panel's two", len(final))
	}
	edited, err := a.ResolveServer(id)
	if err != nil || edited.Host != host {
		t.Errorf("the refresh took the edit back: %v %+v", err, edited)
	}
	// A manual server has no subscription to leave.
	if _, err := a.AddServers([]string{linkUS}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ = a.ListServers()
	var manual string
	for _, s := range list {
		if s.Protocol == "shadowsocks" {
			manual = s.ID
		}
	}
	h2 := "elsewhere.example"
	res, err = a.EditServer(manual, EditServerInput{Host: &h2})
	if err != nil {
		t.Fatalf("edit manual: %v", err)
	}
	if res.Detached {
		t.Error("a manual server reported that it detached")
	}
}

// A wireguard server's credential is its private key, and editing one keeps a
// link that describes it.
func TestEditServerWireGuard(t *testing.T) {
	a := testApp(t)
	const wg = "wireguard://cHJpdmF0ZWtleQ@wg.example:51820?publickey=cGVlcmtleQ&address=10.0.0.2%2F32&mtu=1420#WG"
	if _, err := a.AddServers([]string{wg}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ := a.ListServers()
	id := list[0].ID
	host := "moved.example"
	key := "bmV3a2V5"
	res, err := a.EditServer(id, EditServerInput{Host: &host, PrivateKey: &key})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if res.LinkDropped {
		t.Error("a wireguard link was dropped rather than rewritten")
	}
	after, _ := a.ResolveServer(id)
	if after.Host != host || after.PrivateKey != key {
		t.Errorf("the edit did not land: %s %q", after.Host, after.PrivateKey)
	}
	back, err := domain.ParseURI(after.Raw)
	if err != nil {
		t.Fatalf("the rewritten link does not parse: %v (%s)", err, after.Raw)
	}
	if back.Host != host || back.PrivateKey != key || back.PeerPublicKey != after.PeerPublicKey {
		t.Errorf("the rewritten link is a different tunnel: %+v", back)
	}
	if len(back.LocalAddress) != 1 || back.MTU != 1420 {
		t.Errorf("the query the panel sent was lost: %+v", back)
	}
	// A protocol with no private key is refused one.
	if _, err := a.AddServers([]string{linkNL}); err != nil {
		t.Fatalf("add: %v", err)
	}
	list, _ = a.ListServers()
	var vless string
	for _, s := range list {
		if s.Protocol == "vless" {
			vless = s.ID
		}
	}
	if _, err := a.EditServer(vless, EditServerInput{PrivateKey: &key}); !errors.Is(err, ErrNoEditableCred) {
		t.Errorf("a private key on vless = %v", err)
	}
}
