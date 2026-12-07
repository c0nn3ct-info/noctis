package main

import (
	"io"
	"net"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestNotifyReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sd_notify is systemd's; the SCM's status is tested in winservice_windows_test.go")
	}
	// Keep the socket name within sockaddr_un even under a long TMPDIR.
	t.Chdir(t.TempDir())
	const path = "notify.sock"
	socket, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	t.Setenv("NOTIFY_SOCKET", path)
	if err := notifyReady(); err != nil {
		t.Fatal(err)
	}
	if err := socket.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [64]byte
	n, _, err := socket.ReadFrom(buf[:])
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Fatalf("received %q, err %v", buf[:n], err)
	}
}

func TestNotifyReadyUnset(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	if err := os.Unsetenv("NOTIFY_SOCKET"); err != nil {
		t.Fatal(err)
	}
	realDial := notifyDial
	t.Cleanup(func() { notifyDial = realDial })
	notifyDial = func(network, address string) (net.Conn, error) {
		t.Fatalf("unexpected dial of %q %q", network, address)
		return nil, nil
	}
	if err := notifyReady(); err != nil {
		t.Fatal(err)
	}
}

func TestReadinessSendsOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sd_notify is systemd's; the SCM's status is tested in winservice_windows_test.go")
	}
	t.Chdir(t.TempDir())
	const path = "notify.sock"
	socket, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	t.Setenv("NOTIFY_SOCKET", path)
	rd := &readiness{out: io.Discard}
	rd.ready()
	rd.ready()
	var buf [64]byte
	if err := socket.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	n, _, err := socket.ReadFrom(buf[:])
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Fatalf("received %q, err %v", buf[:n], err)
	}
	if err := socket.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := socket.ReadFrom(buf[:]); err == nil {
		t.Fatalf("second datagram %q", buf[:n])
	}
}
