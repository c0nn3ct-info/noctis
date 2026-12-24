package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"noctis/internal/app"
)

// script runs the linear manager against a fixed set of answers and returns
// what it printed. An empty line goes back a level; the end of the script ends
// the program, which is what a closed pipe means (§5.13).
func script(t *testing.T, answers ...string) string {
	t.Helper()
	withTTY(t, true, nil)
	withPlainInput(t, strings.Join(answers, "\n")+"\n")
	out, errw, code := exec(t, "ui", "--plain")
	if code != exitOK {
		t.Fatalf("plain exit %d: %s", code, errw)
	}
	return out
}

// The manager opens on a menu and leaves on q.
func TestPlainMenu(t *testing.T) {
	sandbox(t)
	out := script(t, "q")
	for _, want := range []string{"line mode", "What would you like to do?", "1) Servers", "2) Routing"} {
		if !strings.Contains(out, want) {
			t.Errorf("menu missing %q:\n%s", want, out)
		}
	}
	// Nothing it prints is a terminal control sequence.
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("the linear manager emitted a control sequence:\n%q", out)
	}
	// A choice that is not on the menu says so and stays put.
	out = script(t, "9", "q")
	if !strings.Contains(out, "not one of the numbers") {
		t.Errorf("a bad choice was accepted:\n%s", out)
	}
}

// Adding a server, listing it, editing it and taking the removal back — the
// whole loop, through the same application service the CLI uses.
func TestPlainServerLoop(t *testing.T) {
	sandbox(t)
	out := script(t,
		"1",       // servers
		"2",       // add
		vlessLink, // the link
		"",        // back to the main menu
		"q",       // leave
	)
	if !strings.Contains(out, "Added") {
		t.Errorf("the link was not stored:\n%s", out)
	}
	// It is in the library on the next pass, and can be edited.
	out = script(t,
		"1", // servers
		"3", // edit
		"1", // the first server
		"renamed",
		"",  // keep the address
		"",  // keep the port
		"",  // keep the credential
		"q", // back
		"q", // leave
	)
	if !strings.Contains(out, "Saved «renamed»") {
		t.Errorf("the edit did not take:\n%s", out)
	}
	// Removing asks first, and offers to put it back.
	out = script(t,
		"1", // servers
		"4", // remove
		"1", // the first
		"y", // yes, remove
		"y", // yes, put it back
		"",
		"q",
	)
	if !strings.Contains(out, "Removed 1 server") || !strings.Contains(out, "Put 1 server back") {
		t.Errorf("remove/undo:\n%s", out)
	}
	// Answering no removes nothing.
	out = script(t, "1", "4", "1", "n", "", "q")
	if strings.Contains(out, "Removed") {
		t.Errorf("no still removed:\n%s", out)
	}
}

// Routing: the profiles and the mode, both through the app.
func TestPlainRouting(t *testing.T) {
	sandbox(t)
	out := script(t,
		"2", // routing
		"2", // change the mode
		"3", // direct
		"",  // back
		"q",
	)
	if !strings.Contains(out, "routing: direct") {
		t.Errorf("the mode was not set:\n%s", out)
	}
}

// Sessions and recovery, with nothing running: both say so rather than
// pretending.
func TestPlainSessionsAndRecover(t *testing.T) {
	sandbox(t)
	out := script(t, "3", "4", "q")
	if !strings.Contains(out, "Nothing is connected") {
		t.Errorf("sessions:\n%s", out)
	}
	if !strings.Contains(out, "Nothing to recover") {
		t.Errorf("recover:\n%s", out)
	}
}

// A stdin that is not a terminal never waits for an answer nobody will give.
func TestPlainRefusesANonTerminalStdin(t *testing.T) {
	sandbox(t)
	oldOut, oldIn := stdoutIsTTY, stdinIsTTY
	stdoutIsTTY = func() bool { return true }
	stdinIsTTY = func() bool { return false }
	t.Cleanup(func() { stdoutIsTTY, stdinIsTTY = oldOut, oldIn })
	_, errw, code := exec(t, "ui", "--plain")
	if code != exitUsage {
		t.Errorf("exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errw, "stdin is not a terminal") {
		t.Errorf("stderr %q", errw)
	}
}

// Connecting from the linear manager starts a real session, prints its
// endpoints, and stops it when the reader says so — the manager owns it, and
// leaving puts back whatever it changed (§5.13).
func TestPlainConnect(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	out := script(t,
		"1", // servers
		"1", // connect
		"1", // the first server
		"n", // not the system mode
		"",  // Enter stops it
		"q", // back
		"q", // leave
	)
	for _, want := range []string{"Starting", "socks5://", "Running", "Stopping"} {
		if !strings.Contains(out, want) {
			t.Errorf("connect missing %q:\n%s", want, out)
		}
	}
}

// The edit walk: every field answered, a port that is not a number refused, and
// the credential asked for without showing the one it replaces.
func TestPlainEditWalksTheFields(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	out := script(t,
		"1", "3", "1", // servers → edit → the first
		"moved",                                // name
		"other.example",                        // address
		"8443",                                 // port
		"11111111-2222-3333-4444-555555555555", // uuid
		"", "q",
	)
	if !strings.Contains(out, "Saved «moved»") {
		t.Errorf("edit:\n%s", out)
	}
	// The stored link stopped describing the server, and it says so.
	if !strings.Contains(out, "share link") {
		t.Errorf("the dropped link was not reported:\n%s", out)
	}
	// The credential prompt never shows the stored value.
	if strings.Contains(out, "d342d11e") {
		t.Errorf("the uuid was echoed:\n%s", out)
	}
	// A port that is not a number is refused, and the walk says why.
	out = script(t, "1", "3", "1", "", "", "abc", "", "q")
	if !strings.Contains(out, "1 to 65535") {
		t.Errorf("a bad port was accepted:\n%s", out)
	}
	// A link the parser will not take is reported rather than stored.
	out = script(t, "1", "2", "not-a-link", "", "q")
	if !strings.Contains(out, "Not stored") {
		t.Errorf("a bad link:\n%s", out)
	}
	// The same link twice is a duplicate.
	out = script(t, "1", "2", vlessLink, "", "q")
	if !strings.Contains(out, "Already in the library") && !strings.Contains(out, "Added") {
		t.Errorf("a repeated link:\n%s", out)
	}
}

// Choosing a profile, and a routing mode the store refuses.
func TestPlainRoutesSelect(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "profiles", "create", "work"); code != exitOK {
		t.Fatalf("create: %s", errw)
	}
	// Rules are not offered as a choice made while there are none in use.
	if out := script(t, "2", "2", "2", "", "q"); !strings.Contains(out, "No profile is in use") || strings.Contains(out, "routing: rules") {
		t.Errorf("rules with no profile:\n%s", out)
	}
	out := script(t, "2", "1", "1", "", "q")
	if !strings.Contains(out, "Now using") {
		t.Errorf("profile select:\n%s", out)
	}
	if out := script(t, "2", "2", "2", "", "q"); !strings.Contains(out, "routing: rules") {
		t.Errorf("rules with a profile:\n%s", out)
	}
	// Backing out of a pick changes nothing.
	out = script(t, "2", "1", "", "", "q")
	if strings.Contains(out, "Now using") {
		t.Errorf("an empty pick selected something:\n%s", out)
	}
}

// Backing out of every choice changes nothing. A linear manager where an empty
// line sometimes acts would be worse than no manager.
func TestPlainBacksOutOfEverything(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	if _, errw, code := exec(t, "profiles", "create", "work"); code != exitOK {
		t.Fatalf("create: %s", errw)
	}
	// Every pick, backed out of.
	for _, s := range [][]string{
		{"1", "1", "", "", "q"}, // servers → connect → back
		{"1", "3", "", "", "q"}, // servers → edit → back
		{"1", "4", "", "", "q"}, // servers → remove → back
		{"1", "2", "", "", "q"}, // servers → add → an empty link
		{"2", "1", "", "", "q"}, // routing → use → back
		{"2", "2", "", "", "q"}, // routing → mode → back
	} {
		out := script(t, s...)
		if strings.Contains(out, "Removed") || strings.Contains(out, "Now using") ||
			strings.Contains(out, "Saved") || strings.Contains(out, "Added") {
			t.Errorf("backing out of %v acted:\n%s", s, out)
		}
	}
	// A pick with nothing to pick says so.
	if out := script(t, "3", "q"); !strings.Contains(out, "Nothing is connected") {
		t.Errorf("empty sessions:\n%s", out)
	}
	// Declining a recovery changes nothing.
	if out := script(t, "4", "q"); !strings.Contains(out, "Nothing to recover") {
		t.Errorf("recover:\n%s", out)
	}
	// A choice past the end of a pick is refused.
	if out := script(t, "1", "3", "99", "", "q"); !strings.Contains(out, "not one of the numbers") {
		t.Errorf("an out-of-range pick was accepted:\n%s", out)
	}
	// A server no core can run says so on its line.
	if _, _, code := exec(t, "add", "trojan://x@h.example:443?type=quic-ish#unsupported"); code == exitOK {
		if out := script(t, "1", "", "q"); !strings.Contains(out, "Servers (") {
			t.Errorf("the list did not render:\n%s", out)
		}
	}
	// q leaves from inside a screen, not just from the top.
	if out := script(t, "1", "q"); !strings.Contains(out, "Servers (") {
		t.Errorf("q from a screen:\n%s", out)
	}
}

// A stop the owner cannot answer, and a recovery with nothing behind it, both
// report what happened rather than claiming success.
func TestPlainSessionStop(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	// A record with no live owner: the manager offers it and reports the answer.
	seedStaleSession(t)
	out := script(t, "3", "1", "y", "q")
	// A record whose owner is gone has nobody to ask; the refusal is printed
	// where the reader is looking rather than ending the program.
	if !strings.Contains(out, "no live session") {
		t.Errorf("stop:\n%s", out)
	}
	// Declining leaves it alone.
	seedStaleSession(t)
	out = script(t, "3", "1", "n", "q")
	if strings.Contains(out, "no live session") {
		t.Errorf("no still asked:\n%s", out)
	}
}

// The browser helper's record is listed as the helper's, and picking it asks
// nobody to stop: the extension owns that core.
func TestPlainSessionBrowserHelper(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	if _, errw, code := exec(t, "add", vlessLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	// The owner is this process, started before now: Windows checks a
	// record's owner start time against the process's (PID reuse).
	rec := fmt.Sprintf(`{"schemaMajor":1,"schemaMinor":0,"sessionID":"b0000000-0000-4000-8000-000000000001","surface":"browser","tunAware":true,"owner":{"pid":%d,"startedAt":%d,"uid":1},"core":{"id":"sing-box"},"lifecycle":"active","startedAt":1,"updatedAt":1}`, os.Getpid(), time.Now().Unix())
	writeSessionRecord(t, "b0000000.json", rec)
	out := script(t, "3", "1", "q")
	if !strings.Contains(out, "b0000000 — browser helper, active") || !strings.Contains(out, "the extension starts and stops it") {
		t.Errorf("the browser helper's row:\n%s", out)
	}
	if strings.Contains(out, "Ask the owner") {
		t.Errorf("a stop was offered for the browser helper:\n%s", out)
	}
}

// seedStaleSession writes a session record whose owner is gone, so the manager
// has one to offer.
func seedStaleSession(t *testing.T) {
	t.Helper()
	rec := `{"schemaMajor":1,"schemaMinor":0,"sessionID":"deadbeef-0000-4000-8000-000000000000","surface":"system","owner":{"pid":9999999,"startedAt":1,"uid":1},"core":{"id":"sing-box","version":"1.13.21"},"endpoints":[{"tag":"m","kind":"mixed","listen":"127.0.0.1","port":1080}],"lifecycle":"active","server":"old","startedAt":1,"updatedAt":1}`
	writeSessionRecord(t, "deadbeef.json", rec)
}

// writeSessionRecord puts a record into the sandbox's registry by hand.
func writeSessionRecord(t *testing.T, name, rec string) {
	t.Helper()
	dirOut, _, _ := exec(t, "paths", "--json")
	var paths struct{ Roots []struct{ Name, Path string } }
	if err := json.Unmarshal([]byte(dirOut), &paths); err != nil {
		t.Fatal(err)
	}
	runDir := ""
	for _, r := range paths.Roots {
		if r.Name == "run" {
			runDir = r.Path
		}
	}
	sessions := filepath.Join(runDir, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, name), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The branches a short script does not reach: a duplicate link, a protocol
// whose credential is a password, a pick with nothing in it, and an input that
// ends part-way through a form.
func TestPlainRemainingPaths(t *testing.T) {
	sandbox(t)
	if _, errw, code := exec(t, "add", ssLink); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	// The same link twice is a duplicate, not a second server.
	out := script(t, "1", "2", ssLink, "", "q")
	if !strings.Contains(out, "Already in the library") {
		t.Errorf("duplicate:\n%s", out)
	}
	// Shadowsocks has a password, so that is what the walk asks for.
	out = script(t, "1", "3", "1", "", "", "", "newpass", "", "q")
	if !strings.Contains(out, "password") {
		t.Errorf("the password was not asked for:\n%s", out)
	}
	if !strings.Contains(out, "Saved") {
		t.Errorf("the edit did not apply:\n%s", out)
	}
	// A pick with nothing in it says so rather than showing an empty list.
	out = script(t, "2", "1", "q")
	if !strings.Contains(out, "Nothing here yet") {
		t.Errorf("empty pick:\n%s", out)
	}
	// Input that ends part-way through the form applies nothing.
	out = script(t, "1", "3", "1", "half-typed")
	if strings.Contains(out, "Saved") {
		t.Errorf("a truncated form was applied:\n%s", out)
	}
	// Turning the system mode on is asked before it is used.
	out = script(t, "1", "1", "1", "y")
	if !strings.Contains(out, "proxy settings at noctis") {
		t.Errorf("the system-mode question was not asked:\n%s", out)
	}
}

// A stop with no answer to report reads as unknown rather than as success.
func TestPlainOutcome(t *testing.T) {
	if got := plainOutcome(nil); got != "unknown" {
		t.Errorf("nil outcome = %q", got)
	}
	if got := plainOutcome(&app.StopOutcome{Outcome: "stopped"}); got != "stopped" {
		t.Errorf("outcome = %q", got)
	}
}

// A crashed owner's settings, previewed and put back from the manager. The
// preview is shown first: putting the machine's proxy settings back is a change
// to the machine, and the reader sees what it is before agreeing (§5.8).
func TestPlainRecoverApplies(t *testing.T) {
	sandbox(t)
	dir := useFakeNetworksetup(t)
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("Wi-Fi\t127.0.0.1|3128|1\nUSB LAN\t|0|0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJournal(t, "dead-1", 9999999, "127.0.0.1", 3128)
	// Declining leaves the machine as it was.
	out := script(t, "4", "n", "q")
	if !strings.Contains(out, "left settings behind") {
		t.Errorf("the preview was not shown:\n%s", out)
	}
	if strings.Contains(out, "Put back the settings") {
		t.Errorf("no still recovered:\n%s", out)
	}
	// Agreeing puts them back.
	out = script(t, "4", "y", "q")
	if !strings.Contains(out, "Put back the settings") {
		t.Errorf("recover:\n%s", out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "state"))
	if strings.Contains(string(data), "3128") {
		t.Errorf("the machine still points at the dead session: %q", data)
	}
}
