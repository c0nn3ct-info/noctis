package ui

import (
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

// groupedServers is a library with two subscriptions and a manual server, so the
// left pane lists Alpha, Beta and Manual (the manual bucket last, §5.3).
func groupedServers() []app.ServerSummary {
	return []app.ServerSummary{
		{ID: "a1", Name: "ams-1", Protocol: "vless", Transport: "ws", SubscriptionID: "s1", Subscription: "Alpha", Source: "subscription"},
		{ID: "a2", Name: "ams-2", Protocol: "vless", SubscriptionID: "s1", Subscription: "Alpha", Source: "subscription"},
		{ID: "b1", Name: "ber-1", Protocol: "vless", SubscriptionID: "s2", Subscription: "Beta", Source: "subscription"},
		{ID: "m1", Name: "home", Protocol: "ssh", Source: "manual"},
	}
}

func groupedModel() Model {
	return New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(100, 24).WithServers(groupedServers())
}

func TestSubscriptionsOrdered(t *testing.T) {
	subs := groupedModel().subscriptions()
	want := []struct {
		name  string
		count int
	}{{"Alpha", 2}, {"Beta", 1}, {"Manual", 1}}
	if len(subs) != len(want) {
		t.Fatalf("got %d subscriptions, want %d: %+v", len(subs), len(want), subs)
	}
	for i, w := range want {
		if subs[i].name != w.name || subs[i].count != w.count {
			t.Errorf("subscription %d = {%q, %d}, want {%q, %d}", i, subs[i].name, subs[i].count, w.name, w.count)
		}
	}
}

func TestSubServersFollowSelection(t *testing.T) {
	m := groupedModel()
	names := func() []string {
		var out []string
		for _, s := range m.subServers() {
			out = append(out, s.Name)
		}
		return out
	}
	if got := names(); len(got) != 2 || got[0] != "ams-1" || got[1] != "ams-2" {
		t.Errorf("Alpha servers = %v, want [ams-1 ams-2]", got)
	}
	m.subCursor = 1
	if got := names(); len(got) != 1 || got[0] != "ber-1" {
		t.Errorf("Beta servers = %v, want [ber-1]", got)
	}
	m.subCursor = 2
	if got := names(); len(got) != 1 || got[0] != "home" {
		t.Errorf("Manual servers = %v, want [home]", got)
	}
}

func TestEnterDrillsIntoServersPane(t *testing.T) {
	m := groupedModel()
	m.pane = paneSubs // as if focus had moved to the subscriptions pane
	mm, _ := m.Update(keyPress("enter"))
	r := mm.(Model)
	if r.pane != paneServers {
		t.Fatalf("Enter did not focus the servers pane: %v", r.pane)
	}
	s, ok := r.focusedServer()
	if !ok || s.Name != "ams-1" {
		t.Errorf("focused server after drill = %+v (ok=%v), want ams-1", s, ok)
	}
}

func TestTabAndArrowsCrossPanes(t *testing.T) {
	m := groupedModel() // starts on the servers pane
	mm, _ := m.Update(keyPress("tab"))
	if mm.(Model).pane != paneSubs {
		t.Error("Tab did not move to the subscriptions pane")
	}
	mm, _ = mm.Update(keyPress("tab"))
	if mm.(Model).pane != paneServers {
		t.Error("Tab did not move back to the servers pane")
	}
	mm, _ = mm.Update(keyPress("left"))
	if mm.(Model).pane != paneSubs {
		t.Error("left did not move to the subscriptions pane")
	}
	mm, _ = mm.Update(keyPress("right"))
	if mm.(Model).pane != paneServers {
		t.Error("right did not move to the servers pane")
	}
}

func TestNavigatingSubsResetsServerCursor(t *testing.T) {
	m := groupedModel()
	// Move down to Alpha's second server on the servers pane.
	mm, _ := m.Update(keyPress("down"))
	if mm.(Model).cursor != 1 {
		t.Fatalf("server cursor %d, want 1", mm.(Model).cursor)
	}
	// Cross to the subscriptions pane and move to Beta: the right cursor resets.
	mm, _ = mm.Update(keyPress("left"))
	mm, _ = mm.Update(keyPress("down"))
	r := mm.(Model)
	if r.subCursor != 1 {
		t.Fatalf("subscription cursor %d, want 1 (Beta)", r.subCursor)
	}
	if r.cursor != 0 {
		t.Errorf("server cursor not reset on subscription change: %d", r.cursor)
	}
}

func TestRenderShowsPanesAndTransport(t *testing.T) {
	out := groupedModel().render()
	for _, want := range []string{"SUBSCRIPTIONS", "Alpha", "Beta", "Manual", "TRANSPORT", "ws"} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}
}

func TestPingWholeSubscriptionFromSubsPane(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs // Alpha selected, focus on the subscriptions pane
	mm, cmd := m.Update(keyPress("p"))
	r := mm.(Model)
	if !r.pinging["a1"] || !r.pinging["a2"] {
		t.Errorf("subscription ping did not mark both members: %+v", r.pinging)
	}
	if r.pinging["b1"] {
		t.Error("subscription ping marked a member of another subscription")
	}
	if _, ok := runCmd(cmd).(pingDoneMsg); !ok {
		t.Fatal("ping produced no pingDoneMsg")
	}
}

func TestPingOneServerFromServersPane(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc) // servers pane, cursor on ams-1
	mm, _ := m.Update(keyPress("p"))
	r := mm.(Model)
	if !r.pinging["a1"] {
		t.Error("server ping did not mark the focused server")
	}
	if r.pinging["a2"] {
		t.Error("server ping marked another server")
	}
}

func TestRefreshSelectedSubscription(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	_, cmd := m.Update(keyPress("r"))
	_ = runCmd(cmd)
	if len(svc.refreshed) != 1 || svc.refreshed[0] != "s1" {
		t.Errorf("refreshed %v, want [s1]", svc.refreshed)
	}
}

func TestRefreshManualIsNoOp(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	m.subCursor = 2 // Manual
	_, cmd := m.Update(keyPress("r"))
	if cmd != nil {
		t.Error("r on the manual bucket produced a refresh command")
	}
	if len(svc.refreshed) != 0 {
		t.Errorf("refreshed a manual bucket: %v", svc.refreshed)
	}
}

func TestRefreshAll(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	mm, cmd := m.Update(keyPress("R"))
	if mm.(Model).screen != ScreenServers {
		t.Fatal("R changed the screen")
	}
	if _, ok := runCmd(cmd).(refreshedMsg); !ok {
		t.Fatal("R produced no refreshedMsg")
	}
	if svc.refreshedAll != 1 {
		t.Errorf("RefreshAll called %d times, want 1", svc.refreshedAll)
	}
}

func TestRefreshAllOffServersIsNoOp(t *testing.T) {
	svc := &fakeService{}
	m := groupedModel().WithService(svc)
	m.screen = ScreenTunnels // R is the routing mode on Routes, nothing here
	_, cmd := m.Update(keyPress("R"))
	if cmd != nil || svc.refreshedAll != 0 {
		t.Error("R acted off the servers screen")
	}
}

func TestEnterInSubsPaneDoesNotConnect(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("ams-1")}
	m := groupedModel().WithService(svc)
	m.pane = paneSubs // focus on the subscriptions pane
	mm, cmd := m.Update(keyPress("enter"))
	if mm.(Model).connecting {
		t.Error("Enter in the subscriptions pane started a connection")
	}
	if cmd != nil {
		if _, ok := runCmd(cmd).(connectedMsg); ok {
			t.Error("Enter in the subscriptions pane produced a connect command")
		}
	}
}

func TestConnectFromServersPane(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("ams-1")}
	m := groupedModel().WithService(svc) // servers pane, cursor on ams-1
	mm, cmd := m.Update(keyPress("enter"))
	if !mm.(Model).connecting {
		t.Error("Enter in the servers pane did not start connecting")
	}
	if _, ok := runCmd(cmd).(connectedMsg); !ok {
		t.Error("Enter in the servers pane produced no connect command")
	}
}

func TestGroupServersCoversFilteredOut(t *testing.T) {
	m := groupedModel()
	m.filter = "ams-1"
	if got := m.groupServers("sub:s1"); len(got) != 2 {
		t.Errorf("group = %v, want both servers whatever the filter hides", got)
	}
}

func TestFilterNarrowsRightPaneKeepsSubs(t *testing.T) {
	m := groupedModel()
	m.filter = "ams-1"
	// Both subscriptions and the manual bucket still list on the left.
	if len(m.subscriptions()) != 3 {
		t.Errorf("filter changed the subscriptions pane: %+v", m.subscriptions())
	}
	// The right pane (Alpha) shows only the match.
	ss := m.subServers()
	if len(ss) != 1 || ss[0].Name != "ams-1" {
		t.Errorf("filtered right pane = %+v, want [ams-1]", ss)
	}
}
