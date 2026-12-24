package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/store"
)

// aged is a subscription renewed every day and last fetched ago.
func aged(id string, ago time.Duration) app.SubscriptionSummary {
	at := goldenNow.Add(-ago).Unix()
	return app.SubscriptionSummary{ID: id, Name: id, IntervalMs: (24 * time.Hour).Milliseconds(), LastAttemptAt: at, LastSucceededAt: at}
}

func renewModel(svc Service, subs ...app.SubscriptionSummary) Model {
	return base(plainASCII, 80, 24).WithService(svc).WithClock(goldenNow).WithSubscriptions(subs)
}

func TestDueSubscription(t *testing.T) {
	failed := aged("failed", 31*time.Minute)
	failed.LastError = &store.SubscriptionError{Message: "503"}
	justFailed := aged("failed", 29*time.Minute)
	justFailed.LastError = failed.LastError
	mended := aged("mended", 2*time.Hour) // the error is from before the last success
	mended.LastError, mended.LastAttemptAt = failed.LastError, mended.LastSucceededAt-60
	manual := aged("manual", 48*time.Hour)
	manual.IntervalMs = 0
	hourly := justFailed
	hourly.IntervalMs = (10 * time.Minute).Milliseconds()
	for name, c := range map[string]struct {
		subs []app.SubscriptionSummary
		want string
	}{
		"its day is over":            {[]app.SubscriptionSummary{aged("a", time.Hour), aged("b", 25*time.Hour)}, "b"},
		"its day is not over":        {[]app.SubscriptionSummary{aged("a", 23*time.Hour)}, ""},
		"never fetched":              {[]app.SubscriptionSummary{{ID: "new", IntervalMs: 1000}}, "new"},
		"no interval":                {[]app.SubscriptionSummary{manual}, ""},
		"failed half an hour ago":    {[]app.SubscriptionSummary{failed}, "failed"},
		"failed just now":            {[]app.SubscriptionSummary{justFailed}, ""},
		"failed, with a short pause": {[]app.SubscriptionSummary{hourly}, "failed"},
		"failed once, fetched since": {[]app.SubscriptionSummary{mended}, ""},
	} {
		if s, _ := renewModel(&fakeService{}, c.subs...).dueSubscription(); s.ID != c.want {
			t.Errorf("%s: %q is due, want %q", name, s.ID, c.want)
		}
	}
	due := renewModel(&fakeService{}, aged("a", 48*time.Hour))
	for name, change := range map[string]func(*Model){
		"one is being fetched":        func(m *Model) { m.renewing = "b" },
		"the reader fetches one":      func(m *Model) { m.refreshing = "b" },
		"one is being added":          func(m *Model) { m.addBusy = true },
		"a connection is starting":    func(m *Model) { m.connecting = true },
		"a connection is ending":      func(m *Model) { m.stopping = true },
		"the network is held closed":  func(m *Model) { m.held = heldGrace },
		"it was tried and not stored": func(m *Model) { m.renewed = map[string]time.Time{"a": goldenNow.Add(-time.Minute)} },
	} {
		m := due
		change(&m)
		if _, ok := m.dueSubscription(); ok {
			t.Errorf("%s: due all the same", name)
		}
	}
}

func TestRenewing(t *testing.T) {
	svc := &fakeService{refreshRes: &app.RefreshResult{Kept: 3}}
	m := renewModel(svc, aged("a", 48*time.Hour))
	next, cmd := m.renew()
	msg := runCmd(cmd)
	if len(svc.refreshed) != 1 || next.renewing != "a" || next.busy() {
		t.Fatalf("fetched %v, renewing %q", svc.refreshed, next.renewing)
	}
	if again, cmd := next.renew(); cmd != nil || again.renewing != "a" {
		t.Error("fetched twice at once")
	}
	after, _ := next.Update(msg)
	if got := after.(Model); got.flash != "" || got.renewing != "" {
		t.Errorf("nothing changed, and it said %q", got.flash)
	}
	changed := refreshedMsg{auto: true, name: "a", res: &app.RefreshResult{Added: 2, Kept: 1}}
	after, _ = next.Update(changed)
	if got := after.(Model).flash; !strings.Contains(got, "a") || got == "" {
		t.Errorf("a change was not said: %q", got)
	}
	reading := next
	reading.say("Something else.")
	after, _ = reading.Update(changed)
	if got := after.(Model).flash; got != "Something else." {
		t.Errorf("a message being read gave way to %q", got)
	}
	after, _ = next.Update(refreshedMsg{auto: true, name: "a", err: errors.New("503")})
	if got := after.(Model); got.flash != "" {
		t.Errorf("a failure nobody asked about said %q", got.flash)
	}
}

// The clock's tick is what notices, and only in a window that is looked at.
func TestTickRenews(t *testing.T) {
	m := renewModel(&fakeService{refreshRes: &app.RefreshResult{}}, aged("a", 48*time.Hour))
	next, _ := m.Update(tickMsg{at: goldenNow})
	if next.(Model).renewing != "a" {
		t.Error("the tick fetched nothing")
	}
	away, _ := m.Update(tea.BlurMsg{})
	if away, _ = away.Update(tickMsg{at: goldenNow}); away.(Model).renewing != "" {
		t.Error("fetched behind another window")
	}
}

// The interface fetches in silence, so a reader can ask for what is being fetched:
// a second fetch would be refused, and the first one is their answer.
func TestRefreshWhileRenewing(t *testing.T) {
	svc := &fakeService{refreshRes: &app.RefreshResult{Kept: 3}}
	m := renewModel(svc, aged("a", 48*time.Hour))
	m, _ = m.renew()
	m.pane = paneSubs
	asked, cmd := m.Update(keyPress("r"))
	if got := asked.(Model); cmd != nil && len(drain(cmd)) != 0 || got.refreshing == "" {
		t.Fatalf("a second fetch went out, refreshing %q", got.refreshing)
	}
	done := refreshedMsg{auto: true, name: "a", err: errors.New("the panel answered 503")}
	after, _ := asked.Update(done)
	if got := after.(Model); got.refreshing != "" || got.renewing != "" || !strings.Contains(got.flash, "503") {
		t.Errorf("refreshing %q, said %q", got.refreshing, got.flash)
	}
	// Every subscription: once the one that is out has come in.
	asked, cmd = m.Update(keyPress("R"))
	if got := asked.(Model); len(drain(cmd)) != 0 || got.refreshing == "" || svc.refreshedAll != 0 {
		t.Fatalf("asked at once: refreshing %q, %d runs", got.refreshing, svc.refreshedAll)
	}
	after, cmd = asked.Update(done)
	if drain(cmd); svc.refreshedAll != 1 || after.(Model).refreshing == "" {
		t.Errorf("%d runs after it, refreshing %q", svc.refreshedAll, after.(Model).refreshing)
	}
}
