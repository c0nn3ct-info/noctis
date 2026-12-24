package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
)

// Whether a session carries anything. A core that listens is not a server that
// answers: with a wrong key, a closed port or a name that does not resolve every
// core starts, says it started, and passes nothing. One request through the
// server is what tells the two apart.
//
// The hosts asked are the ones the extension already asks.

// The targets and the budget are vars so a test can put them on the loopback.
var (
	// checkTraceURL answers with the address and the country the request came
	// from, a line apiece.
	checkTraceURL = "https://cp.cloudflare.com/cdn-cgi/trace"
	// checkPlainURL is asked when the first has not answered in checkHedge, or
	// has failed: a server whose exit one of them turns away is not a server
	// that does not work.
	checkPlainURL = "https://www.gstatic.com/generate_204"
	// checkCoreURL is what a core is told to time through its outbound.
	checkCoreURL = "http://www.gstatic.com/generate_204"
	checkHedge   = 3 * time.Second
	checkBudget  = 8 * time.Second
)

// CheckHosts are the names a check asks for, so its lines can be told from the
// rest of a core's output.
var CheckHosts = []string{"cp.cloudflare.com", "www.gstatic.com"}

// CheckResult is what one request through the server came to.
type CheckResult struct {
	// Known is false when there was no way to ask: the traffic does not go to
	// the server at all, or the routing rules might send the request past it
	// and the core cannot be told to use the server regardless.
	Known bool `json:"known"`
	OK    bool `json:"ok"`
	// LatencyMs is one round trip through the server.
	LatencyMs int64 `json:"latencyMs,omitempty"`
	// Address and Country (ISO 3166, two letters) are where the request came
	// from as the far side saw it. Empty when the host that answered does not
	// say, and always under routing rules.
	Address string `json:"address,omitempty"`
	Country string `json:"country,omitempty"`
	// Err is why there was no answer, in the words of whatever failed.
	Err string `json:"error,omitempty"`
}

// Check asks for one page through the session's server.
//
// With everything sent through the server a plain request says it all. Under
// routing rules the same request may be sent past the server, and its success
// would say nothing, so the core is asked to time the server's own outbound
// instead; xray has nothing to ask that of.
func (r *Running) Check(ctx context.Context) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, checkBudget)
	defer cancel()
	var res CheckResult
	switch {
	case r.Mode == domain.RoutingDirect:
		return CheckResult{}
	case r.Mode == domain.RoutingRules && r.clashAddr == "":
		return CheckResult{}
	case r.Mode == domain.RoutingRules:
		res = r.checkOutbound(ctx)
	default:
		res = r.checkThrough(ctx)
	}
	res.Known = true
	return res
}

// checkThrough makes the request the way a program would: through the session's
// HTTP listener, or plainly where the capture takes the whole machine.
func (r *Running) checkThrough(ctx context.Context) CheckResult {
	// A fresh connection each time: one kept from the last check would answer
	// for a server that takes no new ones.
	tr := &http.Transport{DisableKeepAlives: true}
	if r.System != 3 {
		eps := SessionEndpoints(r.Endpoints)
		if eps.HTTP == "" {
			return CheckResult{Err: "the session has no http listener"}
		}
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: eps.HTTP})
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	answers := make(chan CheckResult, 2)
	ask := func(target string) { answers <- checkGet(ctx, client, target) }
	go ask(checkTraceURL)
	out, second := 1, false
	hedge := time.NewTimer(checkHedge)
	defer hedge.Stop()
	var failed CheckResult
	for out > 0 {
		select {
		case <-hedge.C:
			if !second {
				second, out = true, out+1
				go ask(checkPlainURL)
			}
		case res := <-answers:
			out--
			if res.OK {
				return res
			}
			// The first reason stands: the second host is only asked because of it.
			if failed.Err == "" {
				failed = res
			}
			if !second && ctx.Err() == nil {
				second, out = true, out+1
				go ask(checkPlainURL)
			}
		}
	}
	return failed
}

// checkGet makes one request and times the answer from the moment the request
// was written, which leaves the handshakes out of it.
func checkGet(ctx context.Context, client *http.Client, target string) CheckResult {
	var wrote, first time.Time
	trace := &httptrace.ClientTrace{
		WroteRequest:         func(httptrace.WroteRequestInfo) { wrote = nowMono() },
		GotFirstResponseByte: func() { first = nowMono() },
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, target, nil)
	if err != nil {
		return CheckResult{Err: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		// The address is the check's own business; what failed is what is said.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return CheckResult{Err: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return CheckResult{Err: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	res := CheckResult{OK: true, LatencyMs: maxInt64(first.Sub(wrote).Milliseconds(), 1)}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	for _, line := range strings.Split(string(body), "\n") {
		switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
		case "ip":
			res.Address = value
		case "loc":
			// XX is an address with no country, T1 the Tor network.
			if value != "XX" && value != "T1" {
				res.Country = value
			}
		}
	}
	return res
}

// checkOutbound has the core time its own outbound to the server.
func (r *Running) checkOutbound(ctx context.Context) CheckResult {
	budget := checkBudget - time.Second
	q := url.Values{"url": {checkCoreURL}, "timeout": {strconv.FormatInt(budget.Milliseconds(), 10)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+r.clashAddr+"/proxies/"+compile.ProxyTag+"/delay?"+q.Encode(), nil)
	if err != nil {
		return CheckResult{Err: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+r.clashSecret)
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return CheckResult{Err: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		var body struct {
			Delay int64 `json:"delay"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&body) == nil && body.Delay > 0 {
			return CheckResult{OK: true, LatencyMs: body.Delay}
		}
	}
	// The core says that it failed and not how. Whether the server's port can be
	// reached at all is a question the machine can answer itself.
	if err := r.dialServer(ctx); err != nil {
		return CheckResult{Err: err.Error()}
	}
	if resp.StatusCode == http.StatusGatewayTimeout {
		return CheckResult{Err: context.DeadlineExceeded.Error()}
	}
	return CheckResult{Err: "the server did not pass the request"}
}

// dialServer connects to the server's port and leaves. A server that listens on
// UDP has nothing to say to that, and under a capture every connection is taken
// by the capture itself, so neither is asked.
func (r *Running) dialServer(ctx context.Context) error {
	if r.server == nil || overUDP(r.server) || r.System == 3 {
		return nil
	}
	conn, err := dialContext(ctx, "tcp", r.server.Endpoint())
	if err != nil {
		return err
	}
	return conn.Close()
}

// overUDP reports whether a server listens on UDP. A TCP connection to one of
// these is answered by nothing, or by something else on the port, and a server
// that works reads as one that does not.
func overUDP(s *domain.Server) bool {
	switch s.Protocol {
	case domain.Hysteria, domain.Hysteria2, domain.TUIC, domain.WireGuard:
		return true
	case domain.OpenVPN:
		return s.Proto != "tcp"
	case domain.Mieru:
		return s.MieruTransport == "UDP"
	case domain.Naive:
		return s.QUIC
	}
	return s.Transport != nil && (s.Transport.Kind == domain.TransportQUIC || s.Transport.Kind == domain.TransportKCP)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// CheckReason is why a server did not answer, as far as it can be told.
type CheckReason string

const (
	CheckTimeout     CheckReason = "timeout"     // no answer in time
	CheckRefused     CheckReason = "refused"     // nothing listens on the port
	CheckName        CheckReason = "name"        // the server's name does not resolve
	CheckNoNetwork   CheckReason = "network"     // this machine has no way out
	CheckCertificate CheckReason = "certificate" // the server showed another certificate
	CheckReality     CheckReason = "reality"     // the REALITY keys did not match
	CheckAuth        CheckReason = "auth"        // the password or the key was turned down
	CheckClosed      CheckReason = "closed"      // the server hung up
	CheckStatus      CheckReason = "status"      // the page answered with an error
	CheckOther       CheckReason = "other"
)

// checkWords maps what a system call, Go's network packages and the cores write
// to a reason, the most telling first: a REALITY failure also reads as a closed
// connection, and a refused port as a failed dial.
var checkWords = []struct {
	reason CheckReason
	words  []string
}{
	{CheckReality, []string{"reality verification failed", "reality: received real certificate"}},
	{CheckCertificate, []string{"x509:", "certificate", "tls: unrecognized name", "tls: handshake failure"}},
	{CheckAuth, []string{"authentication failed", "auth failed", "unauthorized", "invalid user", "invalid password", "wrong password", "unexpected status: 407", "407 proxy"}},
	{CheckName, []string{"no such host", "nxdomain", "name error", "server misbehaving", "empty result", "couldn't find ip"}},
	{CheckRefused, []string{"connection refused", "actively refused"}},
	{CheckNoNetwork, []string{"network is unreachable", "network is down", "no route to host", "unreachable network", "no available network interface"}},
	{CheckTimeout, []string{"i/o timeout", "deadline exceeded", "timed out", "timeout"}},
	{CheckClosed, []string{"eof", "connection reset", "broken pipe", "forcibly closed", "closed by the remote", "connection closed"}},
	{CheckStatus, []string{"http 3", "http 4", "http 5"}},
}

// WhyChecked reads the reason a check failed from its error and from the lines
// the core wrote while it ran. A core that has answered the listener before
// dialling leaves the request with nothing but a closed connection; the reason
// is then in its output alone. Lines that name the check's own hosts are read
// first, since a browser going through the same core writes lines of its own.
func WhyChecked(errText string, lines []string) CheckReason {
	var own, rest []string
	for _, ln := range lines {
		named := false
		for _, host := range CheckHosts {
			named = named || strings.Contains(ln, host)
		}
		if named {
			own = append(own, ln)
		} else {
			rest = append(rest, ln)
		}
	}
	for _, set := range [][]string{own, rest} {
		if why := reasonIn(set); why != CheckOther && why != CheckClosed {
			return why
		}
	}
	if why := reasonIn([]string{errText}); why != CheckOther {
		return why
	}
	return reasonIn(append(own, rest...))
}

// reasonIn is the most telling reason any of the texts gives.
func reasonIn(texts []string) CheckReason {
	for _, entry := range checkWords {
		for _, text := range texts {
			low := strings.ToLower(text)
			for _, w := range entry.words {
				if strings.Contains(low, w) {
					return entry.reason
				}
			}
		}
	}
	return CheckOther
}
