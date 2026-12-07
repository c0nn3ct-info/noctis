package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/testcore"
)

const extensionBackup = `{"kind":"noctis-backup","format":1,"exportedAt":"2026-09-01T10:00:00.000Z","schemaVersion":3,
  "servers":[{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","protocol":"trojan","name":"Frankfurt","host":"de.example","port":443,"raw":"trojan://hunter2@de.example:443?sni=de.example#Frankfurt","password":"hunter2","security":{"kind":"tls","serverName":"de.example"}},
             {"id":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","protocol":"shadowsocks","name":"NYC","host":"1.2.3.4","port":8388,"raw":"ss://aes-256-gcm:pw@1.2.3.4:8388#NYC","method":"aes-256-gcm","password":"pw"}],
  "subscriptions":[{"id":"cccccccc-cccc-4ccc-8ccc-cccccccccccc","name":"Panel","url":"https://panel.example/sub","lastFetched":1756720000000,"intervalMs":86400000,"serverIds":["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"]}],
  "routingProfiles":[{"id":"dddddddd-dddd-4ddd-8ddd-dddddddddddd","name":"Work","source":"user","routing":{"proxyDomains":["a.example"],"directDomains":[],"blockDomains":[]},"createdAt":1756720000000,"updatedAt":1756720000000}],
  "settings":{"theme":"light","accent":"cyan","language":"ru","webrtcLeakMitigation":true,"keepServerOnSubscriptionDrop":false,"preferredCore":"xray","speedUnit":"bits","showLatency":true,"clipboardWatch":true},
  "clientHwid":"HW-BROWSER"}`

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackupImportPreviewAndApply(t *testing.T) {
	sandbox(t)
	path := writeTemp(t, "b.json", extensionBackup)
	out, errw, code := exec(t, "backup", "import", "--preview", path)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	for _, want := range []string{"Import preview (nothing written)", "servers: +2 added", "+ Frankfurt", "subscriptions: +1 added", "routing profiles: +1 added",
		"device id: taken from the file", "selected: Frankfurt", "browser settings carried for the next export: accent, webrtcLeakMitigation, clipboardWatch"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "setting ") {
		t.Errorf("settings applied without the flag:\n%s", out)
	}
	if o, _, _ := exec(t, "ls", "--json"); strings.TrimSpace(o) != "[]" {
		t.Errorf("the preview wrote servers: %s", o)
	}

	out, _, code = exec(t, "backup", "import", "--include-settings", path)
	if code != exitOK || !strings.Contains(out, "Imported:") || !strings.Contains(out, "setting preferredCore: auto → xray") || !strings.Contains(out, "setting theme: dark → light") {
		t.Errorf("exit %d, out:\n%s", code, out)
	}
	out, _, _ = exec(t, "ls")
	if !strings.Contains(out, "Subscription «Panel» · 1 servers") || !strings.Contains(out, "Manual · 1 servers") || !strings.HasPrefix(strings.Split(out, "\n")[1], "*") {
		t.Errorf("ls after import:\n%s", out)
	}
	// Again: nothing to do, and the JSON says so.
	out, _, code = exec(t, "backup", "import", "--json", path)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Applied  bool
		Identity string
		Servers  struct{ Added, Unchanged int }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || !got.Applied || got.Servers.Added != 0 || got.Servers.Unchanged != 2 || got.Identity != "kept" {
		t.Errorf("got %+v (%v): %s", got, err, out)
	}
}

func TestBackupImportFromStdinAndRejects(t *testing.T) {
	sandbox(t)
	old := stdin
	stdin = strings.NewReader(`{"kind":"noctis-routing-profile","format":1,"name":"Home","routing":{"directDomains":["lan.example"]}}`)
	t.Cleanup(func() { stdin = old })
	out, _, code := exec(t, "backup", "import", "-")
	if code != exitOK || !strings.Contains(out, "routing profiles: +1 added") || !strings.Contains(out, "+ Home") {
		t.Errorf("exit %d, out:\n%s", code, out)
	}
	junk := writeTemp(t, "junk.json", "not a backup")
	if _, errw, code := exec(t, "backup", "import", junk); code != exitError || !strings.Contains(errw, "not a noctis backup") {
		t.Errorf("junk: exit %d, stderr %q", code, errw)
	}
	future := writeTemp(t, "future.json", `{"kind":"noctis-backup","format":7}`)
	if _, errw, code := exec(t, "backup", "import", future); code != exitError || !strings.Contains(errw, "newer version") {
		t.Errorf("future: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "backup", "import", filepath.Join(t.TempDir(), "missing.json")); code != exitError || !strings.Contains(errw, "missing.json") {
		t.Errorf("missing: exit %d, stderr %q", code, errw)
	}
	stdin = strings.NewReader(strings.Repeat("x", int(maxStdin)+1))
	if _, errw, code := exec(t, "backup", "import", "-"); code != exitError || !strings.Contains(errw, "larger than") {
		t.Errorf("oversized: exit %d, stderr %q", code, errw)
	}
	stdin = failReader{}
	if _, _, code := exec(t, "backup", "import", "-"); code != exitError {
		t.Errorf("read failure: exit %d", code)
	}
	empty := writeTemp(t, "empty.json", `{"kind":"noctis-backup","format":1}`)
	if out, _, code := exec(t, "backup", "import", empty); code != exitOK || !strings.Contains(out, "nothing to merge") {
		t.Errorf("empty: exit %d, out %q", code, out)
	}
	// Lossy and invalid entries are listed, and the kept device id is said.
	exec(t, "backup", "import", writeTemp(t, "id.json", `{"kind":"noctis-backup","format":1,"clientHwid":"HW-1"}`))
	mixed := writeTemp(t, "mixed.json", `{"kind":"noctis-backup","format":1,"clientHwid":"HW-2","servers":[{"id":"x"}],
	  "routingProfiles":[{"id":"eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee","name":"Orphan","source":"imported","sourceSubscriptionId":"gone","routing":{}}],
	  "settings":{"theme":"system"}}`)
	out, _, code = exec(t, "backup", "import", "--include-settings", mixed)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"device id: kept", "invalid: server 1: not a server entry", `note: routing profile "Orphan"`, `note: theme "system"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, code = exec(t, "backup", "import", "--adopt-identity", mixed)
	if code != exitOK || !strings.Contains(out, "device id: adopted") {
		t.Errorf("adopt: exit %d, out:\n%s", code, out)
	}
}

func TestBackupExport(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	out, errw, code := exec(t, "backup", "export", "--out", path)
	if code != exitOK || !strings.Contains(out, "written "+path) {
		t.Fatalf("exit %d, out %q, stderr %q", code, out, errw)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "hunter2") || !strings.Contains(string(data), `"kind": "noctis-backup"`) {
		t.Errorf("file: %v\n%s", err, data)
	}
	if p := testcore.OwnerOnly(path); p != "" {
		t.Errorf("backup file: %s", p)
	}
	// Not over an existing file unless forced.
	if _, errw, code := exec(t, "backup", "export", "--out", path); code != exitError || !strings.Contains(errw, "already exists") {
		t.Errorf("exists: exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "backup", "export", "--out", path, "--force"); code != exitOK {
		t.Errorf("force: exit %d", code)
	}
	out, _, code = exec(t, "backup", "export", "--json", "--out", filepath.Join(dir, "two.json"))
	if code != exitOK || !strings.Contains(out, `"path"`) {
		t.Errorf("json: exit %d, out %q", code, out)
	}
	// Stdout needs the word.
	if _, errw, code := exec(t, "backup", "export", "--out", "-"); code != exitUsage || !strings.Contains(errw, "--include-secrets") {
		t.Errorf("stdout: exit %d, stderr %q", code, errw)
	}
	out, _, code = exec(t, "backup", "export", "--out", "-", "--include-secrets")
	if code != exitOK || !strings.HasPrefix(out, "{") || !strings.Contains(out, "hunter2") {
		t.Errorf("stdout export: exit %d, out %q", code, out)
	}
	// What it wrote, it reads.
	fresh := sandbox(t)
	_ = fresh
	if o, _, code := exec(t, "backup", "import", path); code != exitOK || !strings.Contains(o, "servers: +1 added") {
		t.Errorf("re-import: exit %d, out %q", code, o)
	}
}

func TestBackupUsageAndFailures(t *testing.T) {
	sandbox(t)
	for _, args := range [][]string{{"backup"}, {"backup", "nope"}, {"backup", "import"}, {"backup", "import", "a", "b"}, {"backup", "export", "extra"}, {"backup", "export", "--nope"}, {"backup", "import", "--nope"}, {"backup", "--nope"}} {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	path := writeTemp(t, "b.json", extensionBackup)
	var errw strings.Builder
	if code := run([]string{"backup", "import", "--json", path}, failWriter{}, &errw); code != exitError {
		t.Errorf("import write failure: exit %d", code)
	}
	if code := run([]string{"backup", "export", "--out", "-", "--include-secrets"}, failWriter{}, &errw); code != exitError {
		t.Errorf("export write failure: exit %d", code)
	}
	if code := run([]string{"backup", "export", "--json", "--out", filepath.Join(t.TempDir(), "x.json")}, failWriter{}, &errw); code != exitError {
		t.Errorf("export json write failure: exit %d", code)
	}
	corruptStore(t)
	for _, args := range [][]string{{"backup", "import", path}, {"backup", "export", "--out", filepath.Join(t.TempDir(), "y.json")}, {"backup", "export", "--out", "-", "--include-secrets"}} {
		if _, errw, code := exec(t, args...); code != exitError || !strings.Contains(errw, "corrupt") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	for _, args := range [][]string{{"backup", "import", path}, {"backup", "export"}} {
		if _, _, code := exec(t, args...); code != exitError {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}
