package main

import (
	"strings"
	"testing"
)

// A subscription is added, refreshed and removed from line mode, through the
// same calls `noctis subs` makes.
func TestPlainSubscriptions(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n"+trojanLink+"\n")
	out := script(t,
		"5",           // subscriptions
		"1",           // add
		p.url("/sub"), // its URL
		"2",           // refresh them all
		"",            // back
		"q",           // leave
	)
	for _, want := range []string{"Subscriptions (0):", "Fetching", "with 2 servers", "Subscriptions (1):", "2 servers", "no changes"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// A panel that refuses comes back as a line, and stores nothing.
	out = script(t, "5", "1", p.url("/403"), "", "q")
	if !strings.Contains(out, "! ") {
		t.Errorf("the refusal was not shown:\n%s", out)
	}
	// The same URL twice is refused rather than stored again.
	out = script(t, "5", "1", p.url("/sub"), "", "q")
	if strings.Count(out, "Subscriptions (1):") != 2 {
		t.Errorf("a second copy was stored:\n%s", out)
	}
	// A refresh with the panel gone says so on that subscription's line.
	p.srv.Close()
	out = script(t, "5", "2", "", "q")
	if !strings.Contains(out, "! ") {
		t.Errorf("a failed refresh was not reported:\n%s", out)
	}
	// Removing asks first: no keeps it, yes removes it with its servers.
	out = script(t, "5", "3", "1", "n", "", "q")
	if !strings.Contains(out, "2 servers go with it") || strings.Contains(out, "Removed subscription") {
		t.Errorf("decline:\n%s", out)
	}
	out = script(t, "5", "3", "1", "y", "", "q")
	if !strings.Contains(out, "Removed subscription") || !strings.Contains(out, "Subscriptions (0):") {
		t.Errorf("remove:\n%s", out)
	}
	// Nothing to pick, nothing to refresh, and an empty URL goes back.
	out = script(t, "5", "3", "2", "1", "", "", "q")
	if strings.Count(out, "Nothing here yet") != 2 {
		t.Errorf("empty paths:\n%s", out)
	}
	if out = script(t, "5", "3"); strings.Contains(out, "Removed") {
		t.Errorf("input that ended at the pick removed something:\n%s", out)
	}
}

// A name a panel chose is data: whatever control sequence it carries never
// reaches the terminal line mode is printing to.
func TestPlainSanitisesWhatItPrints(t *testing.T) {
	sandbox(t)
	hostile := "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@example.com:443?security=tls#evil%1B%5D52%3Bc%3BaGk%3D%07name"
	if _, errw, code := exec(t, "add", hostile); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	out := script(t, "1", "", "q")
	if strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, "evil") {
		t.Errorf("a control sequence reached the terminal:\n%q", out)
	}
}
