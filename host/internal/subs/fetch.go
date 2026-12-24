// Package subs fetches subscription URLs and turns the answer into servers.
//
// It is the network edge of the library: everything here is one HTTP GET, its
// limits, and the reading of the headers a panel sends beside the body. What to
// do with the result — reconciliation, the store, the routing profile — lives
// in internal/app, where the CLI and the TUI share it.
package subs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"noctis/internal/domain"
)

// Limits. Vars so the tests can lower them.
var (
	// MaxBody caps the decompressed body. A subscription is a list of a few
	// hundred lines; ten megabytes is already absurd.
	MaxBody int64 = 10 << 20
	// MaxRedirects bounds a redirect chain.
	MaxRedirects = 5
	// Timeout is the whole request's deadline when the caller's context has
	// none.
	Timeout = 30 * time.Second
)

// Errors a caller tells apart. The codes are stable; the messages are not.
var (
	ErrScheme    = errors.New("subscription URL must start with http:// or https://")
	ErrTooLarge  = errors.New("response is larger than the limit")
	ErrRedirects = errors.New("too many redirects")
)

// HTTPError is a non-2xx answer. A 403 from the panel is an answer, not a
// transport failure, and it is reported as what it is.
type HTTPError struct {
	Status int
	// RetryAfter is the panel's own suggestion on a 429 or 503, or zero.
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("HTTP %d (retry after %s)", e.Status, e.RetryAfter)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// Response is what came back: status, headers and the body as text.
type Response struct {
	Status   int
	Header   http.Header
	Body     string
	FinalURL string
}

// Client is one way of reaching panels.
type Client struct {
	http *http.Client
}

// Headers are the identity the request carries. HWID is what the panel keys
// its device limit on; the rest is the metadata a Happ-class client sends,
// truthful about the platform.
type Headers struct {
	HWID string
}

// NewClient builds a client that uses the machine's own network. TLS
// verification is on and stays on; the OS proxy is never inherited, because it
// may point back at a listener of ours.
func NewClient() *Client { return newClient(nil) }

// NewClientVia builds a client that goes through the SOCKS5 listener of a
// running core. The panel's name is looked up on the far side: the lookup is
// often what is blocked on this one.
func NewClientVia(socks string) *Client {
	return newClient(http.ProxyURL(&url.URL{Scheme: "socks5", Host: socks}))
}

func newClient(proxy func(*http.Request) (*url.URL, error)) *Client {
	transport := &http.Transport{
		Proxy:               proxy,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	return &Client{http: &http.Client{
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}}
}

// sensitiveHeaders must not follow a redirect to another host: a panel that
// bounces to a third party must not hand it the device identity.
var sensitiveHeaders = []string{"X-Hwid", "X-Device-Os", "X-Device-Model", "X-App-Version", "X-Device-Locale", "Authorization", "Cookie"}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return ErrRedirects
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to %s:// refused", req.URL.Scheme)
	}
	if req.URL.Host != via[0].URL.Host {
		for _, h := range sensitiveHeaders {
			req.Header.Del(h)
		}
	}
	return nil
}

// UserAgent is the Happ-shaped UA. Remnawave gates the `routing` response
// header on a Happ-shaped User-Agent: a generic one gets the server list but no
// routing. The device identity does not travel here — the panel reads it from
// x-hwid alone — so the trailing segment is shape, not substance.
func UserAgent(hwid string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, hwid)
	if safe == "" {
		safe = "unknown"
	}
	return "Happ/4.9.0/" + platform() + "/" + safe
}

// goos is the platform the headers describe. A var so a test can describe
// the other two.
var goos = runtime.GOOS

// platform names the OS truthfully; the panel shows it in its device list.
func platform() string {
	switch goos {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	default:
		return goos
	}
}

func deviceOS() (os, model string) {
	switch goos {
	case "darwin":
		return "macOS", "Mac"
	case "windows":
		return "Windows", "PC"
	default:
		return "Linux", "PC"
	}
}

// RequestHeaders is what a request carries. Only x-hwid is functionally
// required; it is capped at 36 characters by Remnawave.
func RequestHeaders(h Headers) http.Header {
	hwid := h.HWID
	if hwid == "" {
		hwid = "unknown"
	}
	if len(hwid) > 36 {
		hwid = hwid[:36]
	}
	os, model := deviceOS()
	out := http.Header{}
	out.Set("User-Agent", UserAgent(hwid))
	out.Set("Accept", "*/*")
	out.Set("X-Hwid", hwid)
	out.Set("X-Device-Os", os)
	out.Set("X-Device-Model", model)
	out.Set("X-App-Version", "4.9.0")
	out.Set("X-Device-Locale", "en")
	return out
}

// withoutURL is a transport error without the request it wraps. net/http opens
// every message with the full address, and a subscription's address is its
// password: the message is stored, listed by `subs ls` and drawn on a screen.
func withoutURL(err error) error {
	var ue *url.Error
	for errors.As(err, &ue) {
		err = ue.Err
	}
	return err
}

// Get performs the request and reads the body within the limits.
func (c *Client) Get(ctx context.Context, rawURL string, h Headers) (*Response, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, ErrScheme
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, Timeout)
		defer cancel()
	}
	req, err := newRequest(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header = RequestHeaders(h)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, withoutURL(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if int64(len(body)) > MaxBody {
		return nil, ErrTooLarge
	}
	return &Response{
		Status:   resp.StatusCode,
		Header:   resp.Header,
		Body:     string(body),
		FinalURL: resp.Request.URL.String(),
	}, nil
}

// retryAfter reads a Retry-After header: seconds, or an HTTP date.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// Seams. now is the clock for the Retry-After date reading; newRequest exists
// because an already-parsed http(s) URL never fails to become a request, and
// the branch has to be reachable from a test all the same.
var (
	now        = time.Now
	newRequest = http.NewRequestWithContext
)

// --- the result ---------------------------------------------------------------

// Result is a fetched subscription, read but not yet stored.
type Result struct {
	Payload      *domain.Payload
	Usage        *domain.Usage
	ProfileTitle string
	// Routing is the rule set to attach: the Happ header's when present,
	// else whatever the body carried. RoutingDefaultEnabled is the panel's
	// wish for a first import, and is only set when a header said so.
	Routing               *domain.Routing
	RoutingDefaultEnabled *bool
	FinalURL              string
}

// NoServersError is a successful fetch that yielded no server, with the
// reason a user can act on.
type NoServersError struct {
	// Code is stable: device_limit | hwid_not_supported | no_servers |
	// placeholder | unrecognised.
	Code string
	// Placeholder is the panel's own text for a placeholder entry.
	Placeholder string
	// Shape describes an unrecognised body.
	Shape string
	HWID  string
}

func (e *NoServersError) Error() string {
	switch e.Code {
	case "device_limit":
		return fmt.Sprintf("the panel says this device's limit is reached; free a slot in the panel and refresh (device id %s)", e.HWID)
	case "hwid_not_supported":
		return fmt.Sprintf("the panel rejected the device (x-hwid-not-supported) although a device id was sent; please report this (device id %s)", e.HWID)
	case "no_servers":
		return `the panel returned no active server ("App not supported"); the panel admin has to provision an inbound for this account`
	case "placeholder":
		return fmt.Sprintf("the panel returned a placeholder (%q) and no real server", e.Placeholder)
	default:
		return fmt.Sprintf("no proxy entries: the response was %s (tried %s)", e.Shape, domain.SupportedFormats)
	}
}

// Fetch gets a subscription URL and reads it. HTTP error statuses come back as
// HTTPError; a body with no servers as NoServersError.
func (c *Client) Fetch(ctx context.Context, rawURL string, h Headers) (*Result, error) {
	resp, err := c.Get(ctx, rawURL, h)
	if err != nil {
		return nil, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return nil, &HTTPError{Status: resp.Status, RetryAfter: retryAfter(resp.Header, now())}
	}
	return Read(resp, h.HWID)
}

// Read interprets a successful response. Separate from Fetch so a body saved
// to a file, or a test, goes through the same reading.
func Read(resp *Response, hwid string) (*Result, error) {
	payload := domain.ParsePayload(resp.Body)

	// Authoritative HWID-limit signals (Remnawave ≥ 2.7.5). More reliable
	// than the placeholder's name, which panels localise and rename.
	maxReached := resp.Header.Get("x-hwid-max-devices-reached") == "true"
	notSupported := resp.Header.Get("x-hwid-not-supported") == "true"

	if len(payload.Servers) == 0 {
		hint := domain.SentinelUnknown
		for _, s := range payload.Sentinels {
			if h := domain.HintForSentinel(s.Name); h != domain.SentinelUnknown {
				hint = h
				break
			}
		}
		switch {
		case hint == domain.SentinelHWID || maxReached:
			return nil, &NoServersError{Code: "device_limit", HWID: hwid}
		case notSupported:
			return nil, &NoServersError{Code: "hwid_not_supported", HWID: hwid}
		case hint == domain.SentinelNoServers:
			return nil, &NoServersError{Code: "no_servers"}
		case len(payload.Sentinels) > 0:
			return nil, &NoServersError{Code: "placeholder", Placeholder: payload.Sentinels[0].Name}
		}
		return nil, &NoServersError{Code: "unrecognised", Shape: domain.DescribePayload(resp.Body, resp.Header.Get("Content-Type"))}
	}

	out := &Result{
		Payload:      payload,
		Usage:        domain.ParseUserInfo(resp.Header.Get("subscription-userinfo")),
		ProfileTitle: domain.ParseProfileTitle(resp.Header.Get("profile-title")),
		Routing:      payload.Routing,
		FinalURL:     resp.FinalURL,
	}
	// Happ-style: the rules live in headers beside a plain URI list. Header
	// rules win over body-derived ones; the panel ships them as the routing
	// for this profile.
	if happ := domain.ParseHappRoutingHeader(resp.Header.Get("routing"), resp.Header.Get("routing-enable")); happ != nil {
		out.Routing = happ.Routing
		enabled := happ.DefaultEnabled
		out.RoutingDefaultEnabled = &enabled
	}
	return out, nil
}
