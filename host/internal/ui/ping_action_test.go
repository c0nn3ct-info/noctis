package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/observe"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

// fakeService returns canned ping results for the requested ids.
type fakeService struct {
	results      map[string]app.PingResult
	pingErr      error
	calls        [][]string
	selected     string
	removed      []string
	added        [][]string
	addOK        int // how many AddedNew entries AddServers reports
	listOut      []app.ServerSummary
	profOut      []app.ProfileSummary
	cfgOut       []app.ConfigEntry
	statusOut    *observe.Listing
	stopped      []string
	stopOutcome  string // what a stop request came to; "" is stopped
	stopErr      error
	connectedRef string
	connOut      *fakeConn
	connErr      error
	routing      string
	routingSet   string
	selErr       error
	refreshed    []string // subscription refs passed to RefreshSubscription
	refreshedAll int      // times RefreshAll was called
	// What a refresh answers, and the subscriptions and routing a reload reads.
	refreshRes    *app.RefreshResult
	refreshAllRes []app.RefreshOutcome
	refreshErr    error
	subsOut       []app.SubscriptionSummary
	routingStored string
	routingErr    error
	exportPath    string   // the path the last ExportLog was asked for
	exportLines   []string // the lines it was handed
	exportErr     error
	addErr        error
	undoBack      int
	undoErr       error
	detail        *domain.Server
	detailErr     error
	edited        app.EditServerInput
	editRes       app.EditResult
	editErr       error
	subDetail     app.SubscriptionSummary
	subDetailErr  error
	subEdited     app.EditSubscriptionInput
	subEditErr    error
	tunOK         bool
	// The mode-3 controls: what the state read and the watch answer, and how
	// often Retry and Restore were asked for and what they returned.
	tunState   privileged.TUNInfo
	tunErr     error
	watchInfo  privileged.TUNInfo
	watchErr   error
	watched    []uint64 // the sinceGen of every watch
	retries    int
	retryErr   error
	restores   int
	restoreErr error
	// watchedTUN is what the session's watcher reports, when tunWatched.
	watchedTUN app.TUNWatch
	tunWatched bool
	// The profile calls the Routes screen makes, recorded for the tests.
	profShown    string
	profSelected string
	profCleared  int
	profCreated  string
	profMade     app.ProfileSummary // what CreateProfile and ForkProfile return
	profEdits    []app.EditProfileInput
	profForked   [2]string // {ref, name}
	profRenamed  [2]string // {ref, name}
	profRemoved  []string
	profDetail   app.ProfileDetail
	profWrote    [2]string // {ref, path} of the last ExportProfile
	profRead     string    // the path of the last ImportProfile
	profFileErr  error
	profErr      error
	renameErr    error
	configSet    [2]string   // {name, value} of the last SetConfig
	configSaved  [][2]string // every SetConfig, in order — the settings form saves in a batch
	configErr    error
	uriErr       error
	// The add overlay's other paths and the subscription removal.
	imported     []string           // texts passed to ImportText
	addEntries   []app.AddEntry     // extra entries AddServers and ImportText report
	subAdded     []string           // URLs passed to AddSubscription
	subAddRes    *app.RefreshResult // what AddSubscription answers
	subAddErr    error
	subRemoved   []string
	subRemoveRes app.RemoveSubscriptionResult
	subRemoveErr error
}

func (f *fakeService) ImportText(text string) (app.AddResult, error) {
	if f.addErr != nil {
		return app.AddResult{}, f.addErr
	}
	f.imported = append(f.imported, text)
	return f.addResult(), nil
}

// addResult is the canned answer of an add: addOK new servers, then whatever
// addEntries holds.
func (f *fakeService) addResult() app.AddResult {
	var res app.AddResult
	for i := 0; i < f.addOK; i++ {
		res.Entries = append(res.Entries, app.AddEntry{Outcome: app.AddedNew})
	}
	res.Entries = append(res.Entries, f.addEntries...)
	return res
}

func (f *fakeService) AddSubscription(_ context.Context, in app.AddSubscriptionInput) (*app.RefreshResult, error) {
	f.subAdded = append(f.subAdded, in.URL)
	if f.subAddErr != nil {
		return nil, f.subAddErr
	}
	if f.subAddRes != nil {
		return f.subAddRes, nil
	}
	return &app.RefreshResult{Subscription: "panel"}, nil
}

func (f *fakeService) RemoveSubscriptions(refs []string) (app.RemoveSubscriptionResult, error) {
	f.subRemoved = append(f.subRemoved, refs...)
	return f.subRemoveRes, f.subRemoveErr
}

func (f *fakeService) RefreshSubscription(_ context.Context, ref string) (*app.RefreshResult, error) {
	f.refreshed = append(f.refreshed, ref)
	return f.refreshRes, f.refreshErr
}

func (f *fakeService) RefreshAll(_ context.Context) ([]app.RefreshOutcome, error) {
	f.refreshedAll++
	return f.refreshAllRes, f.refreshErr
}

func (f *fakeService) ListSubscriptions() ([]app.SubscriptionSummary, error) { return f.subsOut, nil }

func (f *fakeService) RoutingMode() (string, error) { return f.routingStored, f.routingErr }

func (f *fakeService) SetConfig(name, value string) error {
	f.configSet = [2]string{name, value}
	if f.configErr != nil {
		return f.configErr
	}
	f.configSaved = append(f.configSaved, [2]string{name, value})
	return nil
}

func (f *fakeService) ServerURI(ref string) (string, error) {
	if f.uriErr != nil {
		return "", f.uriErr
	}
	return "vless://" + ref + "@example.net:443", nil
}

var errAdd = errors.New("nothing to add")

func (f *fakeService) ServerDetail(ref string) (*domain.Server, error) {
	if f.detailErr != nil {
		return nil, f.detailErr
	}
	if f.detail != nil {
		return f.detail, nil
	}
	return &domain.Server{ID: ref, Name: "one", Protocol: "vless", Host: "nl.example", Port: 443,
		UUID: "d342d11e-d424-4583-b36e-524ab1f0afa4", Raw: "vless://x"}, nil
}

func (f *fakeService) EditServer(ref string, in app.EditServerInput) (app.EditResult, error) {
	f.edited = in
	if f.editErr != nil {
		return app.EditResult{}, f.editErr
	}
	res := f.editRes
	if res.Server.ID == "" {
		res.Server = app.ServerSummary{ID: ref, Name: "one"}
	}
	return res, nil
}

func (f *fakeService) TUNSupported() (bool, string) {
	if f.tunOK {
		return true, ""
	}
	return false, "no broker in the test"
}

func (f *fakeService) SubscriptionDetail(ref string) (app.SubscriptionSummary, error) {
	if f.subDetailErr != nil {
		return app.SubscriptionSummary{}, f.subDetailErr
	}
	s := f.subDetail
	if s.ID == "" {
		s = app.SubscriptionSummary{ID: ref, Name: "Sub", URL: "https://panel.example/sub", IntervalMs: 86_400_000}
	}
	return s, nil
}

func (f *fakeService) EditSubscription(ref string, in app.EditSubscriptionInput) (app.SubscriptionSummary, error) {
	f.subEdited = in
	if f.subEditErr != nil {
		return app.SubscriptionSummary{}, f.subEditErr
	}
	name := "Sub"
	if in.Name != nil {
		name = *in.Name
	}
	return app.SubscriptionSummary{ID: ref, Name: name}, nil
}

func (f *fakeService) UndoRemove() (int, error) {
	if f.undoErr != nil {
		return 0, f.undoErr
	}
	return f.undoBack, nil
}

func (f *fakeService) ExportProfile(ref, path string) (string, error) {
	f.profWrote = [2]string{ref, path}
	if f.profFileErr != nil {
		return "", f.profFileErr
	}
	return "/tmp/" + path, nil
}

func (f *fakeService) ImportProfile(path string) (string, error) {
	f.profRead = path
	if f.profFileErr != nil {
		return "", f.profFileErr
	}
	return "profile", nil
}

func (f *fakeService) ShowProfile(ref string) (app.ProfileDetail, error) {
	f.profShown = ref
	if f.profErr != nil {
		return app.ProfileDetail{}, f.profErr
	}
	return f.profDetail, nil
}

func (f *fakeService) SelectProfile(ref string) error {
	f.profSelected = ref
	return f.profErr
}

func (f *fakeService) ClearProfile() error {
	f.profCleared++
	return f.profErr
}

func (f *fakeService) CreateProfile(name string) (app.ProfileSummary, error) {
	f.profCreated = name
	return f.profMade, f.profErr
}

func (f *fakeService) ForkProfile(ref, name string) (app.ProfileSummary, error) {
	f.profForked = [2]string{ref, name}
	return f.profMade, f.profErr
}

// EditProfile applies the change to profDetail the way the store does, so a page
// that goes on from the answer goes on from what would be stored.
func (f *fakeService) EditProfile(ref string, in app.EditProfileInput) (app.ProfileDetail, error) {
	f.profEdits = append(f.profEdits, in)
	if f.profErr != nil {
		return app.ProfileDetail{}, f.profErr
	}
	d := &f.profDetail
	lists := map[string]*[]string{
		"proxy domain": &d.ProxyDomains, "proxy geosite": &d.ProxyGeosite, "proxy geoip": &d.ProxyGeoIP,
		"direct domain": &d.DirectDomains, "direct geosite": &d.DirectGeosite, "direct geoip": &d.DirectGeoIP,
		"block domain": &d.BlockDomains, "block geosite": &d.BlockGeosite, "block geoip": &d.BlockGeoIP,
	}
	for _, e := range in.Rules {
		list := lists[e.Bucket+" "+e.Kind]
		kept := []string{}
		for _, v := range *list {
			if v != e.Value {
				kept = append(kept, v)
			}
		}
		if !e.Remove {
			kept = append(kept, e.Value)
		}
		*list = kept
	}
	if in.Final != nil {
		d.Final = *in.Final
	}
	d.ID, d.Rules = ref, len(rowsOf(*d))
	return *d, nil
}

func (f *fakeService) RenameProfile(ref, name string) error {
	f.profRenamed = [2]string{ref, name}
	return f.profErr
}

func (f *fakeService) RemoveProfiles(refs []string) error {
	f.profRemoved = refs
	return f.profErr
}

// ExportLog records what the interface asked to write, so a test can check the
// lines and the path without touching the filesystem.
func (f *fakeService) ExportLog(path string, lines []string) (string, error) {
	f.exportPath, f.exportLines = path, lines
	if f.exportErr != nil {
		return "", f.exportErr
	}
	return "/tmp/" + path, nil
}

func (f *fakeService) AddServers(uris []string) (app.AddResult, error) {
	if f.selErr != nil {
		return app.AddResult{}, f.selErr
	}
	if f.addErr != nil {
		return app.AddResult{}, f.addErr
	}
	f.added = append(f.added, uris)
	return f.addResult(), nil
}

func (f *fakeService) ListServers() ([]app.ServerSummary, error) {
	return f.listOut, nil
}

func (f *fakeService) ListProfiles() ([]app.ProfileSummary, error) { return f.profOut, nil }

func (f *fakeService) EffectiveConfig() ([]app.ConfigEntry, error) { return f.cfgOut, nil }

func (f *fakeService) Status() (*observe.Listing, error) { return f.statusOut, nil }

func (f *fakeService) StopSession(_ context.Context, ref string, _ time.Duration) (*app.StopOutcome, error) {
	f.stopped = append(f.stopped, ref)
	if f.stopErr != nil {
		return nil, f.stopErr
	}
	out := f.stopOutcome
	if out == "" {
		out = "stopped"
	}
	return &app.StopOutcome{SessionID: ref, Outcome: out}, nil
}

func (f *fakeService) SetRoutingMode(mode string) error {
	f.routingSet = mode
	return f.routingErr
}

func (f *fakeService) Connect(_ context.Context, ref string, mode int, routing string) (Conn, error) {
	if f.connErr != nil {
		return nil, f.connErr
	}
	f.connectedRef = ref
	if f.connOut == nil {
		f.connOut = newFakeConn(ref)
	}
	f.connOut.meta.Mode = mode
	f.routing = routing
	return f.connOut, nil
}

// fakeConn is a session driven by a channel of events.
type fakeConn struct {
	meta      ConnMeta
	events    chan ConnEvent
	stopped   bool
	statsUp   int64
	statsDown int64
	statsOK   bool
	// check is what Check answers, a session that cannot be asked unless a test
	// says otherwise; checks counts the questions.
	check  app.CheckResult
	checks int
}

func (c *fakeConn) Check(context.Context) app.CheckResult { c.checks++; return c.check }

func newFakeConn(server string) *fakeConn {
	return &fakeConn{meta: ConnMeta{Server: server, Core: "sing-box", ID: "sess-" + server, Endpoints: []string{"socks5://127.0.0.1:1080"}}, events: make(chan ConnEvent, 16)}
}

func (c *fakeConn) Meta() ConnMeta { return c.meta }

func (c *fakeConn) Stats() (int64, int64, bool) { return c.statsUp, c.statsDown, c.statsOK }

func (c *fakeConn) Next() (ConnEvent, bool) {
	ev, ok := <-c.events
	return ev, ok
}

func (c *fakeConn) Stop() {
	if !c.stopped {
		c.stopped = true
		close(c.events)
	}
}

func (f *fakeService) RemoveServers(refs []string) (app.RemoveResult, error) {
	if f.selErr != nil {
		return app.RemoveResult{}, f.selErr
	}
	f.removed = append(f.removed, refs...)
	return app.RemoveResult{Removed: refs}, nil
}

func (f *fakeService) SelectServer(ref string) (*domain.Server, error) {
	if f.selErr != nil {
		return nil, f.selErr
	}
	f.selected = ref
	return &domain.Server{ID: ref}, nil
}

func (f *fakeService) PingEach(_ context.Context, refs []string, result func(app.PingResult), sent func()) error {
	f.calls = append(f.calls, refs)
	for _, id := range refs {
		if r, ok := f.results[id]; ok {
			result(r)
		}
	}
	sent()
	return f.pingErr
}

func pingModel(svc Service) tea.Model {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	return tea.Model(New(i18n.Default, prof).WithSize(70, 20).WithService(svc).WithServers([]app.ServerSummary{
		{ID: "1", Name: "up", Protocol: "vless"},
		{ID: "2", Name: "slow", Protocol: "vless"},
		{ID: "3", Name: "down", Protocol: "vless"},
	}))
}

func runCmd(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	return cmd()
}

func TestPingFocusedShowsProgressThenResult(t *testing.T) {
	svc := &fakeService{results: map[string]app.PingResult{"1": {ID: "1", OK: true, LatencyMs: 42}}}
	m := pingModel(svc)
	next, cmd := m.Update(keyPress("p"))
	if cmd == nil {
		t.Fatal("p issued no command")
	}
	// Before the result, the focused row shows a pending marker.
	if !strings.Contains(next.(Model).render(), "...") {
		t.Errorf("no pending marker:\n%s", next.(Model).render())
	}
	// Run the command and feed its result back.
	msg := runCmd(cmd)
	next, _ = next.Update(msg)
	if !strings.Contains(next.(Model).render(), "42 ms") {
		t.Errorf("latency not shown:\n%s", next.(Model).render())
	}
	if len(svc.calls) != 1 || svc.calls[0][0] != "1" {
		t.Errorf("pinged the wrong server: %v", svc.calls)
	}
}

func TestPingAllRespectsFilter(t *testing.T) {
	svc := &fakeService{results: map[string]app.PingResult{
		"1": {ID: "1", OK: true, LatencyMs: 10},
		"2": {ID: "2", OK: false, Error: "timeout"},
	}}
	m := pingModel(svc)
	// Filter to the two whose names contain "o" -> "down" only? names: up, slow, down.
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "o")
	m, _ = m.Update(keyPress("enter"))
	shown := m.(Model).visibleServers()
	// "slow" and "down" contain "o".
	if len(shown) != 2 {
		t.Fatalf("filter matched %d, want 2", len(shown))
	}
	_, cmd := m.Update(keyPress("P"))
	msg := runCmd(cmd)
	if len(svc.calls) != 1 || len(svc.calls[0]) != 2 {
		t.Errorf("P pinged %v, want the two filtered", svc.calls)
	}
	m, _ = m.Update(msg)
	_ = m
}

func TestPingNilServiceAndWrongScreen(t *testing.T) {
	// No service: p is a safe no-op.
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true}).WithSize(70, 20).
		WithServers([]app.ServerSummary{{ID: "1", Name: "x"}}))
	if _, cmd := m.Update(keyPress("p")); cmd != nil {
		t.Error("p with no service issued a command")
	}
	// On a non-servers screen, p and P do nothing.
	svc := &fakeService{}
	m = pingModel(svc)
	m, _ = m.Update(keyPress("2"))
	if _, cmd := m.Update(keyPress("p")); cmd != nil {
		t.Error("p on routes issued a command")
	}
	if _, cmd := m.Update(keyPress("P")); cmd != nil {
		t.Error("P on routes issued a command")
	}
}

func TestPingEmptyAndOutOfRange(t *testing.T) {
	svc := &fakeService{}
	// Empty visible list (filter matches nothing): p is a no-op.
	m := pingModel(svc)
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "zzz")
	m, _ = m.Update(keyPress("enter"))
	if _, cmd := m.Update(keyPress("p")); cmd != nil {
		t.Error("p on an empty filtered list issued a command")
	}
	// P over an empty list issues nothing (no refs).
	if _, cmd := m.Update(keyPress("P")); cmd != nil {
		t.Error("P over an empty list issued a command")
	}
}

func TestLatencyCell(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII})
	m.latency["ok"] = app.PingResult{OK: true, LatencyMs: 7}
	m.latency["to"] = app.PingResult{Error: "timeout"}
	m.latency["dn"] = app.PingResult{Error: "unreachable"}
	m.latency["ne"] = app.PingResult{Error: "no endpoint"}
	m.pinging["pg"] = true
	m.latency["fast"] = app.PingResult{OK: true}
	m.latency["slow"] = app.PingResult{OK: true, LatencyMs: 300}
	m.latency["bad"] = app.PingResult{OK: true, LatencyMs: 1000}
	cases := map[string]struct {
		text string
		tone tone
	}{
		"ok": {"7 ms", toneText}, "fast": {"<1 ms", toneText}, "slow": {"300 ms", toneWarn}, "bad": {"1000 ms", toneBad},
		"to": {"timeout", toneBad}, "dn": {"down", toneBad}, "ne": {"no addr", toneBad}, "pg": {"...", toneBusy},
		"never": {dash, toneDim},
	}
	for id, want := range cases {
		if got, tone := m.latencyCell(app.ServerSummary{ID: id}); got != want.text || tone != want.tone {
			t.Errorf("latencyCell(%q) = %q, %d, want %+v", id, got, tone, want)
		}
	}
	// A check opens a TCP connection, which says nothing about a UDP server.
	if got, _ := m.latencyCell(app.ServerSummary{ID: "dn", Protocol: "hysteria2", UDP: true}); got != "udp" {
		t.Errorf("a UDP server reads %q", got)
	}
}
