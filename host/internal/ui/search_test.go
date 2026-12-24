package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// searching is a library in two groups with the search open on the first.
func searching(t *testing.T) Model {
	t.Helper()
	m := base(present.Profile{Plain: true, Glyphs: present.GlyphASCII}, 100, 24)
	m = m.WithSubscriptions([]app.SubscriptionSummary{{ID: "a", Name: "Acme"}, {ID: "b", Name: "Blue"}}).
		WithServers([]app.ServerSummary{
			{ID: "1", Name: "🇳🇱 Amsterdam", Protocol: "vless", Transport: "ws /path", Security: "reality", SubscriptionID: "a"},
			{ID: "2", Name: "🇸🇪 Sweden", Protocol: "trojan", SubscriptionID: "a"},
			{ID: "3", Name: "🇩🇪 Frankfurt", Protocol: "shadowsocks", SubscriptionID: "b"},
			{ID: "4", Name: "fi-hel-1", Protocol: "vless", Transport: "grpc", SubscriptionID: "b"},
			{ID: "5", Name: "home", Protocol: "wireguard"},
		})
	m.cursor = 1
	return pressAll(m, "/")
}

func pressAll(m Model, keys ...string) Model {
	var next tea.Model = m
	for _, k := range keys {
		next, _ = next.Update(keyPress(k))
	}
	return next.(Model)
}

func typed(m Model, s string) Model { return typeKeys(m, s).(Model) }

func names(ss []app.ServerSummary) string {
	var out []string
	for _, s := range ss {
		out = append(out, s.ID)
	}
	return strings.Join(out, ",")
}

func TestSearchFindsByWhatIsKnown(t *testing.T) {
	for q, want := range map[string]string{
		"frankfurt":    "3",
		"germany":      "3",
		"ger":          "3",
		"de":           "2,3", // in "Sweden", and Germany's code
		"finland":      "4",   // written as a code, with no flag
		"vless":        "1,4",
		"shadow":       "3",
		"ss":           "3",
		"wg":           "5",
		"ws":           "1",
		"path":         "", // what follows the transport is not searched
		"reality":      "1",
		"vless fin":    "4", // every word, in any order
		"nether VLESS": "1",
		"land":         "", // the rest is found by how it begins
		"   ":          "1,2,3,4,5",
	} {
		m := searching(t)
		m.filter = q
		if got := names(m.visibleServers()); got != want {
			t.Errorf("%q finds %q, want %q", q, got, want)
		}
	}
}

func TestSearchOpensTheGroupWithMatches(t *testing.T) {
	m := typed(searching(t), "fra")
	if s, ok := m.focusedServer(); !ok || s.ID != "3" {
		t.Fatalf("focused = %+v (%v), want Frankfurt from the other subscription", s, ok)
	}
	out := m.render()
	for _, want := range []string{"Acme       (0)", "Blue       (1)", "Manual     (0)", "1 of 2 servers found"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	// A query the first group answers too comes back to it.
	m = pressAll(m, "backspace", "backspace", "backspace")
	if m = typed(m, "sw"); m.selectedSubKey() != "sub:a" {
		t.Errorf("group = %q, want the one the search began in", m.selectedSubKey())
	}
}

func TestSearchArrowsAndEnter(t *testing.T) {
	m := pressAll(typed(searching(t), "e"), "down")
	if !m.filtering || m.cursor != 1 {
		t.Fatalf("filtering = %v, cursor = %d: the arrows walk the matches", m.filtering, m.cursor)
	}
	m = pressAll(m, "enter")
	if s, _ := m.focusedServer(); m.filtering || m.filter != "e" || s.ID != "2" {
		t.Errorf("Enter keeps the query and the row: %q on %q", m.filter, s.ID)
	}
	// Escape then drops the query and stays on the server it was used to find.
	m = pressAll(m, "esc")
	if s, _ := m.focusedServer(); m.filter != "" || s.ID != "2" {
		t.Errorf("after Escape: %q on %q", m.filter, s.ID)
	}
}

func TestSearchEscapeGoesBack(t *testing.T) {
	m := pressAll(typed(searching(t), "home"), "esc")
	if s, _ := m.focusedServer(); m.selectedSubKey() != "sub:a" || s.ID != "2" {
		t.Errorf("Escape left the reader on %q in %q", s.ID, m.selectedSubKey())
	}
}

func TestSearchPasteAndNothingFound(t *testing.T) {
	next, _ := searching(t).Update(tea.PasteMsg{Content: "Frankfurt"})
	if s, _ := next.(Model).focusedServer(); s.ID != "3" {
		t.Errorf("a pasted name found %q", s.ID)
	}
	m := typed(searching(t), "zzzz")
	if m.selectedSubKey() != "sub:a" || !strings.Contains(m.render(), `No server matches "zzzz"`) {
		t.Errorf("group %q:\n%s", m.selectedSubKey(), m.render())
	}
}

func TestSearchSaysWhereTheRestIs(t *testing.T) {
	m := typed(searching(t), "fra")
	m.subCursor = 0
	if out := m.render(); !strings.Contains(out, "1 server matches in another list.") || !strings.Contains(out, "Press left") {
		t.Errorf("an empty list does not say where the match is:\n%s", out)
	}
	m = m.WithSize(64, 24)
	if out := m.render(); !strings.Contains(out, "1 more in other lists") || !strings.Contains(out, "Press left or right") {
		t.Errorf("narrow:\n%s", out)
	}
}

// The answer kept between frames is for the query and the list it was made from.
func TestSearchForgetsAnOldList(t *testing.T) {
	m := typed(searching(t), "germany")
	if got := names(m.visibleServers()); got != "3" {
		t.Fatalf("found %q", got)
	}
	next, _ := m.Update(reloadedMsg{subs: m.subs, profiles: m.profiles, servers: []app.ServerSummary{
		{ID: "8", Name: "home", SubscriptionID: "a"}, {ID: "9", Name: "🇩🇪 Berlin", SubscriptionID: "a"},
	}})
	if got := names(next.(Model).visibleServers()); got != "9" {
		t.Errorf("after a reload found %q", got)
	}
	if got := names(m.visibleServers()); got != "3" {
		t.Errorf("the model before it finds %q", got)
	}
	if m.searched = nil; names(m.visibleServers()) != "3" {
		t.Error("a model without the memo finds nothing")
	}
}

func BenchmarkSearchFrame(b *testing.B) {
	m := base(present.Profile{Plain: true, Glyphs: present.GlyphASCII}, 100, 30).WithServers(manyServers(2000))
	m.filter = "germany vless"
	for b.Loop() {
		_ = m.render()
	}
}
