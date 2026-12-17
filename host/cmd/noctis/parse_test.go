package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const vlessLink = "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443" +
	"?type=ws&path=%2Fws&host=cdn.example.com&security=reality&sni=a.com&pbk=PBK&flow=xtls-rprx-vision#NL-1"

func TestParseCommand(t *testing.T) {
	out, errw, code := exec(t, "parse", vlessLink)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	for _, want := range []string{"NL-1", "vless", "example.com:443", "ws /ws", "reality sni=a.com", "sing-box"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

// Parsing is a read: a credential must not reach the terminal unless the
// caller asked for it in so many words.
func TestParseRedactsByDefault(t *testing.T) {
	const link = "ss://aes-256-gcm:hunter2@1.2.3.4:8388#SS"
	out, _, code := exec(t, "parse", link)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(out, "hunter2") {
		t.Errorf("the password reached stdout:\n%s", out)
	}
	out, _, _ = exec(t, "parse", "--json", link)
	if strings.Contains(out, "hunter2") {
		t.Errorf("the password reached the JSON:\n%s", out)
	}
	// And with the flag, it does.
	out, _, code = exec(t, "parse", "--include-secrets", link)
	if code != exitOK || !strings.Contains(out, "hunter2") {
		t.Errorf("exit %d, --include-secrets withheld it:\n%s", code, out)
	}
}

func TestParseJSON(t *testing.T) {
	out, _, code := exec(t, "parse", "--json", vlessLink)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got []struct {
		Name, Protocol, Transport, Security, Fingerprint string
		Port                                             int
		Cores                                            []string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if len(got) != 1 || got[0].Name != "NL-1" || got[0].Port != 443 || len(got[0].Cores) != 3 {
		t.Fatalf("got %+v", got)
	}
}

// Several links in one call, so a pasted block can be checked at once.
func TestParseSeveralLinks(t *testing.T) {
	out, _, code := exec(t, "parse", "--json", vlessLink, "trojan://pw@t.example:443#T")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries", len(got))
	}
}

// A failing paste is the one most likely to end up in a bug report, so the
// link itself is not echoed back with the reason.
func TestParseFailureDoesNotEchoTheLink(t *testing.T) {
	out, errw, code := exec(t, "parse", "ss://aes-256-gcm:hunter2@1.2.3.4:99999")
	if code != exitError {
		t.Errorf("exit = %d, want %d", code, exitError)
	}
	if strings.Contains(errw+out, "hunter2") {
		t.Errorf("the credential was echoed back:\n%s\n%s", out, errw)
	}
	if !strings.Contains(errw, "invalid port") {
		t.Errorf("stderr = %q, want the reason", errw)
	}
}

// A bad link among good ones is reported, and the good ones still print.
func TestParseMixedResults(t *testing.T) {
	out, errw, code := exec(t, "parse", "--json", vlessLink, "ftp://x:21")
	if code != exitOK {
		t.Errorf("exit = %d, want the good link to succeed", code)
	}
	if !strings.Contains(errw, "unsupported protocol") {
		t.Errorf("stderr = %q", errw)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 {
		t.Fatalf("got %v (%v)", got, err)
	}
}

func TestParseNeedsALink(t *testing.T) {
	_, errw, code := exec(t, "parse")
	if code != exitUsage || !strings.Contains(errw, "share link") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestParseRejectsUnknownOption(t *testing.T) {
	if _, _, code := exec(t, "parse", "--nope"); code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
}

// A server no core can run says which feature is the problem, and names the
// placeholder entries panels return to unauthorised clients.
func TestParseExplainsUnsupportedAndSentinels(t *testing.T) {
	out, _, _ := exec(t, "parse", "vless://u@h.example:443?type=meek")
	if !strings.Contains(out, `transport "meek"`) {
		t.Errorf("no reason given:\n%s", out)
	}
	out, _, _ = exec(t, "parse", "trojan://x@0.0.0.0:1#Limit%20of%20devices%20reached")
	if !strings.Contains(out, "device limit") {
		t.Errorf("the sentinel was shown as a server:\n%s", out)
	}
}

func TestParseWriteFailure(t *testing.T) {
	var errw strings.Builder
	if code := run([]string{"parse", "--json", vlessLink}, failWriter{}, &errw); code != exitError {
		t.Errorf("exit = %d, want %d", code, exitError)
	}
}

// In text mode a blank line separates the links, so a pasted block reads as
// several servers rather than one long table.
func TestParseSeveralLinksAsText(t *testing.T) {
	out, _, code := exec(t, "parse", vlessLink, "trojan://pw@t.example:443#T")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "NL-1") || !strings.Contains(out, "t.example:443") {
		t.Errorf("both links should print:\n%s", out)
	}
	if !strings.Contains(out, "\n\n") {
		t.Errorf("no blank line between the two:\n%s", out)
	}
}
