package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/testcore"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// events collects what a session reports.
type events struct {
	mu   sync.Mutex
	list []Event
}

func (e *events) sink(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
}

func (e *events) has(kind EventKind, contains string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.list {
		if ev.Kind == kind && strings.Contains(ev.Line, contains) {
			return true
		}
	}
	return false
}

func (e *events) last(kind EventKind) *Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.list) - 1; i >= 0; i-- {
		if e.list[i].Kind == kind {
			ev := e.list[i]
			return &ev
		}
	}
	return nil
}

func spec(t *testing.T, mode string, eps ...compile.Endpoint) LaunchSpec {
	t.Helper()
	t.Setenv("NOCTIS_FAKE_CORE", "1")
	t.Setenv("NOCTIS_FAKE_MODE", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var inbounds []map[string]any
	for _, ep := range eps {
		inbounds = append(inbounds, map[string]any{"type": string(ep.Kind), "tag": ep.Tag, "listen": ep.Listen, "listen_port": ep.Port})
	}
	cfg, _ := json.Marshal(map[string]any{"inbounds": inbounds})
	return LaunchSpec{
		SessionID: "s1", Generation: 1, Core: domain.CoreSingBox, Binary: exe, Version: "1.13.21",
		Config: cfg, ConfigExt: "json", Endpoints: eps, Dir: filepath.Join(t.TempDir(), "session"), DataDir: t.TempDir(),
		ReadyTimeout: 5 * time.Second, StopGrace: 500 * time.Millisecond,
	}
}

func TestStartReadyStop(t *testing.T) {
	port := freePort(t)
	ev := &events{}
	sp := spec(t, "", compile.Endpoint{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: port})
	s, err := Start(context.Background(), sp, ev.sink)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if s.PID <= 0 || s.StartedAt.IsZero() {
		t.Errorf("session = %+v", s)
	}
	// The config is on disk, private, while the core runs.
	if p := testcore.OwnerOnly(filepath.Join(sp.Dir, "config.json")); p != "" {
		t.Errorf("config: %s", p)
	}
	if ev.last(EventReady) == nil {
		t.Error("no ready event")
	}
	// The listener really answers SOCKS.
	if !ready(compile.EndpointMixed, fmt.Sprintf("127.0.0.1:%d", port)) {
		t.Error("the fake core is not answering")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !ev.has(EventLog, "fake core up") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !ev.has(EventLog, "fake core up") {
		t.Errorf("no log line: %+v", ev.list)
	}
	res := s.Stop(context.Background())
	if res.Killed {
		t.Error("a polite stop was escalated")
	}
	select {
	case <-s.Done():
	default:
		t.Error("Done is open after Stop")
	}
	exit := ev.last(EventExit)
	if exit == nil || !exit.Wanted {
		t.Errorf("exit event = %+v", exit)
	}
	// The core said it was stopping, on the way out, and the partial line
	// was flushed as a line of its own.
	if !ev.has(EventLog, "fake core stopping") || !ev.has(EventLog, "partial line") {
		t.Errorf("log: %+v", s.Log())
	}
	if _, err := os.Stat(filepath.Join(sp.Dir, "config.json")); !os.IsNotExist(err) {
		t.Error("the config outlived the core")
	}
	// A second stop is a no-op that reports the same.
	if again := s.Stop(context.Background()); again.Killed {
		t.Error("second stop escalated")
	}
}

func TestStartExitsEarly(t *testing.T) {
	ev := &events{}
	sp := spec(t, "exit-early", compile.Endpoint{Tag: "s", Kind: compile.EndpointSOCKS, Listen: "127.0.0.1", Port: freePort(t)})
	_, err := Start(context.Background(), sp, ev.sink)
	if !errors.Is(err, ErrExited) {
		t.Fatalf("err = %v, want ErrExited", err)
	}
	// The error carries the core's own words, which is what explains it.
	if !strings.Contains(err.Error(), "refuses to start") || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(sp.Dir, "config.json")); !os.IsNotExist(err) {
		t.Error("the config was left behind")
	}
}

func TestStartNotReady(t *testing.T) {
	ev := &events{}
	sp := spec(t, "no-listen", compile.Endpoint{Tag: "s", Kind: compile.EndpointSOCKS, Listen: "127.0.0.1", Port: freePort(t)})
	sp.ReadyTimeout = 400 * time.Millisecond
	start := time.Now()
	_, err := Start(context.Background(), sp, ev.sink)
	if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "fake core up") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("the wait was not bounded")
	}
	// The child was stopped on the way out.
	exit := ev.last(EventExit)
	if exit == nil || !exit.Wanted {
		t.Errorf("exit = %+v", exit)
	}
}

func TestStartCancelled(t *testing.T) {
	sp := spec(t, "no-listen", compile.Endpoint{Tag: "s", Kind: compile.EndpointSOCKS, Listen: "127.0.0.1", Port: freePort(t)})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	if _, err := Start(ctx, sp, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// A core that ignores the polite stop is killed when the grace period ends.
func TestStopEscalates(t *testing.T) {
	port := freePort(t)
	sp := spec(t, "ignore-term", compile.Endpoint{Tag: "m", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: port})
	s, err := Start(context.Background(), sp, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := s.Stop(context.Background())
	if !res.Killed || res.Err == nil {
		t.Errorf("result = %+v", res)
	}
	// A cancelled context also ends the wait with a kill.
	s2, err := Start(context.Background(), spec(t, "ignore-term", compile.Endpoint{Tag: "m", Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: freePort(t)}), nil)
	if err != nil {
		t.Fatal(err)
	}
	s2.Spec.StopGrace = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := s2.Stop(ctx); !res.Killed {
		t.Errorf("cancelled stop = %+v", res)
	}
}

// An http endpoint only has to accept; a socks one has to speak SOCKS.
func TestReadyHandshake(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			// Accepts, says nothing SOCKS-like, hangs up.
			_, _ = c.Write([]byte("HTTP/1.0 400\r\n"))
			c.Close()
		}
	}()
	addr := l.Addr().String()
	if !ready(compile.EndpointHTTP, addr) {
		t.Error("an accepting listener should be ready for http")
	}
	if ready(compile.EndpointSOCKS, addr) {
		t.Error("a non-SOCKS answer should not count as a SOCKS listener")
	}
	if ready(compile.EndpointSOCKS, fmt.Sprintf("127.0.0.1:%d", freePort(t))) {
		t.Error("nothing listening should not be ready")
	}
	// A listener that accepts and stays silent times the handshake out.
	silent, _ := net.Listen("tcp", "127.0.0.1:0")
	defer silent.Close()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	if ready(compile.EndpointSOCKS, silent.Addr().String()) {
		t.Error("a silent listener should not be ready")
	}
}

// socksPicker is a SOCKS5 listener that answers a greeting with the method
// pick chooses from the ones offered.
func socksPicker(t *testing.T, pick func(offered []byte) byte) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var head [2]byte
				if _, err := io.ReadFull(c, head[:]); err != nil {
					return
				}
				methods := make([]byte, head[1])
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, pick(methods)})
			}(c)
		}
	}()
	return l.Addr().String()
}

// A listener behind credentials — mode 3's upstream — picks username/password
// and is up; one that accepts none of the offered methods is not a usable
// SOCKS listener. A real sing-box mixed inbound with users answers a no-auth
// only greeting with 0xFF, so offering no-auth alone never sees it ready.
func TestReadyAcceptsAnAuthenticatingSOCKS(t *testing.T) {
	auth := socksPicker(t, func(offered []byte) byte {
		for _, m := range offered {
			if m == 0x02 {
				return 0x02
			}
		}
		return 0xFF
	})
	if !ready(compile.EndpointMixed, auth) {
		t.Error("a SOCKS listener that asks for credentials is listening")
	}
	refusing := socksPicker(t, func([]byte) byte { return 0xFF })
	if ready(compile.EndpointSOCKS, refusing) {
		t.Error("a listener that accepts no offered method should not be ready")
	}
}

func TestStartFailures(t *testing.T) {
	sp := spec(t, "", compile.Endpoint{Tag: "s", Kind: compile.EndpointSOCKS, Listen: "127.0.0.1", Port: freePort(t)})
	// A binary that does not exist.
	bad := sp
	bad.Binary = filepath.Join(t.TempDir(), "missing")
	if _, err := Start(context.Background(), bad, nil); err == nil || !strings.Contains(err.Error(), "start sing-box") {
		t.Errorf("missing binary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bad.Dir, "config.json")); !os.IsNotExist(err) {
		t.Error("the config was left behind after a failed spawn")
	}
	// A session directory that cannot be made.
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	nodir := sp
	nodir.Dir = filepath.Join(file, "under")
	if _, err := Start(context.Background(), nodir, nil); err == nil {
		t.Error("unwritable dir accepted")
	}
	// Defaults fill in.
	// Windows: chmod only sets the read-only attribute, which does not stop
	// writes in a directory.
	if os.Getuid() != 0 && runtime.GOOS != "windows" {
		ro := sp
		ro.Dir = t.TempDir()
		if err := os.Chmod(ro.Dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(ro.Dir, 0o700) })
		if _, err := Start(context.Background(), ro, nil); err == nil {
			t.Error("unwritable config accepted")
		}
	}
	zero := sp
	zero.ReadyTimeout, zero.StopGrace = 0, 0
	s, err := Start(context.Background(), zero, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Spec.ReadyTimeout != DefaultReadyTimeout || s.Spec.StopGrace != DefaultStopGrace {
		t.Errorf("defaults: %+v", s.Spec)
	}
	s.Stop(context.Background())
}

// A line past the cap is split rather than buffered without end.
func TestLinePipeCapsLines(t *testing.T) {
	s := &Session{sink: func(Event) {}}
	p := &linePipe{s: s, stream: "stdout"}
	long := strings.Repeat("x", maxLine+10)
	if _, err := p.Write([]byte(long)); err != nil {
		t.Fatal(err)
	}
	if lines := s.Log(); len(lines) != 1 || len(lines[0]) != maxLine {
		t.Errorf("got %d lines, first %d long", len(lines), len(lines[0]))
	}
	// The ten bytes past the cap were kept and lead the next line.
	_, _ = p.Write([]byte("tail\r\nnext"))
	if lines := s.Log(); len(lines) != 2 || lines[1] != strings.Repeat("x", 10)+"tail" {
		t.Errorf("lines = %q", lines)
	}
	// The ring keeps the last logKeep lines.
	for i := 0; i < logKeep+50; i++ {
		_, _ = p.Write([]byte(fmt.Sprintf("line %d\n", i)))
	}
	if lines := s.Log(); len(lines) != logKeep {
		t.Errorf("ring holds %d", len(lines))
	}
	if s.tail() == "" || strings.Count(s.tail(), "\n") != 5 {
		t.Errorf("tail = %q", s.tail())
	}
	empty := &Session{}
	if empty.tail() != "" {
		t.Error("empty tail")
	}
}
