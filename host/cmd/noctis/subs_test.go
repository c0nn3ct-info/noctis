package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"noctis/internal/i18n"
)

// panel is a subscription server the CLI talks to over loopback: the real
// fetch client, the real headers, a body the test picks.
type panel struct {
	srv  *httptest.Server
	body atomic.Value // string
	hdr  http.Header
	hits atomic.Int32
}

func newPanel(t *testing.T, body string) *panel {
	t.Helper()
	p := &panel{hdr: http.Header{}}
	p.body.Store(body)
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)
		for k, v := range p.hdr {
			w.Header()[k] = v
		}
		if r.URL.Path == "/403" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(p.body.Load().(string)))
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *panel) url(path string) string { return p.srv.URL + path }

func TestSubsAddAndList(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n"+trojanLink+"\n")
	p.hdr.Set("Profile-Title", "Happ RU")
	out, errw, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub"))
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	if !strings.Contains(out, "Work: +2 ~0 -0 · 2 servers") || !strings.Contains(out, "+ NL-1") || !strings.Contains(out, "+ Frankfurt") {
		t.Errorf("out = %q", out)
	}
	out, _, code = exec(t, "subs", "ls")
	if code != exitOK || !strings.Contains(out, "Work") || !strings.Contains(out, "2 servers") || !strings.Contains(out, "updated just now") {
		t.Errorf("ls: exit %d, out %q", code, out)
	}
	// The server list is grouped under the subscription, manual ones last.
	exec(t, "add", ssLink)
	out, _, _ = exec(t, "ls")
	sub, manual := strings.Index(out, "Subscription «Work» · 2 servers"), strings.Index(out, "Manual · 1 servers")
	if sub < 0 || manual < 0 || sub > manual {
		t.Errorf("grouping:\n%s", out)
	}
	if !strings.Contains(out[sub:manual], "NL-1") || !strings.Contains(out[manual:], "NYC") {
		t.Errorf("rows under the wrong heading:\n%s", out)
	}
	// JSON carries the membership and none of the credentials.
	out, _, _ = exec(t, "ls", "--json")
	if !strings.Contains(out, `"subscription": "Work"`) || strings.Contains(out, "hunter2") {
		t.Errorf("ls --json:\n%s", out)
	}
	out, _, code = exec(t, "subs", "ls", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var list []struct {
		ID, Name, URL, ProfileTitle string
		Servers                     int
		IntervalMs                  int64
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].Servers != 2 || list[0].IntervalMs != 86400000 || list[0].ProfileTitle != "Happ RU" {
		t.Errorf("got %+v (%v)", list, err)
	}
}

func TestSubsAddOptionsAndErrors(t *testing.T) {
	sandbox(t)
	p := newPanel(t, trojanLink)
	out, _, code := exec(t, "subs", "add", "--json", "--interval", "0", p.url("/sub"))
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Subscription string
		Added        int
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Added != 1 || !strings.HasPrefix(got.Subscription, "127.0.0.1") {
		t.Errorf("got %+v (%v)", got, err)
	}
	out, _, _ = exec(t, "subs", "ls", "--json")
	if !strings.Contains(out, `"intervalMs": 0`) {
		t.Errorf("interval 0 not stored:\n%s", out)
	}
	// Same URL again is refused; a panel that says 403 stores nothing.
	if _, errw, code := exec(t, "subs", "add", p.url("/sub")); code != exitError || !strings.Contains(errw, "already exists") {
		t.Errorf("duplicate: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "subs", "add", p.url("/403")); code != exitError || !strings.Contains(errw, "HTTP 403") {
		t.Errorf("403: exit %d, stderr %q", code, errw)
	}
	if _, errw, code := exec(t, "subs", "add", "ftp://x/sub"); code != exitError || !strings.Contains(errw, "http://") {
		t.Errorf("scheme: exit %d, stderr %q", code, errw)
	}
	// A body with nothing in it names the shape.
	empty := newPanel(t, "<html>login</html>")
	if _, errw, code := exec(t, "subs", "add", empty.url("/")); code != exitError || !strings.Contains(errw, "HTML/XML page") {
		t.Errorf("empty: exit %d, stderr %q", code, errw)
	}
}

func TestSubsUsage(t *testing.T) {
	sandbox(t)
	for _, args := range [][]string{
		{"subs"}, {"subs", "nope"}, {"subs", "add"}, {"subs", "add", "a", "b"}, {"subs", "rm"},
		{"subs", "ls", "extra"}, {"subs", "ls", "--nope"}, {"subs", "add", "--nope", "x"}, {"subs", "--nope"},
		{"subs", "refresh", "--nope"}, {"subs", "rm", "--nope"},
	} {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	_, errw, _ := exec(t, "subs", "nope")
	if !strings.Contains(errw, "unknown subs command nope") {
		t.Errorf("stderr = %q", errw)
	}
	// The global flag works on either side of the verb.
	out, _, code := exec(t, "subs", "--json", "ls")
	if code != exitOK || strings.TrimSpace(out) != "[]" {
		t.Errorf("exit %d, out %q", code, out)
	}
	out, _, code = exec(t, "subs", "ls")
	if code != exitOK || !strings.Contains(out, "noctis subs add") {
		t.Errorf("empty list: %q", out)
	}
}

func TestSubsRefresh(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n"+trojanLink)
	if _, errw, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatalf("add: %s", errw)
	}
	exec(t, "use", "Frankfurt")
	// Frankfurt leaves (kept: it is the pick), NYC arrives, NL-1 is renamed.
	p.body.Store(strings.Replace(vlessLink, "#NL-1", "#NL-1b", 1) + "\n" + ssLink + "\ntrojan://x@0.0.0.0:1#Limit%20of%20devices%20reached\nvless://bad")
	out, errw, code := exec(t, "subs", "refresh", "Work")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	for _, want := range []string{"Work: +1 ~1 -0 · 2 servers", "+ NYC", "~ NL-1b", "= kept as a manual server: Frankfurt", "1 placeholder entry ignored", "skipped: entry 4:"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "vless://bad") {
		t.Errorf("a failing link was echoed:\n%s", out)
	}
	// No argument: everything, and a second refresh reports no changes.
	out, _, code = exec(t, "subs", "refresh")
	if code != exitOK || !strings.Contains(out, "Work: no changes · 2 servers") {
		t.Errorf("refresh all: exit %d, out %q", code, out)
	}
	out, _, code = exec(t, "subs", "refresh", "--json", "Work")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var results []struct{ Subscription string }
	if err := json.Unmarshal([]byte(out), &results); err != nil || len(results) != 1 {
		t.Errorf("got %q (%v)", out, err)
	}
	out, _, code = exec(t, "subs", "refresh", "--json")
	if code != exitOK || !strings.Contains(out, `"result"`) {
		t.Errorf("refresh all --json: %q", out)
	}
}

// A server that leaves the list and was not the pick is removed and named; a
// panel that ships routing gets its profile named too.
func TestSubsRefreshRemovesAndSyncsRouting(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n"+trojanLink)
	if _, _, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatal("add failed")
	}
	p.body.Store(vlessLink)
	p.hdr.Set("Routing", "happ://routing/onadd/"+b64Test(`{"GlobalProxy":"true","ProxySites":["geosite:youtube"]}`))
	out, _, code := exec(t, "subs", "refresh", "Work")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"Work: +0 ~0 -1 · 1 servers", "- Frankfurt", "routing profile updated: Work"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, _ = exec(t, "subs", "rm", "Work")
	if !strings.Contains(out, "1 routing profiles") {
		t.Errorf("rm did not count the profile: %q", out)
	}
}

func b64Test(s string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	data := []byte(s)
	for i := 0; i < len(data); i += 3 {
		var chunk [3]byte
		n := copy(chunk[:], data[i:])
		v := uint(chunk[0])<<16 | uint(chunk[1])<<8 | uint(chunk[2])
		out.WriteByte(alphabet[v>>18&63])
		out.WriteByte(alphabet[v>>12&63])
		if n > 1 {
			out.WriteByte(alphabet[v>>6&63])
		} else {
			out.WriteByte('=')
		}
		if n > 2 {
			out.WriteByte(alphabet[v&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

func TestSubsRefreshFailures(t *testing.T) {
	sandbox(t)
	p := newPanel(t, trojanLink)
	if _, _, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatal("add failed")
	}
	// Unknown reference: named on stderr, exit 1, and nothing on stdout.
	out, errw, code := exec(t, "subs", "refresh", "nope")
	if code != exitError || !strings.Contains(errw, "nope") || strings.TrimSpace(out) != "" {
		t.Errorf("exit %d, out %q, stderr %q", code, out, errw)
	}
	// One good, one bad reference: the good one still refreshes.
	out, errw, code = exec(t, "subs", "refresh", "Work", "nope")
	if code != exitError || !strings.Contains(out, "Work: no changes") || !strings.Contains(errw, "nope") {
		t.Errorf("exit %d, out %q, stderr %q", code, out, errw)
	}
	// The panel starts failing: refresh-all reports it and exits 1, the
	// list shows the failure, the servers stay.
	p.srv.Close()
	_, errw, code = exec(t, "subs", "refresh")
	if code != exitError || !strings.Contains(errw, "Work:") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	out, _, _ = exec(t, "subs", "ls")
	if !strings.Contains(out, "failed just now") {
		t.Errorf("ls after failure: %q", out)
	}
	out, _, _ = exec(t, "ls")
	if !strings.Contains(out, "Frankfurt") {
		t.Errorf("the servers were lost: %q", out)
	}
	// An empty library is not an error to refresh.
	sandbox(t)
	if out, _, code := exec(t, "subs", "refresh"); code != exitOK || !strings.Contains(out, "No subscriptions") {
		t.Errorf("empty: exit %d, out %q", code, out)
	}
}

func TestSubsRemove(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n"+trojanLink)
	if _, _, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatal("add failed")
	}
	exec(t, "add", ssLink)
	out, errw, code := exec(t, "subs", "rm", "Work")
	if code != exitOK || !strings.Contains(out, "removed Work (2 servers, 0 routing profiles)") {
		t.Errorf("exit %d, out %q, stderr %q", code, out, errw)
	}
	out, _, _ = exec(t, "ls")
	if strings.Contains(out, "NL-1") || !strings.Contains(out, "NYC") || strings.Contains(out, "Manual ·") {
		t.Errorf("after rm:\n%s", out)
	}
	if _, errw, code := exec(t, "subs", "rm", "Work"); code != exitError || !strings.Contains(errw, "no subscription is called") {
		t.Errorf("gone: exit %d, stderr %q", code, errw)
	}
	if _, _, code := exec(t, "subs", "add", "--name", "Again", p.url("/sub")); code != exitOK {
		t.Fatal("re-add failed")
	}
	out, _, code = exec(t, "subs", "rm", "--json", "Again")
	if code != exitOK || !strings.Contains(out, `"servers": 2`) {
		t.Errorf("rm --json: exit %d, out %q", code, out)
	}
}

// `add -` takes any subscription payload, not only a URI list.
func TestAddImportsAnyPayload(t *testing.T) {
	sandbox(t)
	old := stdin
	stdin = strings.NewReader(`{"outbounds":[{"type":"trojan","tag":"de","server":"de.example","server_port":443,"password":"pw"}]}`)
	t.Cleanup(func() { stdin = old })
	out, _, code := exec(t, "add", "-")
	if code != exitOK || !strings.Contains(out, "added de") {
		t.Errorf("exit %d, out %q", code, out)
	}
	// Links on the command line beside `-` are added too, in one command.
	stdin = strings.NewReader(ssLink)
	out, _, code = exec(t, "add", "-", vlessLink)
	if code != exitOK || !strings.Contains(out, "added NYC") || !strings.Contains(out, "added NL-1") {
		t.Errorf("exit %d, out %q", code, out)
	}
	// Junk on stdin is one failure that describes what it looked like.
	stdin = strings.NewReader("<html>nope</html>")
	_, errw, code := exec(t, "add", "-")
	if code != exitError || !strings.Contains(errw, "HTML/XML page") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
	// And a piped body past the limit is refused, not truncated.
	stdin = strings.NewReader(strings.Repeat("x", int(maxStdin)+1))
	if _, errw, code := exec(t, "add", "-"); code != exitError || !strings.Contains(errw, "larger than") {
		t.Errorf("exit %d, stderr %q", code, errw)
	}
}

func TestSubsWriteFailures(t *testing.T) {
	sandbox(t)
	p := newPanel(t, trojanLink)
	var errw strings.Builder
	if code := run([]string{"subs", "add", "--json", p.url("/sub")}, failWriter{}, &errw); code != exitError {
		t.Errorf("add: exit %d", code)
	}
	for _, args := range [][]string{{"subs", "ls", "--json"}, {"subs", "ls"}, {"subs", "refresh", "--json"}, {"subs", "refresh", "--json", "127.0.0.1"}, {"subs", "rm", "--json", "127.0.0.1"}} {
		if code := run(args, failWriter{}, &errw); code != exitError {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestSubsWithoutAHomeOrOnCorruptStore(t *testing.T) {
	sandbox(t)
	corruptStore(t)
	for _, args := range [][]string{{"subs", "add", "http://127.0.0.1:1/"}, {"subs", "ls"}, {"subs", "rm", "x"}, {"subs", "refresh"}, {"subs", "refresh", "x"}} {
		if _, errw, code := exec(t, args...); code != exitError || !strings.Contains(errw, "corrupt") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
	old := stdin
	stdin = strings.NewReader(trojanLink)
	t.Cleanup(func() { stdin = old })
	if _, errw, code := exec(t, "add", "-"); code != exitError || !strings.Contains(errw, "corrupt") {
		t.Errorf("add -: exit %d, stderr %q", code, errw)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	for _, args := range [][]string{{"subs", "add", "http://127.0.0.1:1/"}, {"subs", "ls"}, {"subs", "rm", "x"}, {"subs", "refresh"}} {
		if _, _, code := exec(t, args...); code != exitError {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

// Ctrl+C ends the fetch: a cancelled context is an error, and nothing is
// stored.
func TestSubsAddCancelled(t *testing.T) {
	sandbox(t)
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(blocked.Close)
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	t.Cleanup(func() { signalContext = old })
	if _, _, code := exec(t, "subs", "add", blocked.URL); code != exitError {
		t.Errorf("exit %d", code)
	}
	if out, _, _ := exec(t, "subs", "ls", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("stored anyway: %s", out)
	}
	// The real signal context is a live one.
	ctx, cancel := old()
	defer cancel()
	if ctx.Err() != nil {
		t.Error("the signal context starts cancelled")
	}
}

func TestAgeRendering(t *testing.T) {
	e := &env{cat: catalogForTest()}
	now := int64(1_000_000_000)
	at := func(secs int64) string {
		return age(e, timeAt(now), now-secs)
	}
	if age(e, timeAt(now), 0) != "never" || at(5) != "just now" || at(90) != "1m ago" || at(3*3600) != "3h ago" || at(3*86400) != "3d ago" {
		t.Errorf("%q %q %q %q %q", age(e, timeAt(now), 0), at(5), at(90), at(3*3600), at(3*86400))
	}
}

func timeAt(unix int64) time.Time { return time.Unix(unix, 0) }

func catalogForTest() *i18n.Catalog { return i18n.Default }

func TestSubsEdit(t *testing.T) {
	sandbox(t)
	p := newPanel(t, vlessLink+"\n")
	if _, errw, code := exec(t, "subs", "add", "--name", "Work", p.url("/sub")); code != exitOK {
		t.Fatalf("add: exit %d, stderr %q", code, errw)
	}
	// Rename and change the interval; the URL is left alone.
	out, errw, code := exec(t, "subs", "edit", "--name", "Home", "--interval", "30m", "Work")
	if code != exitOK {
		t.Fatalf("edit: exit %d, stderr %q", code, errw)
	}
	if !strings.Contains(out, "Home") {
		t.Errorf("edit out = %q", out)
	}
	out, _, _ = exec(t, "subs", "ls")
	if !strings.Contains(out, "Home") || strings.Contains(out, "Work") {
		t.Errorf("rename did not take: %q", out)
	}
	// A missing ref is a usage error, not a crash.
	if _, _, code := exec(t, "subs", "edit", "--name", "x"); code == exitOK {
		t.Error("edit with no ref should fail")
	}
	// JSON emits the summary.
	out, _, code = exec(t, "subs", "edit", "--json", "--name", "Casa", "Home")
	if code != exitOK {
		t.Fatalf("edit --json exit %d", code)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("edit --json not JSON: %v\n%s", err, out)
	}
	if got["name"] != "Casa" {
		t.Errorf("edit --json name = %v", got["name"])
	}
}
