package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// A latency reading for a server only mihomo can run.
//
// AmneziaWG, SSR, Snell, Mieru and OpenVPN have no sing-box outbound, and xray has no
// delay API; mihomo exposes the same Clash API sing-box does. The tester is a
// mihomo instance holding only the server's proxy, with the controller bound to
// loopback, and the reading is the API's delay test: one HTTP request through
// the server, handshake included.

// mihomoTesterConfig keeps only the server's proxy, drops the listener, routing
// and any other proxy, puts mihomo in global mode so nothing consults rules,
// and binds the Clash API the delay is read from.
func mihomoTesterConfig(raw []byte, addr, secret string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("config not yaml: %w", err)
	}
	var proxy any
	list, _ := doc["proxies"].([]any)
	for _, v := range list {
		if m, ok := v.(map[string]any); ok && m["name"] == delayTag {
			proxy = m
		}
	}
	if proxy == nil {
		return nil, fmt.Errorf("config has no %q outbound", delayTag)
	}
	out := map[string]any{
		"log-level":           "warning",
		"mode":                "global",
		"proxies":             []any{proxy},
		"external-controller": addr,
		"secret":              secret,
	}
	return yaml.Marshal(out)
}

func (s *supervisor) delayViaMihomo(args delayArgs) (*delayResult, error) {
	core := mihomoCore{}
	bin, err := core.Locate()
	if err != nil {
		return nil, err
	}
	// The extension sends mihomo's YAML as a JSON string, as it does for start.
	raw, err := decodeConfig(core, args.Config)
	if err != nil {
		return nil, fmt.Errorf("delay: %w", err)
	}
	addr, secret, err := clashAPIParams()
	if err != nil {
		return nil, err
	}
	cfg, err := mihomoTesterConfig(raw, addr, secret)
	if err != nil {
		return nil, fmt.Errorf("delay: %w", err)
	}
	// Through the broker's gateway under mode 3, as the sing-box tester does.
	if gw, ok := s.tunGateway(); ok {
		if through, err := core.InjectGatewayDetour(cfg, gw); err == nil {
			cfg = through
		}
	} else if iface := s.boundInterface(); iface != "" {
		if bound, err := core.InjectBindInterface(cfg, iface); err == nil {
			cfg = bound
		}
	}

	delaySlots <- struct{}{}
	defer func() { <-delaySlots }()

	dir := filepath.Join(os.TempDir(), "noctis", "delay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "tester-*.yaml")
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
	dataDir, err := coreDataDir(core.ID())
	if err != nil {
		return nil, err
	}

	timeout := delayTimeout(args.TimeoutMs)
	ctx, cancel := context.WithTimeout(context.Background(), delayReadyTimeout+timeout+2*time.Second)
	defer cancel()
	tail := newLineTail(startTailLines)
	cmd := exec.CommandContext(ctx, bin, core.RunArgs(f.Name(), dataDir)...)
	cmd.Stdout, cmd.Stderr = &tailWriter{tail: tail}, &tailWriter{tail: tail}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn mihomo: %w", err)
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

	base := "http://" + addr
	if err := waitAPI(ctx, base, secret, exited); err != nil {
		if errors.Is(err, errCoreExited) {
			return nil, fmt.Errorf("delay: mihomo exited: %s", orNoOutput(failureLine(tail.lines())))
		}
		return nil, fmt.Errorf("delay: %w", err)
	}
	// mihomo opens its controller before it has loaded the proxies, so /version
	// answers while /proxies/<name>/delay still returns "resource not found".
	// Wait for the proxy itself: one test request fired at that moment fails.
	if err := waitMihomoProxy(ctx, base, secret, delayTag, exited); err != nil {
		if errors.Is(err, errCoreExited) {
			return nil, fmt.Errorf("delay: mihomo exited: %s", orNoOutput(failureLine(tail.lines())))
		}
		return nil, fmt.Errorf("delay: %w", err)
	}

	target := args.URL
	if target == "" {
		target = delayDefaultURL
	}
	q := url.Values{"url": {target}, "timeout": {fmt.Sprint(timeout.Milliseconds())}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/proxies/"+delayTag+"/delay?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := delayHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("delay: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		Delay   int64  `json:"delay"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("delay: HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || body.Delay <= 0 {
		msg := strings.ToLower(body.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		if line := failureLine(tail.lines()); line != "" && !strings.Contains(msg, "timeout") {
			msg += ": " + line
		}
		return nil, fmt.Errorf("delay: %s", msg)
	}
	return &delayResult{MS: body.Delay}, nil
}

// waitMihomoProxy polls the controller until the named proxy is loaded, the
// process exits, or ctx and delayReadyTimeout run out.
func waitMihomoProxy(ctx context.Context, base, secret, name string, exited <-chan struct{}) error {
	deadline := time.Now().Add(delayReadyTimeout)
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/proxies/"+name, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		if resp, err := delayHTTP.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if !time.Now().Before(deadline) {
			// "tester not ready" is what the extension reads as "no verdict"
			// (DELAY_NO_VERDICT): the core never got as far as the server.
			return fmt.Errorf("tester not ready: proxy %q did not load within %s", name, delayReadyTimeout)
		}
		select {
		case <-exited:
			return errCoreExited
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
