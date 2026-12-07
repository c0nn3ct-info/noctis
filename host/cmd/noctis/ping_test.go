package main

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestPingReachableAndClosed(t *testing.T) {
	sandbox(t)
	// A real listener answers; a closed port does not.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	openPort := l.Addr().(*net.TCPAddr).Port

	exec(t, "add", fmt.Sprintf("ss://aes-256-gcm:pw@127.0.0.1:%d#Open", openPort))
	exec(t, "add", "ss://aes-256-gcm:pw@127.0.0.1:1#Closed")

	out, _, code := exec(t, "ping", "--timeout", "2s")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !strings.Contains(out, "Open") || !strings.Contains(out, "ms") {
		t.Errorf("no latency for the open port:\n%s", out)
	}
	if !strings.Contains(out, "Closed") {
		t.Errorf("closed server missing:\n%s", out)
	}
}

func TestPingJSON(t *testing.T) {
	sandbox(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	exec(t, "add", fmt.Sprintf("ss://aes-256-gcm:pw@127.0.0.1:%d#Open", l.Addr().(*net.TCPAddr).Port))
	out, _, code := exec(t, "ping", "--json", "--timeout", "2s")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var results []map[string]any
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if len(results) != 1 || results[0]["ok"] != true {
		t.Errorf("json = %v", results)
	}
}

func TestPingEmpty(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "ping")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "No servers to ping") {
		t.Errorf("empty: %q", out)
	}
}

func TestPingByRef(t *testing.T) {
	sandbox(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	exec(t, "add", fmt.Sprintf("ss://aes-256-gcm:pw@127.0.0.1:%d#Open", l.Addr().(*net.TCPAddr).Port))
	// A bad ref is exit 1.
	if _, _, code := exec(t, "ping", "ghost"); code != exitError {
		t.Errorf("bad ref exit %d", code)
	}
	// A good ref pings just it.
	out, _, code := exec(t, "ping", "--timeout", "2s", "Open")
	if code != exitOK || !strings.Contains(out, "Open") {
		t.Errorf("by ref: exit %d, %s", code, out)
	}
}

func TestPingUsageAndWriteErrors(t *testing.T) {
	sandbox(t)
	if _, _, code := exec(t, "ping", "--nope"); code != exitUsage {
		t.Errorf("bad flag exit %d", code)
	}
	// A dead stdout on the empty-library line.
	var errw strings.Builder
	if code := run([]string{"ping"}, failWriter{}, &errw); code != exitError {
		t.Errorf("empty write: exit %d", code)
	}
	// A dead stdout on the results table.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	exec(t, "add", fmt.Sprintf("ss://aes-256-gcm:pw@127.0.0.1:%d#Open", l.Addr().(*net.TCPAddr).Port))
	if code := run([]string{"ping", "--timeout", "2s"}, failWriter{}, &errw); code != exitError {
		t.Errorf("table write: exit %d", code)
	}
}
