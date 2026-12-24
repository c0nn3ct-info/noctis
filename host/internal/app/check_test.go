package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
)

// checkBench points a check at loopback pages: trace is what the first page
// answers, plain the second. The returned session's listener is a plain HTTP
// proxy that passes requests on and counts them.
func checkBench(t *testing.T, trace, plain http.HandlerFunc) (*Running, *atomic.Int32) {
	t.Helper()
	oldTrace, oldPlain, oldHedge, oldBudget := checkTraceURL, checkPlainURL, checkHedge, checkBudget
	t.Cleanup(func() {
		checkTraceURL, checkPlainURL, checkHedge, checkBudget = oldTrace, oldPlain, oldHedge, oldBudget
	})
	first, second := httptest.NewServer(trace), httptest.NewServer(plain)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	checkTraceURL, checkPlainURL = first.URL, second.URL
	checkHedge, checkBudget = 50*time.Millisecond, 2*time.Second
	seen := &atomic.Int32{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		_, _ = w.Write(buf[:n])
	}))
	t.Cleanup(proxy.Close)
	return &Running{Mode: domain.RoutingGlobal, Endpoints: endpointAt(t, proxy.URL)}, seen
}

func endpointAt(t *testing.T, raw string) []compile.Endpoint {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	return []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: u.Hostname(), Port: port}}
}

func says(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func hangs(w http.ResponseWriter, r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-time.After(3 * time.Second):
	}
}

func TestCheckSaysWhereTheTrafficComesFrom(t *testing.T) {
	r, seen := checkBench(t, says(200, "fl=1\nip=203.0.113.7\nloc=NL\n"), says(204, ""))
	got := r.Check(context.Background())
	if !got.Known || !got.OK || got.Address != "203.0.113.7" || got.Country != "NL" || got.LatencyMs < 1 || got.Err != "" {
		t.Errorf("check = %+v", got)
	}
	if seen.Load() != 1 {
		t.Errorf("%d requests went through the listener, want 1", seen.Load())
	}
	// An address with no country, and the Tor network, are no country's name.
	for _, loc := range []string{"XX", "T1"} {
		r, _ := checkBench(t, says(200, "ip=203.0.113.7\nloc="+loc+"\n"), says(204, ""))
		if got := r.Check(context.Background()); got.Country != "" || got.Address == "" {
			t.Errorf("%s: %+v", loc, got)
		}
	}
}

func TestCheckAsksASecondHost(t *testing.T) {
	// The first turns the exit away.
	r, _ := checkBench(t, says(403, ""), says(204, ""))
	if got := r.Check(context.Background()); !got.OK || got.Address != "" {
		t.Errorf("refused by the first: %+v", got)
	}
	// The first never answers.
	r, _ = checkBench(t, hangs, says(204, ""))
	start := time.Now()
	if got := r.Check(context.Background()); !got.OK {
		t.Errorf("silent first: %+v", got)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the second host was asked after %s", took)
	}
	// Both fail: the first reason stands.
	r, _ = checkBench(t, says(403, ""), says(500, ""))
	if got := r.Check(context.Background()); got.OK || !got.Known || got.Err != "HTTP 403" {
		t.Errorf("both failed: %+v", got)
	}
}

func TestCheckFails(t *testing.T) {
	r, _ := checkBench(t, hangs, hangs)
	checkBudget = 150 * time.Millisecond
	got := r.Check(context.Background())
	if got.OK || !got.Known || WhyChecked(got.Err, nil) != CheckTimeout {
		t.Errorf("no answer: %+v", got)
	}
	// No listener to ask through.
	if got := (&Running{Mode: domain.RoutingGlobal}).Check(context.Background()); got.OK || got.Err == "" {
		t.Errorf("no listener: %+v", got)
	}
	// A target that is no address.
	checkTraceURL, checkPlainURL = "http://bad host/", "http://bad host/"
	if got := r.Check(context.Background()); got.OK || got.Err == "" {
		t.Errorf("bad target: %+v", got)
	}
	// Nobody listens on the session's port.
	checkTraceURL = "http://192.0.2.1/"
	r.Endpoints[0].Port = closedPort(t)
	if got := r.Check(context.Background()); got.OK || WhyChecked(got.Err, nil) != CheckRefused {
		t.Errorf("dead listener: %+v", got)
	}
}

// closedPort is a loopback port nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// Under a capture the request leaves as it is: the machine is the listener.
func TestCheckWholeMachine(t *testing.T) {
	r, seen := checkBench(t, says(200, "ip=203.0.113.7\nloc=NL\n"), says(204, ""))
	r.System = 3
	r.Endpoints = nil
	if got := r.Check(context.Background()); !got.OK || got.Country != "NL" || seen.Load() != 0 {
		t.Errorf("check = %+v, %d through a listener", got, seen.Load())
	}
}

func TestCheckHasNothingToAsk(t *testing.T) {
	for name, r := range map[string]*Running{
		"everything goes past the server":        {Mode: domain.RoutingDirect},
		"rules, and a core that cannot be asked": {Mode: domain.RoutingRules},
	} {
		if got := r.Check(context.Background()); got != (CheckResult{}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Under rules the core times its own outbound: a request of the check's could be
// sent past the server and come back fine.
func TestCheckUnderRules(t *testing.T) {
	var code int
	var body, path, auth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		if r.URL.Query().Get("timeout") == "" || r.URL.Query().Get("url") == "" {
			t.Errorf("asked %s", r.URL)
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer api.Close()
	oldDial := dialContext
	t.Cleanup(func() { dialContext = oldDial })
	var dialErr error
	dialContext = func(context.Context, string, string) (net.Conn, error) {
		if dialErr != nil {
			return nil, dialErr
		}
		c, _ := net.Pipe()
		return c, nil
	}
	r := &Running{Mode: domain.RoutingRules, clashAddr: strings.TrimPrefix(api.URL, "http://"), clashSecret: "s3cret",
		server: &domain.Server{Protocol: domain.VLESS, Host: "vpn.example", Port: 443}}

	code, body = 200, `{"delay":84}`
	if got := r.Check(context.Background()); !got.Known || !got.OK || got.LatencyMs != 84 || got.Address != "" {
		t.Errorf("answered: %+v", got)
	}
	if path != "/proxies/proxy-out/delay" || auth != "Bearer s3cret" {
		t.Errorf("asked %q with %q", path, auth)
	}
	code, body = 504, `{"message":"Timeout"}`
	if got := r.Check(context.Background()); got.OK || WhyChecked(got.Err, nil) != CheckTimeout {
		t.Errorf("timeout: %+v", got)
	}
	code, body = 503, `{}`
	if got := r.Check(context.Background()); got.OK || got.Err == "" {
		t.Errorf("failed: %+v", got)
	}
	// The core does not say why; the port itself does.
	dialErr = errors.New("dial tcp: connect: connection refused")
	if got := r.Check(context.Background()); WhyChecked(got.Err, nil) != CheckRefused {
		t.Errorf("refused: %+v", got)
	}
	// A UDP server and a capture have no such question to ask.
	r.server.Protocol = domain.Hysteria2
	if got := r.Check(context.Background()); WhyChecked(got.Err, nil) != CheckOther {
		t.Errorf("udp: %+v", got)
	}
	r.server.Protocol, r.System = domain.VLESS, 3
	if got := r.Check(context.Background()); WhyChecked(got.Err, nil) != CheckOther {
		t.Errorf("captured: %+v", got)
	}
	r.clashAddr = "127.0.0.1:" + strconv.Itoa(closedPort(t))
	if got := r.Check(context.Background()); got.OK || got.Err == "" {
		t.Errorf("no controller: %+v", got)
	}
	r.clashAddr = "bad host"
	if got := r.Check(context.Background()); got.OK || got.Err == "" {
		t.Errorf("bad controller: %+v", got)
	}
}

func TestOverUDP(t *testing.T) {
	for name, tc := range map[string]struct {
		s    domain.Server
		want bool
	}{
		"hysteria2":      {domain.Server{Protocol: domain.Hysteria2}, true},
		"tuic":           {domain.Server{Protocol: domain.TUIC}, true},
		"wireguard":      {domain.Server{Protocol: domain.WireGuard}, true},
		"openvpn udp":    {domain.Server{Protocol: domain.OpenVPN, Proto: "udp"}, true},
		"openvpn tcp":    {domain.Server{Protocol: domain.OpenVPN, Proto: "tcp"}, false},
		"mieru udp":      {domain.Server{Protocol: domain.Mieru, MieruTransport: "UDP"}, true},
		"mieru tcp":      {domain.Server{Protocol: domain.Mieru, MieruTransport: "TCP"}, false},
		"naive quic":     {domain.Server{Protocol: domain.Naive, QUIC: true}, true},
		"naive":          {domain.Server{Protocol: domain.Naive}, false},
		"vless over kcp": {domain.Server{Protocol: domain.VLESS, Transport: &domain.Transport{Kind: domain.TransportKCP}}, true},
		"vless over tcp": {domain.Server{Protocol: domain.VLESS, Transport: &domain.Transport{Kind: domain.TransportTCP}}, false},
		"no transport":   {domain.Server{Protocol: domain.VLESS}, false},
	} {
		if got := overUDP(&tc.s); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The reasons are read out of what the cores and the system really write.
func TestWhyChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		err   string
		lines []string
		want  CheckReason
	}{
		"sing-box, closed port": {"EOF", []string{
			"ERROR[0002] [1 3ms] connection: open connection to cp.cloudflare.com:443 using outbound/vless[proxy-out]: dial tcp 127.0.0.1:1: connect: connection refused"}, CheckRefused},
		"sing-box, unknown name": {"EOF", []string{
			"ERROR[0002] connection: open connection to cp.cloudflare.com:443 using outbound/vless[proxy-out]: lookup nope.invalid: no such host"}, CheckName},
		"sing-box, REALITY": {"EOF", []string{
			"ERROR[0002] connection: open connection to cp.cloudflare.com:443 using outbound/vless[proxy-out]: reality verification failed"}, CheckReality},
		"sing-box, certificate": {"unexpected EOF", []string{
			"ERROR[0002] connection: open connection to cp.cloudflare.com:443 using outbound/trojan[proxy-out]: tls: failed to verify certificate: x509: certificate signed by unknown authority"}, CheckCertificate},
		"xray, closed port": {"EOF", []string{
			"[Warning] [1] app/proxyman/outbound: failed to process outbound traffic > proxy/vless/outbound: failed to find an available destination > common/retry: [dial tcp 127.0.0.1:1: connect: connection refused]"}, CheckRefused},
		"windows, closed port":               {"connectex: No connection could be made because the target machine actively refused it.", nil, CheckRefused},
		"no network":                         {"dial tcp 203.0.113.1:443: connect: network is unreachable", nil, CheckNoNetwork},
		"no answer":                          {"context deadline exceeded", nil, CheckTimeout},
		"the server hung up":                 {"EOF", []string{"INFO[0001] inbound/mixed: inbound connection to cp.cloudflare.com:443"}, CheckClosed},
		"hung up, and the core says so":      {"something else", []string{"ERROR connection to cp.cloudflare.com:443 closed: EOF"}, CheckClosed},
		"password":                           {"EOF", []string{"ERROR[0002] open connection to cp.cloudflare.com:443: authentication failed"}, CheckAuth},
		"status":                             {"HTTP 403", nil, CheckStatus},
		"unknown":                            {"nobody knows", nil, CheckOther},
		"a browser's line does not outweigh": {"EOF", []string{"ERROR open connection to site.example:443: no such host", "ERROR open connection to cp.cloudflare.com:443: reality verification failed"}, CheckReality},
	} {
		if got := WhyChecked(tc.err, tc.lines); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
