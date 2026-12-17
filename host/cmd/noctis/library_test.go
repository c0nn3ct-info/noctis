package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	trojanLink = "trojan://hunter2@de.example:443?sni=de.example#Frankfurt"
	ssLink     = "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC"
)

// A list is empty before anything is added, and says how to change that.
func TestListEmpty(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "ls")
	if code != exitOK || !strings.Contains(out, "noctis add") {
		t.Fatalf("exit %d, out %q", code, out)
	}
	out, _, code = exec(t, "ls", "--json")
	if code != exitOK || strings.TrimSpace(out) != "[]" {
		t.Fatalf("exit %d, out %q", code, out)
	}
}

func TestAddThenList(t *testing.T) {
	sandbox(t)
	out, errw, code := exec(t, "add", vlessLink, trojanLink)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	if !strings.Contains(out, "added NL-1") || !strings.Contains(out, "added Frankfurt") {
		t.Errorf("out = %q", out)
	}
	out, _, code = exec(t, "ls")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"NL-1", "Frankfurt", "vless", "trojan", "de.example:443"} {
		if !strings.Contains(out, want) {
			t.Errorf("list is missing %q:\n%s", want, out)
		}
	}
	// The credential is not in the list, in text or in JSON.
	if strings.Contains(out, "hunter2") {
		t.Errorf("the password reached the list:\n%s", out)
	}
	out, _, _ = exec(t, "ls", "--json")
	if strings.Contains(out, "hunter2") {
		t.Errorf("the password reached the JSON:\n%s", out)
	}
	var got []struct {
		ID, Name, Protocol, Source string
		Selected                   bool
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if len(got) != 2 || got[0].Source != "manual" || len(got[0].ID) != 36 {
		t.Fatalf("got %+v", got)
	}
}

func TestAddJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "add", "--json", trojanLink)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Entries  []struct{ Outcome, Name, ID string }
		Revision uint64
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if len(got.Entries) != 1 || got.Entries[0].Outcome != "added" || got.Revision != 1 {
		t.Fatalf("got %+v", got)
	}
}

// `-` reads links from stdin, one per line, blank lines skipped.
func TestAddFromStdin(t *testing.T) {
	sandbox(t)
	old := stdin
	stdin = strings.NewReader("\n" + vlessLink + "\n\n  " + trojanLink + "  \n")
	t.Cleanup(func() { stdin = old })
	out, _, code := exec(t, "add", "-")
	if code != exitOK {
		t.Fatalf("exit %d, out %q", code, out)
	}
	if strings.Count(out, "added") != 2 {
		t.Errorf("out = %q", out)
	}
}

// A .ovpn comes in on stdin like any other payload. The CLI has no dialog to
// ask for a login, so a file that asks for one it does not carry is refused
// with the line to add, and one with the login inline is added.
func TestAddOvpnFromStdin(t *testing.T) {
	const profile = "client\nremote vpn.example.com 1194 udp\n%s\n<ca>\n-----BEGIN CERTIFICATE-----\nZHVtbXktY2E=\n-----END CERTIFICATE-----\n</ca>\n"
	feed := func(login string) {
		old := stdin
		stdin = strings.NewReader(fmt.Sprintf(profile, login))
		t.Cleanup(func() { stdin = old })
	}
	sandbox(t)
	feed("<auth-user-pass>\nuser\npass\n</auth-user-pass>")
	out, errw, code := exec(t, "add", "-")
	if code != exitOK || !strings.Contains(out, "added") || !strings.Contains(out, "vpn.example.com:1194") {
		t.Fatalf("inline login: exit %d, out %q, stderr %q", code, out, errw)
	}
	listing, _, _ := exec(t, "ls", "--json")
	var stored []struct {
		Name, Protocol string
		AskCredentials bool
	}
	if err := json.Unmarshal([]byte(listing), &stored); err != nil || len(stored) != 1 ||
		stored[0].Name != "vpn.example.com:1194" || stored[0].Protocol != "openvpn" || stored[0].AskCredentials {
		t.Errorf("listing = %q (%v)", listing, err)
	}
	if strings.Contains(listing, "pass") {
		t.Errorf("the login leaked into the listing: %q", listing)
	}

	// The same server with a bare auth-user-pass: refused, nothing stored.
	sandbox(t)
	feed("auth-user-pass")
	out, errw, code = exec(t, "add", "-")
	const want = "the .ovpn asks for a login: add an <auth-user-pass> block with the login and password lines"
	if code != exitError || !strings.Contains(errw, want) || strings.Contains(out, "added") {
		t.Fatalf("bare login: exit %d, out %q, stderr %q", code, out, errw)
	}
	if listing, _, _ := exec(t, "ls", "--json"); strings.TrimSpace(listing) != "[]" {
		t.Errorf("a refused profile was stored: %q", listing)
	}

	// A file that looks like a profile but cannot be read says why, and does
	// not claim the text was unrecognised.
	sandbox(t)
	old := stdin
	stdin = strings.NewReader("client\nremote vpn.example.com 99999\n<ca>\n-----BEGIN CERTIFICATE-----\nZHVtbXktY2E=\n-----END CERTIFICATE-----\n</ca>\n")
	t.Cleanup(func() { stdin = old })
	_, errw, code = exec(t, "add", "-")
	if code != exitError || !strings.Contains(errw, "the .ovpn has an invalid port") || strings.Contains(errw, "no proxy entries") {
		t.Errorf("unreadable: exit %d, stderr %q", code, errw)
	}
}

// The byte order mark Windows editors put first is not part of the first line.
func TestAddOvpnWithBOMFromStdin(t *testing.T) {
	sandbox(t)
	old := stdin
	stdin = strings.NewReader("\ufeffremote vpn.example.com 1194\n<auth-user-pass>\nuser\npass\n</auth-user-pass>\n<ca>\n-----BEGIN CERTIFICATE-----\nZHVtbXktY2E=\n-----END CERTIFICATE-----\n</ca>\n")
	t.Cleanup(func() { stdin = old })
	out, errw, code := exec(t, "add", "-")
	if code != exitOK || !strings.Contains(out, "vpn.example.com:1194") {
		t.Fatalf("exit %d, out %q, stderr %q", code, out, errw)
	}
}

// A stdin that fails mid-read is an error, not a shorter list.
func TestAddStdinReadFailure(t *testing.T) {
	sandbox(t)
	old := stdin
	stdin = failReader{}
	t.Cleanup(func() { stdin = old })
	_, errw, code := exec(t, "add", "-")
	if code != exitError || !strings.Contains(errw, "stdin is gone") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("stdin is gone") }

// An empty stdin with `-` is a usage error, same as no arguments at all.
func TestAddNeedsALink(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add"); code != exitUsage || !strings.Contains(errw, "share link") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	old := stdin
	stdin = strings.NewReader("\n\n")
	t.Cleanup(func() { stdin = old })
	if _, _, code := exec(t, "add", "-"); code != exitUsage {
		t.Errorf("empty stdin: exit %d", code)
	}
}

// The same tunnel twice is reported, not stored twice.
func TestAddDuplicate(t *testing.T) {
	sandbox(t)
	if _, _, code := exec(t, "add", trojanLink); code != exitOK {
		t.Fatal("first add failed")
	}
	out, _, code := exec(t, "add", "trojan://hunter2@de.example:443?sni=de.example#Renamed")
	if code != exitOK || !strings.Contains(out, "already stored: Frankfurt") {
		t.Errorf("exit %d, out %q", code, out)
	}
	out, _, _ = exec(t, "ls", "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 {
		t.Errorf("got %v (%v)", got, err)
	}
}

// A panel placeholder says why it is not a server.
func TestAddPlaceholder(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "add", "trojan://x@0.0.0.0:1#Limit%20of%20devices%20reached")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "not a server") || !strings.Contains(out, "device limit") {
		t.Errorf("out = %q", out)
	}
}

// A bad link among good ones: the good ones land, the bad one is named on
// stderr without being echoed, and the exit is success.
func TestAddMixed(t *testing.T) {
	sandbox(t)
	out, errw, code := exec(t, "add", vlessLink, "ss://aes-256-gcm:hunter2@1.2.3.4:99999")
	if code != exitOK {
		t.Errorf("exit = %d", code)
	}
	if !strings.Contains(out, "added NL-1") {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(errw, "invalid port") || strings.Contains(errw, "hunter2") {
		t.Errorf("stderr = %q", errw)
	}
}

// Nothing but failures is a failure exit, and the reasons have already been
// printed, so no second summary line.
func TestAddAllFailed(t *testing.T) {
	sandbox(t)
	_, errw, code := exec(t, "add", "nope", "ftp://x:21")
	if code != exitError {
		t.Errorf("exit = %d", code)
	}
	if strings.Count(errw, "noctis:") != 2 {
		t.Errorf("stderr = %q, want exactly the two reasons", errw)
	}
}

func TestAddWriteFailure(t *testing.T) {
	sandbox(t)
	var errw strings.Builder
	if code := run([]string{"add", "--json", trojanLink}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d", code)
	}
}

func TestRemove(t *testing.T) {
	sandbox(t)
	if _, _, code := exec(t, "add", vlessLink, trojanLink, ssLink); code != exitOK {
		t.Fatal("add failed")
	}
	out, _, code := exec(t, "rm", "NL-1", "NYC")
	if code != exitOK || !strings.Contains(out, "removed NL-1") || !strings.Contains(out, "removed NYC") {
		t.Errorf("exit %d, out %q", code, out)
	}
	out, _, _ = exec(t, "ls")
	if strings.Contains(out, "NL-1") || !strings.Contains(out, "Frankfurt") {
		t.Errorf("list after rm:\n%s", out)
	}
	// By id prefix, in JSON.
	out, _, _ = exec(t, "ls", "--json")
	var got []struct{ ID string }
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 {
		t.Fatalf("got %v (%v)", got, err)
	}
	out, _, code = exec(t, "rm", "--json", got[0].ID[:8])
	if code != exitOK || !strings.Contains(out, `"Frankfurt"`) {
		t.Errorf("exit %d, out %q", code, out)
	}
}

func TestRemoveUnknown(t *testing.T) {
	sandbox(t)
	_, errw, code := exec(t, "rm", "nope")
	if code != exitError || !strings.Contains(errw, "no server is called") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestRemoveNeedsARef(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "rm"); code != exitUsage || !strings.Contains(errw, "rm needs") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestRemoveWriteFailure(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	var errw strings.Builder
	if code := run([]string{"rm", "--json", "Frankfurt"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d", code)
	}
}

func TestUse(t *testing.T) {
	sandbox(t)
	exec(t, "add", vlessLink, trojanLink)
	out, _, code := exec(t, "use", "Frankfurt")
	if code != exitOK || !strings.Contains(out, "selected Frankfurt") {
		t.Errorf("exit %d, out %q", code, out)
	}
	// The list marks the pick with a star in the first column.
	out, _, _ = exec(t, "ls")
	marked := false
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "*") && strings.Contains(line, "Frankfurt") {
			marked = true
		}
		if strings.HasPrefix(line, "*") && strings.Contains(line, "NL-1") {
			t.Errorf("NL-1 is marked selected: %q", line)
		}
	}
	if !marked {
		t.Errorf("Frankfurt is not marked:\n%s", out)
	}
	// And in JSON the pick is a boolean, not a marker.
	out, _, code = exec(t, "use", "--json", "NL-1")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct{ Name string }
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Name != "NL-1" {
		t.Errorf("got %+v (%v)", got, err)
	}
	if strings.Contains(out, "hunter2") {
		t.Errorf("credentials in `use --json`:\n%s", out)
	}
}

func TestUseUnknownAndUsage(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "use", "nope"); code != exitError || !strings.Contains(errw, "no server is called") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "use"); code != exitUsage || !strings.Contains(errw, "use needs") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "use", "a", "b"); code != exitUsage {
		t.Errorf("two refs: exit %d", code)
	}
}

func TestUseWriteFailure(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	var errw strings.Builder
	if code := run([]string{"use", "--json", "Frankfurt"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d", code)
	}
}

func TestShow(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	out, _, code := exec(t, "show", "Frankfurt")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"Frankfurt", "trojan", "de.example:443", "tls sni=de.example"} {
		if !strings.Contains(out, want) {
			t.Errorf("show is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hunter2") {
		t.Errorf("the password reached `show`:\n%s", out)
	}
	out, _, code = exec(t, "show", "--include-secrets", "Frankfurt")
	if code != exitOK || !strings.Contains(out, "hunter2") {
		t.Errorf("--include-secrets withheld it:\n%s", out)
	}
	out, _, code = exec(t, "show", "--json", "Frankfurt")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct{ Name, Protocol string }
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Protocol != "trojan" {
		t.Errorf("got %+v (%v)", got, err)
	}
}

func TestShowUnknownAndUsage(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "show", "nope"); code != exitError || !strings.Contains(errw, "no server is called") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "show"); code != exitUsage || !strings.Contains(errw, "show needs") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestShowWriteFailure(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	var errw strings.Builder
	if code := run([]string{"show", "--json", "Frankfurt"}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d", code)
	}
}

// A server no core can run is flagged in the list, so the user does not find
// out at connect time.
func TestListFlagsUnsupported(t *testing.T) {
	sandbox(t)
	exec(t, "add", "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@h.example:443?type=meek#KCP")
	out, _, code := exec(t, "ls")
	if code != exitOK || !strings.Contains(out, "no core can run this") {
		t.Errorf("exit %d, out:\n%s", code, out)
	}
}

// Every library command fails cleanly on a machine with no home directory.
func TestLibraryWithoutAHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	for _, args := range [][]string{
		{"add", trojanLink}, {"ls"}, {"rm", "x"}, {"use", "x"}, {"show", "x"},
	} {
		if _, errw, code := exec(t, args...); code != exitError || !strings.HasPrefix(errw, "noctis: ") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
}

func TestListWriteFailure(t *testing.T) {
	sandbox(t)
	exec(t, "add", trojanLink)
	var errw strings.Builder
	if code := run([]string{"ls"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text: exit = %d", code)
	}
	if code := run([]string{"ls", "--json"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json: exit = %d", code)
	}
}

// Options after the arguments are options, not server names.
func TestLibraryRejectsUnknownOptions(t *testing.T) {
	sandbox(t)
	for _, args := range [][]string{
		{"add", "--nope"}, {"ls", "--nope"}, {"rm", "--nope"}, {"use", "--nope"}, {"show", "--nope"},
		{"ls", "extra"},
	} {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

// corruptStore writes garbage where the store lives, so every library command
// has to fail rather than quietly start over with an empty one.
func corruptStore(t *testing.T) {
	t.Helper()
	out, _, code := exec(t, "paths", "--json")
	if code != exitOK {
		t.Fatalf("paths: exit %d", code)
	}
	var got struct{ Roots []struct{ Name, Path string } }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	for _, r := range got.Roots {
		if r.Name == "data" {
			if err := os.WriteFile(filepath.Join(r.Path, "store.json"), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no data root in `paths --json`")
}

func TestLibraryOnCorruptStore(t *testing.T) {
	sandbox(t)
	corruptStore(t)
	for _, args := range [][]string{
		{"add", trojanLink}, {"ls"}, {"rm", "x"}, {"use", "x"}, {"show", "x"},
	} {
		_, errw, code := exec(t, args...)
		if code != exitError || !strings.Contains(errw, "corrupt") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
}
