package winjob

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The helper roles of TestBreakawayLeavesTheJob, chosen by the environment.
const roleEnv = "NOCTIS_WINJOB_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case "sleeper":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "launcher":
		os.Exit(launcher())
	}
	os.Exit(m.Run())
}

// launcher waits until its parent has put it in a job, then starts two
// sleepers, one of them asking to break away, prints both PIDs and exits.
func launcher() int {
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		fmt.Fprintln(os.Stderr, "launcher: no go-ahead:", err)
		return 2
	}
	start := func(flags uint32) (int, error) {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), roleEnv+"=sleeper")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		return cmd.Process.Pid, nil
	}
	away, err := start(windows.CREATE_BREAKAWAY_FROM_JOB)
	if err != nil {
		fmt.Fprintln(os.Stderr, "launcher: breakaway start:", err)
		return 3
	}
	inside, err := start(0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "launcher: start:", err)
		return 4
	}
	fmt.Printf("%d %d\n", away, inside)
	return 0
}

// exitsWithin reports whether pid ends within d; a PID that cannot be opened
// has already ended.
func exitsWithin(t *testing.T, pid int, d time.Duration) bool {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, uint32(d.Milliseconds()))
	if err != nil {
		t.Fatal(err)
	}
	return event == windows.WAIT_OBJECT_0
}

func kill(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

// startLauncher starts the launcher, puts it in a job made by adopt and lets
// it go; it returns the PIDs of its breakaway and its contained sleeper.
func startLauncher(t *testing.T, adopt func(int) (*Job, error)) (away, inside int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"=launcher")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	job, err := adopt(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	t.Cleanup(job.Close)
	if _, err := stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if err := cmd.Wait(); err != nil {
		t.Fatalf("launcher: %v\n%s", err, stderr.String())
	}
	fields := strings.Fields(line)
	if len(fields) != 2 {
		t.Fatalf("launcher printed %q", line)
	}
	away, _ = strconv.Atoi(fields[0])
	inside, _ = strconv.Atoi(fields[1])
	t.Cleanup(func() { kill(away); kill(inside) })
	return away, inside
}

// A process created with CREATE_BREAKAWAY_FROM_JOB leaves a job adopted with
// AdoptBreakaway, as a process that calls setsid leaves its group on unix, and
// survives the job's close; the rest of the tree is ended with it.
func TestBreakawayLeavesTheJob(t *testing.T) {
	away, inside := startLauncher(t, AdoptBreakaway)
	// The launcher has exited, so Adopt's watcher closes the job.
	if !exitsWithin(t, inside, 5*time.Second) {
		t.Fatal("the contained sleeper outlived the job")
	}
	if exitsWithin(t, away, time.Second) {
		t.Fatal("the sleeper that broke away was ended with the job")
	}
}

// A job made by Adopt allows no breakaway: the launcher cannot create such a
// process, and nothing it starts outlives it.
func TestAdoptAllowsNoBreakaway(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"=launcher")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	job, err := Adopt(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	_, _ = stdin.Write([]byte("go\n"))
	err = cmd.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Fatalf("launcher = %v, want the breakaway start refused (exit 3)", err)
	}
}
