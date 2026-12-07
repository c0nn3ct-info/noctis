package systemproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode"
)

const (
	winDirect uint32 = 1 << iota
	winProxy
	winAutoURL
	winAutoDetect
)

type wininetRaw struct {
	Flags  uint32 `json:"flags"`
	Server string `json:"server"`
	Bypass string `json:"bypass"`
	URL    string `json:"url"`
}

type wininetAPI interface {
	query(conn string) (wininetRaw, error)
	set(conn string, raw wininetRaw) error
	notify() error
	connections() ([]string, error)
}

type windowsBackend struct{ api wininetAPI }

func (w *windowsBackend) Capabilities(ctx context.Context) Capabilities {
	c := Capabilities{Backend: "wininet", Scope: "this Windows user (Internet Options)", PerUser: true}
	if _, err := w.read(ctx, ""); err != nil {
		c.Reason = err.Error()
	} else {
		c.Supported = true
	}
	return c
}

func (w *windowsBackend) ReadBaseline(ctx context.Context) (*Baseline, error) {
	lan, err := w.read(ctx, "")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	conns, enumErr := w.api.connections()
	if err != nil {
		return nil, errors.Join(err, enumErr)
	}
	base := &Baseline{Services: []Service{lan}}
	if enumErr != nil {
		return base, nil
	}
	seen := map[string]bool{"": true}
	for _, conn := range conns {
		key := strings.ToLower(conn)
		if seen[key] {
			continue
		}
		seen[key] = true
		s, err := w.read(ctx, conn)
		if err != nil {
			return nil, err
		}
		base.Services = append(base.Services, s)
	}
	return base, nil
}

const rasPrefix = "RAS: "

func (w *windowsBackend) ReadService(ctx context.Context, name string) (Service, error) {
	if name == "LAN" {
		return w.read(ctx, "")
	}
	conn, ok := strings.CutPrefix(name, rasPrefix)
	if !ok || conn == "" {
		return Service{}, fmt.Errorf("unknown WinINet service %q", name)
	}
	return w.read(ctx, conn)
}

func (w *windowsBackend) read(ctx context.Context, conn string) (Service, error) {
	if err := ctx.Err(); err != nil {
		return Service{}, err
	}
	raw, err := w.api.query(conn)
	if err != nil {
		return Service{}, fmt.Errorf("read WinINet connection %q: %w", conn, err)
	}
	native, err := json.Marshal(raw)
	if err != nil {
		return Service{}, err
	}
	s := Service{Name: "LAN", ID: conn, Native: string(native), PACURL: raw.URL, PACEnabled: raw.Flags&winAutoURL != 0, AutoDiscovery: raw.Flags&winAutoDetect != 0}
	if conn != "" {
		s.Name = rasPrefix + conn
	}
	for item := range strings.SplitSeq(raw.Bypass, ";") {
		if v := strings.TrimSpace(item); v != "" {
			s.Bypass = append(s.Bypass, v)
		}
	}
	for _, item := range strings.FieldsFunc(raw.Server, func(r rune) bool { return r == ';' || unicode.IsSpace(r) }) {
		proto, addr, mapped := strings.Cut(item, "=")
		if !mapped {
			addr = item
			proto = ""
		}
		host, port, err := net.SplitHostPort(addr)
		n, portErr := strconv.Atoi(port)
		if host == "" || err != nil || portErr != nil || n < 1 || n > 65535 {
			continue
		}
		proxy := Proxy{Server: host, Port: n, Enabled: raw.Flags&winProxy != 0}
		switch strings.ToLower(proto) {
		case "":
			if !mapped {
				s.Web, s.SecureWeb = proxy, proxy
			}
		case "http":
			s.Web = proxy
		case "https":
			s.SecureWeb = proxy
		case "socks":
			s.SOCKS = proxy
		}
	}
	return s, nil
}

func (w *windowsBackend) Desired(base *Baseline, intent Intent) []Service {
	proxy := Proxy{Server: intent.HTTPHost, Port: intent.HTTPPort, Enabled: true}
	add := append([]string{"<local>", "localhost", "127.*", "[::1]"}, intent.ExtraBypass...)
	var desired []Service
	for _, s := range base.Services {
		next := Service{Name: s.Name, ID: s.ID, Web: proxy, SecureWeb: proxy}
		seen := map[string]bool{}
		for _, list := range [][]string{s.Bypass, add} {
			for _, value := range list {
				value = strings.TrimSpace(value)
				key := strings.ToLower(value)
				if value != "" && !seen[key] {
					seen[key] = true
					next.Bypass = append(next.Bypass, value)
				}
			}
		}
		desired = append(desired, next)
	}
	return desired
}

func renderWininet(s Service) wininetRaw {
	raw := wininetRaw{Flags: winDirect, Bypass: strings.Join(s.Bypass, ";"), URL: s.PACURL}
	if s.PACEnabled {
		raw.Flags |= winAutoURL
	}
	if s.AutoDiscovery {
		raw.Flags |= winAutoDetect
	}
	var servers []string
	for _, entry := range []struct {
		proto string
		proxy Proxy
	}{{"http", s.Web}, {"https", s.SecureWeb}, {"socks", s.SOCKS}} {
		if entry.proxy.Enabled {
			raw.Flags |= winProxy
		}
		if entry.proxy.Server != "" {
			servers = append(servers, entry.proto+"="+net.JoinHostPort(entry.proxy.Server, strconv.Itoa(entry.proxy.Port)))
		}
	}
	raw.Server = strings.Join(servers, ";")
	return raw
}

func (w *windowsBackend) ApplyService(ctx context.Context, want Service) (Service, error) {
	return w.write(ctx, want.ID, renderWininet(want))
}

func (w *windowsBackend) RestoreService(ctx context.Context, want Service) (Service, error) {
	if want.Native == "" {
		return w.ApplyService(ctx, want)
	}
	var raw wininetRaw
	if err := json.Unmarshal([]byte(want.Native), &raw); err != nil {
		return Service{}, fmt.Errorf("decode WinINet settings: %w", err)
	}
	return w.write(ctx, want.ID, raw)
}

func (w *windowsBackend) write(ctx context.Context, conn string, raw wininetRaw) (Service, error) {
	if err := ctx.Err(); err != nil {
		return Service{}, err
	}
	if err := w.api.set(conn, raw); err != nil {
		return Service{}, fmt.Errorf("set WinINet connection %q: %w", conn, err)
	}
	if err := w.api.notify(); err != nil {
		return Service{}, err
	}
	return w.read(ctx, conn)
}
