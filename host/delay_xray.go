package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// A latency reading for a server only xray can run.
//
// Some of those ride UDP: xhttp with `alpn=h3` is QUIC, so the TCP dial
// `probe` makes reads a working server as "fail". xray has no delay API like
// sing-box's Clash API, so the tester is an xray instance holding only the
// server behind a local SOCKS port, and the reading is the time for one HTTP
// request through it, handshake included -- what sing-box's delay test times.

// xrayTesterConfig keeps the inbound and the server's outbound, drops the
// routing and every other outbound: with no rules xray sends everything to its
// first outbound, and nothing then needs the geo databases.
func xrayTesterConfig(raw []byte) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("config not json: %w", err)
	}
	var proxy any
	list, _ := doc["outbounds"].([]any)
	for _, v := range list {
		if m, ok := v.(map[string]any); ok && m["tag"] == delayTag {
			proxy = m
		}
	}
	if proxy == nil {
		return nil, fmt.Errorf("config has no %q outbound", delayTag)
	}
	doc["outbounds"] = []any{proxy}
	delete(doc, "routing")
	// No access log: its "accepted" lines would pass for the failure reason.
	doc["log"] = map[string]any{"loglevel": "warning", "access": "none"}
	return json.Marshal(doc)
}

func (s *supervisor) delayViaXray(args delayArgs) (*delayResult, error) {
	core := xrayCore{}
	bin, err := core.Locate()
	if err != nil {
		return nil, err
	}
	cfg, err := xrayTesterConfig(args.Config)
	if err != nil {
		return nil, fmt.Errorf("delay: %w", err)
	}
	port, err := freePort()
	if err != nil {
		return nil, fmt.Errorf("delay: pick port: %w", err)
	}
	if cfg, err = core.InjectPort(cfg, port); err != nil {
		return nil, fmt.Errorf("delay: %w", err)
	}
	// Through the broker's gateway under mode 3, as the sing-box tester does.
	if gw, ok := s.tunGateway(); ok {
		if through, err := core.InjectGatewayDetour(cfg, gw); err == nil {
			cfg = through
		}
	} else {
		iface := s.boundInterface()
		if iface != "" {
			if bound, err := core.InjectBindInterface(cfg, iface); err == nil {
				cfg = bound
			}
		}
		if p, ok := any(core).(serverAddressPinner); ok {
			if pinned, err := p.PinServerAddresses(cfg, iface, s.helperLog); err == nil {
				cfg = pinned
			}
		}
	}

	delaySlots <- struct{}{}
	defer func() { <-delaySlots }()

	dir := filepath.Join(os.TempDir(), "noctis", "delay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "tester-*.json")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(cfg)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}

	timeout := delayTimeout(args.TimeoutMs)
	ctx, cancel := context.WithTimeout(context.Background(), delayReadyTimeout+timeout+2*time.Second)
	defer cancel()
	tail := newLineTail(startTailLines)
	cmd := exec.CommandContext(ctx, bin, core.RunArgs(f.Name(), "")...)
	cmd.Stdout, cmd.Stderr = &tailWriter{tail: tail}, &tailWriter{tail: tail}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn xray: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		_ = cmd.Process.Kill()
		<-exited
	}()

	if err := waitReady(port, delayReadyTimeout, exited); err != nil {
		if errors.Is(err, errCoreExited) {
			return nil, fmt.Errorf("delay: xray exited: %s", orNoOutput(failureLine(tail.lines())))
		}
		return nil, fmt.Errorf("delay: xray tester not ready: %w", err)
	}

	target := args.URL
	if target == "" {
		target = delayDefaultURL
	}
	proxyAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return socks5Dial(ctx, proxyAddr, addr)
			},
			DisableKeepAlives: true,
		},
		// The first answer is the reading; a redirect would time a second trip.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		msg := err.Error()
		if line := failureLine(tail.lines()); line != "" {
			msg += ": " + line
		}
		return nil, fmt.Errorf("delay: %s", msg)
	}
	resp.Body.Close()
	ms := time.Since(start).Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return &delayResult{MS: ms}, nil
}
