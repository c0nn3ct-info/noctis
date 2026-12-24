package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/observe"
	"noctis/internal/store"
	"noctis/internal/subs"
)

// routedApp has one subscription, a direct fetcher and one behind the session.
func routedApp(t *testing.T, route string) (a *App, direct, via *fakeFetcher, dialled *[]string) {
	t.Helper()
	a, direct = subsApp(t)
	direct.bodies[subURL] = linkNL
	if _, err := a.AddSubscription(context.Background(), AddSubscriptionInput{URL: subURL, Name: "Sub"}); err != nil {
		t.Fatal(err)
	}
	direct.seen = nil
	via = &fakeFetcher{bodies: map[string]string{subURL: linkNL + "\n" + linkDE}, errs: map[string]error{}}
	dialled = &[]string{}
	a.SubsVia = func(socks string) Fetcher {
		*dialled = append(*dialled, socks)
		return via
	}
	if _, err := a.SetConfig("fetchRoute", route); err != nil {
		t.Fatal(err)
	}
	return a, direct, via, dialled
}

func publish(t *testing.T, a *App, rec observe.Record) {
	t.Helper()
	rec.SessionID = "aaaa0000-0000-4000-8000-00000000000" + string(rune('0'+rec.StartedAt))
	if rec.Owner.PID == 0 {
		rec.Owner = observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}
	}
	if rec.Lifecycle == "" {
		rec.Lifecycle = observe.Active
	}
	if rec.Surface == "" {
		rec.Surface = "system"
	}
	if err := observe.Open(a.Dirs.Run).Write(&rec); err != nil {
		t.Fatal(err)
	}
}

func mixedAt(port int) []compile.Endpoint {
	return []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: port}}
}

func TestFetchRouteDirect(t *testing.T) {
	a, direct, via, _ := routedApp(t, "direct")
	publish(t, a, observe.Record{StartedAt: 1, Endpoints: mixedAt(1080)})
	direct.errs[subURL] = errors.New("connection refused")
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); err == nil || len(via.seen) != 0 {
		t.Errorf("err %v, %d requests went through the session", err, len(via.seen))
	}
}

// The strict setting never falls back: a request the user wanted hidden would
// leave in the open, and nothing would say so.
func TestFetchRouteTunnel(t *testing.T) {
	a, direct, via, dialled := routedApp(t, "tunnel")
	_, err := a.RefreshSubscription(context.Background(), "Sub")
	if !errors.Is(err, ErrNoFetchRoute) || len(direct.seen) != 0 {
		t.Fatalf("nothing connected: err %v, %d direct requests", err, len(direct.seen))
	}
	st, _ := a.Store.Read()
	if e := st.Subscriptions[0].LastError; e == nil || e.Code != "not_connected" {
		t.Errorf("recorded error = %+v", e)
	}
	// Sessions that are not to be used: one whose owner is gone, one still
	// starting, the browser's, and one with nothing to connect to.
	publish(t, a, observe.Record{StartedAt: 1, Owner: observe.Owner{PID: deadPID, StartedAt: 1}, Endpoints: mixedAt(1)})
	publish(t, a, observe.Record{StartedAt: 2, Lifecycle: observe.Stopping, Endpoints: mixedAt(2)})
	publish(t, a, observe.Record{StartedAt: 3, Surface: observe.SurfaceBrowser, Endpoints: mixedAt(3)})
	publish(t, a, observe.Record{StartedAt: 4})
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); !errors.Is(err, ErrNoFetchRoute) {
		t.Fatalf("an unusable session was used: %v", err)
	}
	publish(t, a, observe.Record{StartedAt: 5, Endpoints: mixedAt(1085)})
	publish(t, a, observe.Record{StartedAt: 6, Endpoints: mixedAt(1086)})
	res, err := a.RefreshSubscription(context.Background(), "Sub")
	if err != nil || res.Added != 1 || len(via.seen) != 1 || len(direct.seen) != 0 {
		t.Fatalf("through the session: %+v %v", res, err)
	}
	if got := strings.Join(*dialled, " "); got != "127.0.0.1:1086" {
		t.Errorf("went through %s, want the newest session", got)
	}
	// A session that captures the machine takes the request as it is.
	publish(t, a, observe.Record{StartedAt: 7, Mode: 3, Endpoints: mixedAt(1087)})
	if _, err := a.RefreshSubscription(context.Background(), "Sub"); err != nil || len(direct.seen) != 1 || len(via.seen) != 1 {
		t.Errorf("mode 3: err %v, %d plain, %d through a listener", err, len(direct.seen), len(via.seen))
	}
}

func TestFetchRouteAuto(t *testing.T) {
	refused := errors.New("connection refused")
	for _, c := range []struct {
		name           string
		connected      bool
		direct, via    error
		wantVia        int
		wantErr, wants string
	}{
		{name: "answers directly", connected: true},
		{name: "nothing connected", direct: refused, wantErr: "connection refused"},
		{name: "blocked directly", connected: true, direct: refused, wantVia: 1},
		{name: "never answers", connected: true, direct: context.DeadlineExceeded, wantVia: 1},
		// The panel did answer. Asking again from another address is another question.
		{name: "refused by the panel", connected: true, direct: &subs.HTTPError{Status: 403}, wantErr: "HTTP 403"},
		{name: "refused by the panel on the second try", connected: true, direct: refused, via: &subs.HTTPError{Status: 404}, wantVia: 1, wantErr: "HTTP 404"},
		{name: "unreachable either way", connected: true, direct: refused, via: errors.New("host unreachable"), wantVia: 1, wantErr: "connection refused; through the connection: host unreachable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, direct, via, _ := routedApp(t, "auto")
			if c.connected {
				publish(t, a, observe.Record{StartedAt: 1, Endpoints: mixedAt(1080)})
			}
			if c.direct != nil {
				direct.errs[subURL] = c.direct
			}
			if c.via != nil {
				via.errs[subURL] = c.via
			}
			_, err := a.RefreshSubscription(context.Background(), "Sub")
			if got := errString(err); got != c.wantErr {
				t.Errorf("err = %q, want %q", got, c.wantErr)
			}
			if len(direct.seen) != 1 || len(via.seen) != c.wantVia {
				t.Errorf("%d direct, %d through the session; want 1 and %d", len(direct.seen), len(via.seen), c.wantVia)
			}
		})
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Cancelling is not a panel that does not answer: no second attempt follows it.
func TestFetchRouteAutoCancelled(t *testing.T) {
	a, direct, via, _ := routedApp(t, "auto")
	publish(t, a, observe.Record{StartedAt: 1, Endpoints: mixedAt(1080)})
	ctx, cancel := context.WithCancel(context.Background())
	direct.onFetch, direct.errs[subURL] = cancel, context.Canceled
	if _, err := a.RefreshSubscription(ctx, "Sub"); !errors.Is(err, context.Canceled) || len(via.seen) != 0 {
		t.Errorf("err %v, %d requests through the session", err, len(via.seen))
	}
}

func TestFetchRouteUnreadable(t *testing.T) {
	a, _, _, _ := routedApp(t, "auto")
	// A registry that does not read is no session, not a failed refresh.
	if err := os.RemoveAll(a.Dirs.Run); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Dirs.Run, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, connected := a.sessionSOCKS(); connected {
		t.Error("a session was read out of nothing")
	}
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.fetchSubscription(context.Background(), subURL, "id"); !errors.Is(err, store.ErrCorrupt) {
		t.Errorf("corrupt store: %v", err)
	}
}

// Open wires the second client to the address it is given.
func TestOpenFetchesThroughASession(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := a.SubsVia("127.0.0.1:1").Fetch(ctx, "http://panel.invalid/sub/secret", subs.Headers{})
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:1") || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v", err)
	}
}
