package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"runtime"
	"sync"
	"time"

	"noctis/internal/privileged"
)

// Seams over opening the endpoint: the listen itself, whether a failed one is
// retried in the background (Windows) rather than failing the start, and how
// often.
var (
	listenEndpoint = privileged.Listen
	retryListen    = runtime.GOOS == "windows"
	listenRetry    = 2 * time.Second
)

// openListener opens the broker's endpoint. On Windows another process can
// hold the pipe's name, and the first instance, which the broker insists on,
// cannot then be created (review C7). Failing the start there would leave a
// crashed broker's filter in place with nothing to recover it, and the SCM's
// restarts would fail the same way. So a failed first listen is retried in the
// background while the broker starts: its recovery and the grace window run
// without the pipe, and requests are served once it opens. Elsewhere a failed
// listen fails the start, as before.
func openListener(ctx context.Context, endpoint string, out io.Writer) (net.Listener, error) {
	// The goroutine takes the seams as they are now, so it never reads a
	// package var a test may rewrite while it runs.
	listen, every := listenEndpoint, listenRetry
	l, err := listen(endpoint)
	if err == nil || !retryListen {
		return l, err
	}
	fmt.Fprintf(out, "the endpoint %s cannot be opened: %v; recovering without it and trying again every %s\n",
		endpoint, err, every)
	r := &retryListener{addr: endpointAddr(endpoint), ready: make(chan struct{}), closed: make(chan struct{})}
	go r.retry(ctx, listen, every, endpoint, out)
	return r, nil
}

// endpointAddr is the endpoint's name as a net.Addr.
type endpointAddr string

func (a endpointAddr) Network() string { return "pipe" }
func (a endpointAddr) String() string  { return string(a) }

// retryListener is a listener whose endpoint is not open yet: Accept waits for
// it, and Close ends the wait and the retry.
type retryListener struct {
	addr   endpointAddr
	mu     sync.Mutex
	l      net.Listener
	ready  chan struct{} // closed once l is set
	closed chan struct{} // closed by Close
	once   sync.Once
}

func (r *retryListener) retry(ctx context.Context, listen func(string) (net.Listener, error), every time.Duration, endpoint string, out io.Writer) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.closed:
			return
		case <-t.C:
		}
		// A tick and a close that come together: the close wins.
		select {
		case <-r.closed:
			return
		default:
		}
		l, err := listen(endpoint)
		if err != nil {
			continue
		}
		r.mu.Lock()
		select {
		case <-r.closed:
			// Closed while this listen was under way: it is not served.
			r.mu.Unlock()
			_ = l.Close()
			return
		default:
		}
		r.l = l
		close(r.ready)
		r.mu.Unlock()
		fmt.Fprintf(out, "the endpoint %s is open; now listening\n", endpoint)
		return
	}
}

// waiting is whether the endpoint has not opened yet.
func (r *retryListener) waiting() bool {
	select {
	case <-r.ready:
		return false
	default:
		return true
	}
}

func (r *retryListener) Accept() (net.Conn, error) {
	select {
	case <-r.closed:
		return nil, net.ErrClosed
	case <-r.ready:
	}
	return r.l.Accept()
}

func (r *retryListener) Close() error {
	var err error
	r.once.Do(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		close(r.closed)
		if r.l != nil {
			err = r.l.Close()
		}
	})
	return err
}

func (r *retryListener) Addr() net.Addr { return r.addr }
