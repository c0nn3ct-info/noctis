package main

import (
	"fmt"

	"encoding/json"
	"noctis/internal/app"
	"noctis/internal/backup"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/systemproxy"
	"regexp"
	"strings"
	"testing"
)

// A name is taken from a link's #fragment or a panel's response, so it is
// whatever its author chose: a command that prints it raw hands that author
// the terminal (OSC 52 writes the clipboard, CSI 2J wipes the screen).
func TestTextOutputCarriesNoControlSequences(t *testing.T) {
	sandbox(t)
	hostile := "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443?security=tls#evil%1B%5D52%3Bc%3BaGk%3D%07name"
	if _, errw, code := exec(t, "add", hostile); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	// A subscription whose served server name, and whose own name, hold CSI
	// and C1 introducers.
	p := newPanel(t, "vless://d342d11e-d424-4583-b36e-524ab1f0afa5@example.org:443?security=tls#panel%1B%5B2Jserver%C2%9B31m\n")
	if _, errw, code := exec(t, "subs", "add", "--name", "sub\x1b[2J\u009b31mname", p.url("/sub")); code != exitOK {
		t.Fatalf("subs add: %s", errw)
	}
	if _, errw, code := exec(t, "profiles", "create", "prof\x1b]52;c;aGk=\x07name"); code != exitOK {
		t.Fatalf("profiles create: %s", errw)
	}

	// show and profiles show take an id prefix; the names are not typeable.
	var servers []struct{ ID, Name string }
	lsOut, _, _ := exec(t, "ls", "--json")
	if err := json.Unmarshal([]byte(lsOut), &servers); err != nil || len(servers) != 2 {
		t.Fatalf("ls --json: %v\n%s", err, lsOut)
	}
	var profs []struct{ ID string }
	pOut, _, _ := exec(t, "profiles", "list", "--json")
	if err := json.Unmarshal([]byte(pOut), &profs); err != nil || len(profs) == 0 {
		t.Fatalf("profiles list --json: %v\n%s", err, pOut)
	}
	evilID := servers[0].ID
	if !strings.HasPrefix(servers[0].Name, "evil") {
		evilID = servers[1].ID
	}

	cases := []struct {
		args []string
		name string // what must survive of the name, when the command shows one
	}{
		{[]string{"ls"}, "evil"},
		{[]string{"ls"}, "panel"},
		{[]string{"show", evilID}, "evil"},
		{[]string{"subs", "ls"}, "name"},
		{[]string{"profiles", "list"}, "prof"},
		{[]string{"profiles", "show", profs[0].ID}, "prof"},
		{[]string{"status"}, ""},
		{[]string{"doctor"}, ""},
		{[]string{"rename", evilID, "x\x1b[2Jy"}, ""},
		{[]string{"rename", "no\x1b]52;c;aGk=\x07such", "x"}, ""},
		{[]string{"rm", "no\x1b]52;c;aGk=\x07such"}, ""},
		{[]string{"use", "no\x1b]52;c;aGk=\x07such"}, ""},
		{[]string{"subs", "refresh", "no\x1b]52;c;aGk=\x07such"}, ""},
		{[]string{"subs", "rm", "no\x1b]52;c;aGk=\x07such"}, ""},
		{[]string{"profiles", "show", "no\x1b]52;c;aGk=\x07such"}, ""},
		{[]string{"nosuch\x1b]52;c;aGk=\x07cmd"}, ""},
	}
	var leaked []string
	for _, c := range cases {
		out, errw, _ := exec(t, c.args...)
		if strings.ContainsAny(out+errw, "\x1b\x07") || strings.Contains(out+errw, "\u009b") {
			leaked = append(leaked, strings.Join(c.args, " "))
			continue
		}
		if c.name != "" && !strings.Contains(out, c.name) {
			t.Errorf("%v lost the name %q:\n%s%s", c.args, c.name, out, errw)
		}
	}
	// A hostile backup file: its names reach the preview and the applied
	// summary alike.
	hostileBackup := writeTemp(t, "hostile.json", `{"kind":"noctis-backup","format":1,"schemaVersion":3,
  "servers":[{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","protocol":"trojan","name":"bk\u001b]52;c;aGk=\u0007srv","host":"de.example","port":443,"raw":"trojan://pw@de.example:443#x","password":"pw","security":{"kind":"tls","serverName":"de.example"}}],
  "subscriptions":[{"id":"cccccccc-cccc-4ccc-8ccc-cccccccccccc","name":"bk\u001b[2Jsub","url":"https://panel.example/sub","lastFetched":1,"intervalMs":86400000,"serverIds":["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"]}],
  "routingProfiles":[{"id":"dddddddd-dddd-4ddd-8ddd-dddddddddddd","name":"bk\u009b31mprof","source":"user","routing":{"proxyDomains":["a.example"],"directDomains":[],"blockDomains":[]},"createdAt":1,"updatedAt":1}],
  "settings":{"theme":"light"},"clientHwid":"HW"}`)
	for _, args := range [][]string{{"backup", "import", "--preview", hostileBackup}, {"backup", "import", hostileBackup}} {
		out, errw, code := exec(t, args...)
		if code != exitOK || !strings.Contains(out, "bksrv") {
			t.Errorf("%v: exit %d, out %q, err %q", args, code, out, errw)
		}
		if strings.ContainsAny(out+errw, "\x1b\x07") || strings.Contains(out+errw, "\u009b") {
			leaked = append(leaked, strings.Join(args, " "))
		}
	}
	if len(leaked) > 0 {
		t.Errorf("control sequences reached the terminal from: %q", leaked)
	}
}

// Machine output is the data itself: sanitising it would corrupt a backup and
// change what a script reads.
func TestMachineOutputStaysExact(t *testing.T) {
	sandbox(t)
	hostile := "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443?security=tls#evil%1B%5D52%3Bc%3BaGk%3D%07name"
	if _, errw, code := exec(t, "add", hostile); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	out, _, code := exec(t, "ls", "--json")
	if code != exitOK || !strings.Contains(out, `\u001b]52`) || strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("ls --json:\n%q", out)
	}
	if !json.Valid([]byte(out)) {
		t.Errorf("ls --json is not JSON:\n%q", out)
	}
	backup, errw, code := exec(t, "backup", "export", "--out", "-", "--include-secrets")
	if code != exitOK {
		t.Fatalf("export: %s", errw)
	}
	if !strings.Contains(backup, `\u001b]52`) {
		t.Errorf("the export lost the escape:\n%q", backup)
	}
	// Importing it into an empty library and exporting again gives the same bytes.
	sandbox(t)
	old := stdin
	stdin = strings.NewReader(backup)
	t.Cleanup(func() { stdin = old })
	if _, errw, code := exec(t, "backup", "import", "-"); code != exitOK {
		t.Fatalf("import: %s", errw)
	}
	back, _, _ := exec(t, "backup", "export", "--out", "-", "--include-secrets")
	// Only the export time differs between two runs.
	stamp := regexp.MustCompile(`"exportedAt": "[^"]*"`)
	if stamp.ReplaceAllString(back, "") != stamp.ReplaceAllString(backup, "") {
		t.Errorf("the round trip changed the bytes:\n%q\n%q", backup, back)
	}
}

// The renderers that need a running core are proved with values a core could
// never be started for: whatever text they are handed, none reaches the
// terminal as a control sequence.
func TestHeadersAndImportSummaryCarryNoControlSequences(t *testing.T) {
	const bad = "x\x1b]52;c;aGk=\x07y\u009b31m"
	var out, errw strings.Builder
	e := &env{out: &out, errw: &errw, cat: i18n.Default}

	writeUpHeader(e, &app.Running{ID: "12345678abcd", Server: bad, Profile: bad, Warnings: []string{bad}, Mode: domain.RoutingMode("rule")})
	writeImport(e, &app.ImportResult{Applied: true, Preview: backup.Preview{
		Selection: bad, Settings: []string{bad}, Metadata: []string{bad}, Lossy: []string{bad}, Invalid: []string{bad},
		Servers: backup.Counts{Added: 1}, AddedServers: []string{bad},
	}})
	fmt.Fprintln(&out, proxyLine(systemproxy.Service{Web: systemproxy.Proxy{Enabled: true, Server: bad, Port: 1}}))
	fmt.Fprintln(&out, proxyLine(systemproxy.Service{PACEnabled: true, PACURL: bad}))
	if strings.ContainsAny(out.String(), "\x1b\x07") || strings.Contains(out.String(), "\u009b") {
		t.Errorf("a control sequence reached the terminal:\n%q", out.String())
	}
	if n := strings.Count(out.String(), "xy"); n < 8 {
		t.Errorf("the text was dropped, not cleaned (%d of 8 kept):\n%s", n, out.String())
	}
}
