// Package engine runs one core as a child process: writes its config, starts
// it, waits until its listeners answer, streams its log, and stops it — with
// escalation — when asked or when the owner goes away.
//
// It knows nothing about servers, stores or terminals. A LaunchSpec comes in,
// a Session comes out; the events it emits are values a CLI prints, a TUI
// renders and a registry summarises.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"noctis/internal/compile"
	"noctis/internal/core"
	"noctis/internal/domain"
	"noctis/internal/runtimefs"
)

// LaunchSpec is everything a start needs, already decided (§3.4).
type LaunchSpec struct {
	SessionID  string
	Generation int
	Core       domain.Core
	Binary     string
	Version    string
	// Config is the compiled document; ConfigExt its file extension.
	Config    []byte
	ConfigExt string
	Endpoints []compile.Endpoint
	// Dir is the session directory the config is written into; DataDir is
	// the per-core working directory (mihomo's geo databases).
	Dir     string
	DataDir string
	// ReadyTimeout bounds the wait for the listeners; StopGrace is how long
	// the child gets to honour a polite stop before it is killed.
	ReadyTimeout time.Duration
	StopGrace    time.Duration
}

// Defaults.
const (
	DefaultReadyTimeout = 8 * time.Second
	DefaultStopGrace    = 2 * time.Second
	// logKeep is how many recent lines a session remembers, for the error
	// that explains a failed start and for status.
	logKeep = 200
)

// EventKind names what happened.
type EventKind string

const (
	// EventLog is one line of the child's output. Untrusted text: it goes
	// through the sanitizer before a terminal sees it.
	EventLog EventKind = "log"
	// EventReady: every endpoint answered.
	EventReady EventKind = "ready"
	// EventExit: the child is gone, wanted or not.
	EventExit EventKind = "exit"
)

// Event is one thing the session reports.
type Event struct {
	Kind   EventKind
	At     time.Time
	Stream string // stdout | stderr, for EventLog
	Line   string
	// Err is the exit error for EventExit, nil for a clean exit.
	Err error
	// Wanted is true for an exit the owner asked for.
	Wanted bool
}

// Errors a caller tells apart.
var (
	ErrNotReady = errors.New("the core did not open its listeners in time")
	ErrExited   = errors.New("the core exited before it was ready")
)

// Session is one running core.
type Session struct {
	Spec      LaunchSpec
	StartedAt time.Time
	PID       int

	cmd     *exec.Cmd
	job     childJob
	cfgPath string
	sink    func(Event)
	done    chan struct{}

	mu       sync.Mutex
	exitErr  error
	stopping bool
	lines    []string
}

// Start writes the config, launches the core and waits for its endpoints.
// A core that exits or does not answer before the deadline is stopped and the
// error carries its last lines.
func Start(ctx context.Context, spec LaunchSpec, sink func(Event)) (*Session, error) {
	if spec.ReadyTimeout <= 0 {
		spec.ReadyTimeout = DefaultReadyTimeout
	}
	if spec.StopGrace <= 0 {
		spec.StopGrace = DefaultStopGrace
	}
	if sink == nil {
		sink = func(Event) {}
	}
	if err := os.MkdirAll(spec.Dir, runtimefs.DirPerm); err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(spec.Dir, "config."+spec.ConfigExt)
	if err := runtimefs.WriteAtomic(cfgPath, spec.Config, runtimefs.FilePerm); err != nil {
		return nil, err
	}
	s := &Session{Spec: spec, cfgPath: cfgPath, sink: sink, done: make(chan struct{})}

	cmd := exec.Command(spec.Binary, core.RunArgs(spec.Core, cfgPath, spec.DataDir)...)
	cmd.Dir = spec.Dir
	cmd.Stdin = nil // the core gets no terminal
	cmd.Stdout = &linePipe{s: s, stream: "stdout"}
	cmd.Stderr = &linePipe{s: s, stream: "stderr"}
	containChild(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(cfgPath)
		return nil, fmt.Errorf("start %s: %w", spec.Core, err)
	}
	release := s.adoptChild(cmd)
	s.cmd, s.PID, s.StartedAt = cmd, cmd.Process.Pid, time.Now()
	go s.reap(release)

	if err := s.awaitReady(ctx); err != nil {
		s.Stop(context.Background())
		return nil, err
	}
	sink(Event{Kind: EventReady, At: time.Now()})
	return s, nil
}

// reap waits for the child and announces its exit.
func (s *Session) reap(release func()) {
	err := s.cmd.Wait()
	release()
	s.mu.Lock()
	s.exitErr = err
	wanted := s.stopping
	s.mu.Unlock()
	_ = os.Remove(s.cfgPath)
	// The exit event goes out before Done closes, so a caller that returns
	// from Stop has already seen it.
	s.sink(Event{Kind: EventExit, At: time.Now(), Err: err, Wanted: wanted})
	close(s.done)
}

// awaitReady polls every endpoint until it answers, the child exits, or the
// deadline passes.
func (s *Session) awaitReady(ctx context.Context) error {
	deadline := time.Now().Add(s.Spec.ReadyTimeout)
	for _, ep := range s.Spec.Endpoints {
		addr := domain.JoinHostPort(ep.Listen, ep.Port)
		for {
			if ready(ep.Kind, addr) {
				break
			}
			select {
			case <-s.done:
				return fmt.Errorf("%w (exit: %v)%s", ErrExited, s.Err(), s.tail())
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(80 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%w: %s on %s%s", ErrNotReady, ep.Kind, addr, s.tail())
			}
		}
	}
	return nil
}

// ready is the minimal handshake the plan asks for (§4.1): a SOCKS listener is
// offered no-auth and username/password SOCKS5 and must pick one; anything else
// only has to accept. Username/password is offered because mode 3's upstream
// sits behind credentials and refuses a no-auth-only greeting outright; picking
// it still proves a SOCKS5 server is answering, and no credential is sent.
func ready(kind compile.EndpointKind, addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	if kind != compile.EndpointSOCKS && kind != compile.EndpointMixed {
		return true
	}
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	_, werr := conn.Write([]byte{0x05, 0x02, 0x00, 0x02})
	var reply [2]byte
	_, rerr := io.ReadFull(conn, reply[:])
	if werr != nil || rerr != nil {
		return false
	}
	return reply[0] == 0x05 && (reply[1] == 0x00 || reply[1] == 0x02)
}

// tail is the child's last lines, for an error message.
func (s *Session) tail() string {
	lines := s.Log()
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return "\n  " + strings.Join(lines, "\n  ")
}

// Done closes when the child has been reaped.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err is the child's exit error, nil while it runs or after a clean exit.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}

// Log is a copy of the recent output.
func (s *Session) Log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

// StopResult says how the child ended.
type StopResult struct {
	// Killed: the grace period passed and the child was killed outright.
	Killed bool
	// Err is the child's exit error; a stopped child usually reports the
	// signal that ended it.
	Err error
}

// Stop ends the child: a polite stop, then a kill when the grace period
// passes, then the wait for the reap. Idempotent; a stop of a child that is
// already gone returns what it knows.
func (s *Session) Stop(ctx context.Context) StopResult {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	select {
	case <-s.done:
		return StopResult{Err: s.Err()}
	default:
	}
	_ = terminateChild(s.cmd)
	killed := false
	select {
	case <-s.done:
	case <-time.After(s.Spec.StopGrace):
		killed = true
		_ = s.killChild()
		<-s.done
	case <-ctx.Done():
		killed = true
		_ = s.killChild()
		<-s.done
	}
	return StopResult{Killed: killed, Err: s.Err()}
}

// linePipe splits a stream into lines and hands each to the session.
type linePipe struct {
	s      *Session
	stream string
	mu     sync.Mutex
	buf    []byte
}

// maxLine caps one line, so a core that writes without newlines cannot grow
// the buffer without bound.
const maxLine = 16 << 10

func (p *linePipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		idx := strings.IndexByte(string(p.buf), '\n')
		if idx < 0 && len(p.buf) <= maxLine {
			break
		}
		if idx < 0 || idx > maxLine {
			idx = maxLine
			p.s.emit(p.stream, string(p.buf[:idx]))
			p.buf = p.buf[idx:]
			continue
		}
		p.s.emit(p.stream, string(p.buf[:idx]))
		p.buf = p.buf[idx+1:]
	}
	return len(b), nil
}

func (s *Session) emit(stream, line string) {
	line = strings.TrimRight(line, "\r")
	s.mu.Lock()
	s.lines = append(s.lines, line)
	if len(s.lines) > logKeep {
		s.lines = s.lines[len(s.lines)-logKeep:]
	}
	s.mu.Unlock()
	s.sink(Event{Kind: EventLog, At: time.Now(), Stream: stream, Line: line})
}
