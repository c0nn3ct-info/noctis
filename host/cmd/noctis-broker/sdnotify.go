package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"sync"
)

var notifyDial = net.Dial

// notifyReady says the service is ready: READY=1 to systemd, and under
// Windows' SCM the Running status (winservice_windows.go swaps it in).
var notifyReady = notifySystemd

func notifySystemd() error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	if path[0] == '@' {
		path = "\x00" + path[1:]
	}
	conn, err := notifyDial("unixgram", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte("READY=1"))
	return err
}

// readiness sends READY=1 at most once per process and logs a failed send.
type readiness struct {
	once sync.Once
	out  io.Writer
}

func (r *readiness) ready() {
	r.once.Do(func() {
		if err := notifyReady(); err != nil {
			fmt.Fprintf(r.out, "readiness notification failed: %v\n", err)
		}
	})
}
