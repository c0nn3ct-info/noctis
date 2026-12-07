package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/backup"
	"noctis/internal/store"
	"noctis/internal/testcore"
)

func TestExportAndImportRoundTrip(t *testing.T) {
	a, f := subsApp(t)
	f.bodies[subURL] = linkNL + "\n" + linkDE
	f.headers[subURL] = http.Header{"Routing": {"happ://routing/onadd/" + b64(`{"GlobalProxy":"true","ProxySites":["geosite:youtube"]}`)}, "Routing-Enable": {"true"}}
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddServers([]string{linkUS}); err != nil {
		t.Fatal(err)
	}
	data, err := a.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"kind": "noctis-backup"`) || !strings.Contains(string(data), "hunter2") {
		t.Errorf("export:\n%s", data)
	}

	// Into a fresh installation: everything arrives once, ids and all.
	fresh, _ := subsApp(t)
	res, err := fresh.ImportBackup(data, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || res.Kind != "backup" || res.Servers != (backup.Counts{Added: 3}) || res.Subscriptions != (backup.Counts{Added: 1}) || res.Profiles != (backup.Counts{Added: 1}) {
		t.Errorf("result = %+v", res)
	}
	if res.Identity != backup.IdentityApplied || res.Revision != 1 {
		t.Errorf("identity %q revision %d", res.Identity, res.Revision)
	}
	src, _ := a.Store.Read()
	dst, _ := fresh.Store.Read()
	if dst.Identity.ClientHWID != src.Identity.ClientHWID || dst.Identity.Source != "adopted" {
		t.Errorf("identity = %+v", dst.Identity)
	}
	for i := range src.Servers {
		if dst.Servers[i].ID != src.Servers[i].ID || dst.Servers[i].Fingerprint != src.Servers[i].Fingerprint || dst.Servers[i].Source != src.Servers[i].Source {
			t.Errorf("server %d differs: %+v vs %+v", i, dst.Servers[i], src.Servers[i])
		}
	}
	if dst.Subscriptions[0].ID != src.Subscriptions[0].ID || len(dst.Subscriptions[0].ServerIDs) != 2 || dst.RoutingProfiles[0].SourceSubscriptionID != src.Subscriptions[0].ID {
		t.Errorf("links: %+v %+v", dst.Subscriptions[0], dst.RoutingProfiles[0])
	}
	// The pick landed on the first server, and the import did not touch the
	// preferences.
	if dst.Selection.SelectedServerID != src.Servers[0].ID || dst.Preferences.PreferredCore != "auto" {
		t.Errorf("selection %q prefs %+v", dst.Selection.SelectedServerID, dst.Preferences)
	}
	// Again: idempotent, and no write.
	res, err = fresh.ImportBackup(data, ImportOptions{})
	if err != nil || res.Changes() || res.Revision != 1 {
		t.Errorf("second import: %+v %v", res, err)
	}
	// What the fresh installation exports reads back into the original with
	// nothing to do.
	back, _ := fresh.ExportBackup()
	res, err = a.ImportBackup(back, ImportOptions{})
	if err != nil || res.Changes() {
		t.Errorf("back-import: %+v %v", res, err)
	}
}

func TestImportPreviewWritesNothing(t *testing.T) {
	a, _ := subsApp(t)
	data := []byte(`{"kind":"noctis-backup","format":1,"servers":[{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","protocol":"trojan","name":"T","host":"t.example","port":443,"raw":"trojan://pw@t.example:443","password":"pw"}],"clientHwid":"HW-1","settings":{"preferredCore":"xray"}}`)
	res, err := a.ImportBackup(data, ImportOptions{Preview: true, Options: backup.Options{IncludeSettings: true}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied || res.Revision != 0 || res.Servers.Added != 1 || res.Identity != backup.IdentityApplied || len(res.Settings) != 1 || !res.Changes() {
		t.Errorf("preview = %+v", res)
	}
	servers, _ := a.ListServers()
	if len(servers) != 0 {
		t.Error("the preview wrote servers")
	}
	st, _ := a.Store.Read()
	if st.Identity.ClientHWID != "" || st.Preferences.PreferredCore != "auto" {
		t.Error("the preview wrote the identity or settings")
	}
	// Applying honours the options.
	res, err = a.ImportBackup(data, ImportOptions{Options: backup.Options{IncludeSettings: true}})
	if err != nil || !res.Applied {
		t.Fatal(err)
	}
	st, _ = a.Store.Read()
	if st.Preferences.PreferredCore != "xray" || st.Identity.ClientHWID != "HW-1" {
		t.Errorf("state = %+v %+v", st.Preferences, st.Identity)
	}
}

func TestImportProfileFile(t *testing.T) {
	a, _ := subsApp(t)
	data := []byte(`{"kind":"noctis-routing-profile","format":1,"name":"Work","routing":{"proxyDomains":["a.example"],"directDomains":[],"blockDomains":[]}}`)
	res, err := a.ImportBackup(data, ImportOptions{Preview: true})
	if err != nil || res.Kind != "profile" || res.Profiles.Added != 1 || res.Applied {
		t.Fatalf("preview = %+v %v", res, err)
	}
	res, err = a.ImportBackup(data, ImportOptions{})
	if err != nil || !res.Applied || res.AddedProfiles[0] != "Work" {
		t.Fatalf("import = %+v %v", res, err)
	}
	st, _ := a.Store.Read()
	if len(st.RoutingProfiles) != 1 || st.RoutingProfiles[0].Source != "user" {
		t.Errorf("profiles = %+v", st.RoutingProfiles)
	}
}

func TestImportRejects(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.ImportBackup([]byte("not a file"), ImportOptions{}); !errors.Is(err, backup.ErrUnknown) {
		t.Errorf("err = %v", err)
	}
	if _, err := a.ImportBackup([]byte(`{"kind":"noctis-backup","format":9}`), ImportOptions{}); !errors.Is(err, backup.ErrFutureFormat) {
		t.Errorf("err = %v", err)
	}
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := []byte(`{"kind":"noctis-backup","format":1}`)
	if _, err := a.ImportBackup(good, ImportOptions{}); err == nil {
		t.Error("import on a corrupt store succeeded")
	}
	if _, err := a.ImportBackup(good, ImportOptions{Preview: true}); err == nil {
		t.Error("preview on a corrupt store succeeded")
	}
	if _, err := a.ExportBackup(); err == nil {
		t.Error("export on a corrupt store succeeded")
	}
	if _, err := a.WriteBackup("", false); err == nil {
		t.Error("write on a corrupt store succeeded")
	}
}

func TestWriteBackup(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.AddServers([]string{linkDE}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	got, err := a.WriteBackup(path, false)
	if err != nil || got != path {
		t.Fatalf("got %q %v", got, err)
	}
	if p := testcore.OwnerOnly(path); p != "" {
		t.Errorf("%s: the file holds credentials", p)
	}
	var doc map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &doc); err != nil || doc["kind"] != "noctis-backup" {
		t.Errorf("file = %s", data)
	}
	// Never over an existing file unless asked.
	if _, err := a.WriteBackup(path, false); !errors.Is(err, ErrExists) {
		t.Errorf("err = %v", err)
	}
	if _, err := a.WriteBackup(path, true); err != nil {
		t.Errorf("overwrite: %v", err)
	}
	// The default name is dated, in the working directory.
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	got, err = a.WriteBackup("", false)
	if err != nil || filepath.Base(got) != "noctis-backup-2026-09-06.json" || filepath.Dir(got) != mustEval(dir) {
		t.Errorf("default: %q %v", got, err)
	}
	// A directory that cannot be written is an error, not a silent no-op.
	if _, err := a.WriteBackup(filepath.Join(dir, "missing", "x.json"), false); err == nil {
		t.Error("want a write failure")
	}
}

func mustEval(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return p
	}
	return r
}

var _ = store.NewState

// A working directory that no longer exists cannot anchor a relative path.
func TestWriteBackupWithoutAWorkingDirectory(t *testing.T) {
	a, _ := subsApp(t)
	old := absPath
	absPath = func(string) (string, error) { return "", errors.New("no working directory") }
	t.Cleanup(func() { absPath = old })
	if _, err := a.WriteBackup("relative.json", false); err == nil || err.Error() != "no working directory" {
		t.Errorf("err = %v", err)
	}
}
