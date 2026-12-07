package app

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"noctis/internal/domain"
)

// Server reachability by a plain TCP connect to the endpoint. This measures the
// path to the server, not a protocol handshake: a reachable port is not proof
// the tunnel works, but an unreachable one is proof it does not. It needs no
// core, so it answers before anything is compiled or started.

// PingTimeout is how long one connect waits before it is a timeout.
var PingTimeout = 5 * time.Second

// pingConcurrency caps simultaneous dials so a large library does not open a
// socket per server all at once.
const pingConcurrency = 16

// dialContext is the seam a test replaces, so the suite never opens a socket.
var dialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

// nowMono is the clock the latency is measured against — the real monotonic
// one, not the App's injectable Now, which a test may pin to a fixed instant.
var nowMono = time.Now

// PingResult is one server's reachability.
type PingResult struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Endpoint  string `json:"endpoint"`
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Ping measures the TCP connect latency to each named server, or to every
// server when no ref is given. Results keep the order the refs were given (or
// stored order for all); the dials run concurrently under a cap, and a
// cancelled context ends the in-flight ones.
func (a *App) Ping(ctx context.Context, refs []string, timeout time.Duration) ([]PingResult, error) {
	if timeout <= 0 {
		timeout = PingTimeout
	}
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	var servers []*domain.Server
	if len(refs) == 0 {
		servers = st.Servers
	} else {
		for _, ref := range refs {
			s, err := resolve(st, ref)
			if err != nil {
				return nil, err
			}
			servers = append(servers, s)
		}
	}
	results := make([]PingResult, len(servers))
	sem := make(chan struct{}, pingConcurrency)
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func(i int, s *domain.Server) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = pingOne(ctx, s, timeout)
		}(i, s)
	}
	wg.Wait()
	return results, nil
}

func pingOne(ctx context.Context, s *domain.Server, timeout time.Duration) PingResult {
	r := PingResult{ID: s.ID, Name: s.Name, Endpoint: domain.JoinHostPort(s.Host, s.Port)}
	if s.Host == "" || s.Port == 0 {
		r.Error = "no endpoint"
		return r
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := nowMono()
	conn, err := dialContext(dialCtx, "tcp", r.Endpoint)
	if err != nil {
		r.Error = pingErrText(err)
		return r
	}
	r.LatencyMs = nowMono().Sub(start).Milliseconds()
	r.OK = true
	_ = conn.Close()
	return r
}

// pingErrText folds a dial failure into a word the reader can act on: a
// timeout is a filtered or dead endpoint, anything else is unreachable.
func pingErrText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	return "unreachable"
}
