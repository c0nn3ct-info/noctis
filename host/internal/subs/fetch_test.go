package subs

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"noctis/internal/domain"
)

const (
	linkNL = "vless://d342d11e-d424-4583-b36e-524ab1f0afa4@nl.example:443?type=ws&security=tls&sni=nl.example#Amsterdam"
	linkDE = "trojan://hunter2@de.example:443?sni=de.example#Frankfurt"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// serve runs a panel that answers with the given handler.
func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchReadsServersAndHeaders(t *testing.T) {
	var got http.Header
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=1700000000")
		w.Header().Set("Profile-Title", "base64:"+b64("My Panel"))
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(linkNL + "\n" + linkDE + "\n"))
	})
	res, err := NewClient().Fetch(context.Background(), srv.URL+"/sub", Headers{HWID: "abc-123"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(res.Payload.Servers) != 2 || res.Payload.Format != "uri-list" {
		t.Errorf("payload = %+v", res.Payload)
	}
	if res.Usage == nil || res.Usage.Total != 3 || res.Usage.Expire != 1700000000 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.ProfileTitle != "My Panel" || res.Routing != nil || res.RoutingDefaultEnabled != nil {
		t.Errorf("title %q routing %v", res.ProfileTitle, res.Routing)
	}
	// The identity the panel keys its device limit on, and the Happ-shaped UA
	// it gates the routing header on.
	if got.Get("X-Hwid") != "abc-123" || !strings.HasPrefix(got.Get("User-Agent"), "Happ/4.9.0/") || got.Get("X-Device-Os") == "" {
		t.Errorf("request headers = %v", got)
	}
}

func TestFetchHappRoutingHeaderWins(t *testing.T) {
	happ := "happ://routing/onadd/" + b64(`{"Name":"Panel","GlobalProxy":"false","ProxySites":["geosite:youtube"]}`)
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Routing", happ)
		w.Header().Set("Routing-Enable", "true")
		// The body carries a rule set of its own, which the header overrides.
		_, _ = w.Write([]byte(`{"outbounds":[{"type":"trojan","tag":"de","server":"de.example","server_port":443,"password":"pw"}],
		  "route":{"rules":[{"outbound":"direct","domain":["body.example"]}]}}`))
	})
	res, err := NewClient().Fetch(context.Background(), srv.URL, Headers{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Routing == nil || len(res.Routing.ProxyGeosite) != 1 || res.Routing.ProxyGeosite[0] != "youtube" || len(res.Routing.DirectDomains) != 0 {
		t.Errorf("routing = %+v", res.Routing)
	}
	if res.RoutingDefaultEnabled == nil || !*res.RoutingDefaultEnabled {
		t.Error("routing-enable: true was lost")
	}
	// Without the header, the body's rules are the routing.
	plain := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"outbounds":[{"type":"trojan","tag":"de","server":"de.example","server_port":443,"password":"pw"}],
		  "route":{"rules":[{"outbound":"direct","domain":["body.example"]}]}}`))
	})
	res, err = NewClient().Fetch(context.Background(), plain.URL, Headers{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Routing == nil || len(res.Routing.DirectDomains) != 1 {
		t.Errorf("body routing = %+v", res.Routing)
	}
}

func TestFetchHTTPErrors(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/429":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
		case "/503-date":
			w.Header().Set("Retry-After", now().Add(90*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(503)
		case "/bad-retry":
			w.Header().Set("Retry-After", "soon")
			w.WriteHeader(503)
		default:
			w.WriteHeader(403)
		}
	})
	c := NewClient()
	var he *HTTPError
	_, err := c.Fetch(context.Background(), srv.URL+"/forbidden", Headers{})
	if !errors.As(err, &he) || he.Status != 403 || he.RetryAfter != 0 || he.Error() != "HTTP 403" {
		t.Errorf("err = %v", err)
	}
	_, err = c.Fetch(context.Background(), srv.URL+"/429", Headers{})
	if !errors.As(err, &he) || he.RetryAfter != 2*time.Minute || !strings.Contains(he.Error(), "retry after") {
		t.Errorf("err = %v", err)
	}
	_, err = c.Fetch(context.Background(), srv.URL+"/503-date", Headers{})
	if !errors.As(err, &he) || he.RetryAfter < 80*time.Second || he.RetryAfter > 100*time.Second {
		t.Errorf("date retry-after = %v", err)
	}
	_, err = c.Fetch(context.Background(), srv.URL+"/bad-retry", Headers{})
	if !errors.As(err, &he) || he.RetryAfter != 0 {
		t.Errorf("unparseable retry-after = %v", err)
	}
	// A date in the past is no suggestion at all.
	h := http.Header{}
	h.Set("Retry-After", time.Unix(0, 0).UTC().Format(http.TimeFormat))
	if retryAfter(h, time.Now()) != 0 {
		t.Error("a past date should be zero")
	}
}

func TestFetchNoServers(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/limit":
			_, _ = w.Write([]byte("trojan://x@0.0.0.0:1#Limit of devices reached"))
		case "/limit-header":
			w.Header().Set("X-Hwid-Max-Devices-Reached", "true")
			_, _ = w.Write([]byte("nothing here"))
		case "/not-supported":
			w.Header().Set("X-Hwid-Not-Supported", "true")
			_, _ = w.Write([]byte(""))
		case "/app":
			_, _ = w.Write([]byte("trojan://x@0.0.0.0:1#App not supported"))
		case "/placeholder":
			_, _ = w.Write([]byte("trojan://x@0.0.0.0:1#Renew your plan"))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		}
	})
	c := NewClient()
	cases := map[string]string{
		"/limit": "device_limit", "/limit-header": "device_limit", "/not-supported": "hwid_not_supported",
		"/app": "no_servers", "/placeholder": "placeholder", "/html": "unrecognised",
	}
	for path, code := range cases {
		_, err := c.Fetch(context.Background(), srv.URL+path, Headers{HWID: "dev-1"})
		var nse *NoServersError
		if !errors.As(err, &nse) || nse.Code != code {
			t.Errorf("%s: err = %v, want code %s", path, err, code)
			continue
		}
		if nse.Error() == "" {
			t.Errorf("%s: empty message", path)
		}
	}
	_, err := c.Fetch(context.Background(), srv.URL+"/placeholder", Headers{})
	if !strings.Contains(err.Error(), "Renew your plan") {
		t.Errorf("placeholder message should name the entry: %v", err)
	}
	_, err = c.Fetch(context.Background(), srv.URL+"/html", Headers{})
	if !strings.Contains(err.Error(), "HTML/XML page") || !strings.Contains(err.Error(), "text/html") {
		t.Errorf("unrecognised message should describe the body: %v", err)
	}
	_, err = c.Fetch(context.Background(), srv.URL+"/limit", Headers{HWID: "dev-1"})
	if !strings.Contains(err.Error(), "dev-1") {
		t.Errorf("device limit should name the id: %v", err)
	}
}

func TestFetchRejectsBadURLs(t *testing.T) {
	c := NewClient()
	for _, u := range []string{"", "ftp://x", "example.com/sub", "http://", "://x"} {
		if _, err := c.Fetch(context.Background(), u, Headers{}); !errors.Is(err, ErrScheme) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
}

func TestFetchBodyLimit(t *testing.T) {
	old := MaxBody
	MaxBody = 64
	t.Cleanup(func() { MaxBody = old })
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
	})
	if _, err := NewClient().Fetch(context.Background(), srv.URL, Headers{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v", err)
	}
}

func TestFetchRedirects(t *testing.T) {
	var other *httptest.Server
	var otherSaw http.Header
	other = serve(t, func(w http.ResponseWriter, r *http.Request) {
		otherSaw = r.Header.Clone()
		_, _ = w.Write([]byte(linkDE))
	})
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/ftp":
			http.Redirect(w, r, "ftp://example.com/x", http.StatusFound)
		case "/away":
			http.Redirect(w, r, other.URL+"/sub", http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/final", http.StatusFound)
		default:
			_, _ = w.Write([]byte(linkNL))
		}
	})
	c := NewClient()
	if _, err := c.Fetch(context.Background(), srv.URL+"/loop", Headers{}); err == nil || !strings.Contains(err.Error(), ErrRedirects.Error()) {
		t.Errorf("loop: err = %v", err)
	}
	if _, err := c.Fetch(context.Background(), srv.URL+"/ftp", Headers{}); err == nil || !strings.Contains(err.Error(), "ftp:// refused") {
		t.Errorf("ftp: err = %v", err)
	}
	// A hop to another host drops the identity headers; the same host keeps
	// them.
	res, err := c.Fetch(context.Background(), srv.URL+"/away", Headers{HWID: "secret-id"})
	if err != nil || len(res.Payload.Servers) != 1 {
		t.Fatalf("away: %v %v", err, res)
	}
	if otherSaw.Get("X-Hwid") != "" || otherSaw.Get("X-Device-Os") != "" {
		t.Errorf("identity followed the redirect to another host: %v", otherSaw)
	}
	if !strings.HasSuffix(res.FinalURL, "/sub") {
		t.Errorf("final url = %q", res.FinalURL)
	}
	if res, err := c.Fetch(context.Background(), srv.URL+"/same", Headers{}); err != nil || !strings.HasSuffix(res.FinalURL, "/final") {
		t.Errorf("same host: %v %v", err, res)
	}
}

func TestFetchTimeoutAndCancel(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := NewClient().Fetch(ctx, srv.URL, Headers{}); err == nil {
		t.Error("want a deadline error")
	}
	// Without a deadline on the context, the client applies its own.
	old := Timeout
	Timeout = 50 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	if _, err := NewClient().Fetch(context.Background(), srv.URL, Headers{}); err == nil {
		t.Error("want the client's own timeout")
	}
}

// A body that dies mid-read is a read error, not a truncated list.
func TestFetchReadFailure(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("short"))
	})
	if _, err := NewClient().Fetch(context.Background(), srv.URL, Headers{}); err == nil || !strings.Contains(err.Error(), "read body") {
		t.Errorf("err = %v", err)
	}
}

func TestRequestHeaders(t *testing.T) {
	h := RequestHeaders(Headers{HWID: strings.Repeat("a", 40)})
	if len(h.Get("X-Hwid")) != 36 {
		t.Errorf("hwid not capped: %q", h.Get("X-Hwid"))
	}
	if RequestHeaders(Headers{}).Get("X-Hwid") != "unknown" {
		t.Error("empty hwid should read as unknown")
	}
	if !strings.HasSuffix(UserAgent("a b/c"), "/abc") || !strings.HasSuffix(UserAgent("!!!"), "/unknown") {
		t.Errorf("ua = %q / %q", UserAgent("a b/c"), UserAgent("!!!"))
	}
	old := goos
	t.Cleanup(func() { goos = old })
	for g, want := range map[string][2]string{"darwin": {"macos", "macOS"}, "windows": {"windows", "Windows"}, "linux": {"linux", "Linux"}} {
		goos = g
		os, _ := deviceOS()
		if platform() != want[0] || os != want[1] {
			t.Errorf("%s: platform %q os %q", g, platform(), os)
		}
	}
}

func TestRequestConstructionFailure(t *testing.T) {
	old := newRequest
	newRequest = func(context.Context, string, string, io.Reader) (*http.Request, error) {
		return nil, errors.New("seam")
	}
	t.Cleanup(func() { newRequest = old })
	if _, err := NewClient().Fetch(context.Background(), "https://example.com/sub", Headers{}); err == nil || err.Error() != "seam" {
		t.Errorf("err = %v", err)
	}
}

func TestReadDirect(t *testing.T) {
	res, err := Read(&Response{Status: 200, Header: http.Header{}, Body: linkNL}, "id")
	if err != nil || len(res.Payload.Servers) != 1 || res.Payload.Servers[0].Protocol != domain.VLESS {
		t.Errorf("got %v %v", res, err)
	}
}

// A subscription's address is its password, and net/http puts it in every error.
func TestTransportErrorsDoNotCarryTheAddress(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	addr := gone.URL + "/sub/s3cret-token?key=abc"
	gone.Close()
	_, err := NewClient().Fetch(context.Background(), addr, Headers{})
	if err == nil {
		t.Fatal("fetched from a closed server")
	}
	if strings.Contains(err.Error(), "s3cret-token") || strings.Contains(err.Error(), "key=abc") {
		t.Errorf("the address is in the error: %v", err)
	}
	if err.Error() == "" {
		t.Error("nothing is left to say what went wrong")
	}
}
