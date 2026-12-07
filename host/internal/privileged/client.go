package privileged

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// Client is the owner's side of the protocol: it sends one request at a time
// over a connection and reads back to the terminal response. It is the seam the
// session reaches the broker through; a nil or unreachable broker is the caller's
// signal that mode 3 cannot run, not something the client works around.
type Client struct {
	mu   sync.Mutex
	conn io.ReadWriter
	gen  uint64
	seq  uint64
	// session is the owner's session id, stamped on every request once set.
	session string
	// dead is why the connection was given up: a frame that could not be
	// written or read whole, a read deadline among them. The stream may then
	// be mid-frame, so nothing more is sent on it, and every call fails with
	// this at once.
	dead error
}

// NewClient wraps a connection to a broker. The generation starts at one and is
// stamped on every request; a response for an older generation is ignored, so a
// late answer from a superseded session cannot be mistaken for this one's.
func NewClient(conn io.ReadWriter) *Client {
	return &Client{conn: conn, gen: 1}
}

// Generation is the client's current generation.
func (c *Client) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// NewGeneration advances the generation, for a client that has re-established its
// session; answers stamped with the previous one are then ignored.
func (c *Client) NewGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	return c.gen
}

// SetSession names the session this client speaks for. The broker files a
// capture under it, so tun.start is refused until it is set.
func (c *Client) SetSession(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.session = id
}

// do sends one request and reads to its terminal response. Accepted responses
// are progress, not answers, so it reads past them; a response for another id or
// an older generation is skipped. A completed response returns nil; an error or a
// rollback returns the response's error.
func (c *Client) do(op Op, scope string, spec any) (Response, error) {
	return c.doWithin(op, scope, spec, 0, 0)
}

// readDeadliner is a connection whose reads can be bounded: a socket.
type readDeadliner interface{ SetReadDeadline(time.Time) error }

// watchSlack is how much longer than its wait a watch gives the broker to
// answer before it stops reading: room for a broker that is merely busy, not
// for one that has hung. A var so a test can shorten it.
var watchSlack = 5 * time.Second

// tunOpBudget bounds the read of a tun.start or a tun.stop. The broker's start
// waits up to ten seconds for the capture to be ready and makes several pfctl
// calls besides, and a stop waits for the route to leave the utun, so this is
// generous; it exists so a broker that has hung is an error rather than a
// session stuck for good. A var so a test can shorten it.
var tunOpBudget = 30 * time.Second

// doWithin is do with a deadline the broker is asked to answer within; zero
// asks for none. Only a watch sets one today. A positive budget also bounds
// this call's reads on a connection that can take a deadline, and the bound
// is lifted when the call returns; it is set under the lock, so it never
// lands on another call's read.
func (c *Client) doWithin(op Op, scope string, spec any, wait, budget time.Duration) (Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead != nil {
		return Response{}, fmt.Errorf("the connection to the broker was given up: %w", c.dead)
	}
	if d, ok := c.conn.(readDeadliner); ok && budget > 0 {
		_ = d.SetReadDeadline(time.Now().Add(budget))
		defer func() { _ = d.SetReadDeadline(time.Time{}) }()
	}

	c.seq++
	req := Request{Version: Version, ID: fmt.Sprintf("r%d", c.seq), Scope: scope, Session: c.session,
		Generation: c.gen, DeadlineMs: wait.Milliseconds(), Op: op}
	if spec != nil {
		raw, err := json.Marshal(spec)
		if err != nil {
			return Response{}, err
		}
		req.Spec = raw
	}
	if err := writeFrame(c.conn, req); err != nil {
		c.dead = err
		return Response{}, err
	}
	for {
		var resp Response
		if err := readFrame(c.conn, &resp); err != nil {
			c.dead = err
			return Response{}, err
		}
		if resp.ID == "" && resp.Error != nil && resp.Error.Code == CodeDenied {
			// The one frame a refused peer gets answers no request: the
			// service closes after it, so it is this request's answer.
			c.dead = resp.Error
			return resp, resp.Error
		}
		if resp.ID != req.ID || resp.Generation != req.Generation {
			continue // not this request's answer, or a superseded generation
		}
		if resp.Phase == PhaseAccepted {
			continue // progress; wait for the terminal response
		}
		if resp.Phase == PhaseCompleted {
			return resp, nil
		}
		if resp.Error != nil {
			return resp, resp.Error
		}
		return resp, fmt.Errorf("broker %s with no error detail", resp.Phase)
	}
}

// AcquireScope leases a machine scope for the given kind of work.
func (c *Client) AcquireScope(scope string, spec ScopeSpec) error {
	_, err := c.do(OpScopeAcquire, scope, spec)
	return err
}

// ReleaseScope gives a leased scope back.
func (c *Client) ReleaseScope(scope string) error {
	_, err := c.do(OpScopeRelease, scope, nil)
	return err
}

// ApplyProxy points the machine's proxy settings at a loopback endpoint.
func (c *Client) ApplyProxy(scope string, spec ProxySpec) error {
	_, err := c.do(OpProxyApply, scope, spec)
	return err
}

// RestoreProxy puts the proxy settings back to their baseline.
func (c *Client) RestoreProxy(scope string) error {
	_, err := c.do(OpProxyRestore, scope, nil)
	return err
}

// StartTUN brings the capture up for this client's session (SetSession), and
// reads back the interface and the gateway the session's core dials out
// through.
//
// The read is bounded by tunOpBudget on a socket; one that gives up leaves the
// connection dead, so the next call fails at once and the session reconnects.
func (c *Client) StartTUN(scope string, spec TUNSpec) (TUNInfo, error) {
	resp, err := c.doWithin(OpTUNStart, scope, spec, 0, tunOpBudget)
	if err != nil {
		return TUNInfo{}, err
	}
	return tunBody(resp)
}

// TUNGateway reads the capture's gateway and phase. It needs no lease; a
// capture that is not up is a CodeNoTUN error. The broker answers it at once,
// so on a socket the read gives up after watchSlack, the margin a watch is
// given past its wait, and the connection is then unusable, as after a watch's
// deadline.
func (c *Client) TUNGateway() (TUNInfo, error) {
	resp, err := c.doWithin(OpTUNGateway, "", nil, 0, watchSlack)
	if err != nil {
		return TUNInfo{}, err
	}
	return tunBody(resp)
}

// WatchTUN waits up to wait (MaxWatch at most, and MaxWatch for zero) for the
// capture's generation to pass sinceGen, and reads back its state either way.
// The client's lock is held for the wait, so a watcher wants a connection of
// its own. On a socket the read gives up watchSlack after the longest the
// broker may wait, so a broker that has hung is an error, not a watcher
// blocked for good. After that error the connection is unusable -- the answer
// may still arrive, mid-frame or for a request nobody waits on -- so the
// watcher closes it and dials again.
func (c *Client) WatchTUN(sinceGen uint64, wait time.Duration) (TUNInfo, error) {
	budget := watchWait(wait.Milliseconds()) + watchSlack
	resp, err := c.doWithin(OpTUNWatch, "", WatchSpec{SinceGen: sinceGen}, wait, budget)
	if err != nil {
		return TUNInfo{}, err
	}
	return tunBody(resp)
}

// tunBody reads a capture's state out of a response.
func tunBody(resp Response) (TUNInfo, error) {
	var info TUNInfo
	if err := json.Unmarshal(resp.Body, &info); err != nil {
		return TUNInfo{}, err
	}
	return info, nil
}

// StopTUN tears the capture interface down, its read bounded as StartTUN's.
func (c *Client) StopTUN(scope string) error {
	_, err := c.doWithin(OpTUNStop, scope, nil, 0, tunOpBudget)
	return err
}

// Status reads what the broker holds.
func (c *Client) Status() (StatusInfo, error) {
	resp, err := c.do(OpStatus, "", nil)
	if err != nil {
		return StatusInfo{}, err
	}
	var info StatusInfo
	if len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, &info); err != nil {
			return StatusInfo{}, err
		}
	}
	return info, nil
}

// Drain reserves an idle broker for uninstall. Keep the connection open
// until the service stops, so an abandoned uninstall releases the reservation.
func (c *Client) Drain() error {
	_, err := c.doWithin(OpServiceDrain, "", nil, 0, 5*time.Second)
	return err
}

// Recover asks the broker to restore whatever a gone owner left it holding, and
// reads back what it did.
func (c *Client) Recover() (RecoveryReport, error) {
	resp, err := c.do(OpRecover, "", nil)
	if err != nil {
		return RecoveryReport{}, err
	}
	var rep RecoveryReport
	if len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, &rep); err != nil {
			return RecoveryReport{}, err
		}
	}
	return rep, nil
}
