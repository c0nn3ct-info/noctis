package tun

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The real sweep seams, on processes this test owns: ps lists this process in
// the shape orphans reads, pidAlive sees it, and killPid ends a child.
func TestSweepSeamsOnRealProcesses(t *testing.T) {
	out, _, err := psRunner()(context.Background(), "", "-axww", "-o", "pid=,uid=,command=")
	if err != nil {
		t.Fatal(err)
	}
	me := strconv.Itoa(os.Getpid())
	found := false
	for _, l := range strings.Split(out, "\n") {
		pid, rest := cutField(l)
		uid, _ := cutField(rest)
		if pid == me && uid == strconv.Itoa(os.Getuid()) {
			found = true
		}
	}
	if !found {
		t.Fatalf("ps did not list this process (%s) with its uid", me)
	}
	if !pidAlive(os.Getpid()) {
		t.Fatal("this process reads as gone")
	}
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	killPid(child.Process.Pid)
	_ = child.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for pidAlive(child.Process.Pid) {
		if time.Now().After(deadline) {
			t.Fatal("a killed child still reads as alive")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
