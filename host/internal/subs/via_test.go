package subs

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// socksServer is a SOCKS5 listener that connects every request to target and
// reports the address it was asked for.
func socksServer(t *testing.T, target string) (addr string, asked <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	names := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				hello := make([]byte, 2)
				if _, err := io.ReadFull(c, hello); err != nil {
					return
				}
				_, _ = io.ReadFull(c, make([]byte, hello[1]))
				_, _ = c.Write([]byte{5, 0})
				req := make([]byte, 5)
				if _, err := io.ReadFull(c, req); err != nil || req[3] != 3 {
					// Anything but a name means it was looked up on this side.
					names <- "not a name"
					return
				}
				rest := make([]byte, int(req[4])+2)
				if _, err := io.ReadFull(c, rest); err != nil {
					return
				}
				name, port := rest[:req[4]], binary.BigEndian.Uint16(rest[req[4]:])
				names <- net.JoinHostPort(string(name), strconv.Itoa(int(port)))
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				go func() { _, _ = io.Copy(up, c) }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	return l.Addr().String(), names
}

// The panel's name goes to the core as a name: where a panel is blocked, the
// lookup on this machine is usually what is blocked first.
func TestFetchViaASession(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(linkNL)) })
	u, _ := url.Parse(srv.URL)
	socks, asked := socksServer(t, u.Host)
	res, err := NewClientVia(socks).Fetch(context.Background(), "http://panel.invalid/sub/secret", Headers{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(res.Payload.Servers) != 1 {
		t.Errorf("payload = %+v", res.Payload)
	}
	if got := <-asked; got != "panel.invalid:80" {
		t.Errorf("the core was asked for %q", got)
	}
}
