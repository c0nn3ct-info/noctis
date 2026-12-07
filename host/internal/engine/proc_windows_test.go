package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsJobKillsTree(t *testing.T) {
	for _, graceful := range []bool{false, true} {
		t.Run(fmt.Sprintf("parent exits cleanly=%t", graceful), func(t *testing.T) {
			cmd, stdin, out := startProcessHelper(t, "tree")
			s := &Session{cmd: cmd}
			release := s.adoptChild(cmd)
			t.Cleanup(release)
			if s.job == nil {
				t.Fatal("helper was not adopted")
			}
			if _, err := fmt.Fprintln(stdin, "spawn"); err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(readProcessHelper(t, out))
			if err != nil {
				t.Fatal(err)
			}
			h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = windows.TerminateProcess(h, 1)
				_ = windows.CloseHandle(h)
			})
			if graceful {
				if _, err := fmt.Fprintln(stdin, "exit"); err != nil {
					t.Fatal(err)
				}
			} else if err := s.killChild(); err != nil {
				t.Fatal(err)
			}
			if err := waitProcessHelper(t, cmd); graceful && err != nil {
				t.Fatalf("helper did not exit cleanly: %v", err)
			} else if !graceful {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 {
					t.Fatalf("helper exit = %v, want status 1", err)
				}
			}
			if result, err := windows.WaitForSingleObject(h, 5000); err != nil || result != windows.WAIT_OBJECT_0 {
				t.Fatalf("grandchild survived: %v, %v", result, err)
			}
		})
	}
}

func TestWindowsCtrlBreak(t *testing.T) {
	// An isolated console works even when the test runner has no console.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsProcessHelper$")
	cmd.Env = append(os.Environ(), "NOCTIS_ENGINE_PROCESS_HELPER=console")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("CTRL_BREAK test in new console: %v\n%s", err, out)
	}
}

func startProcessHelper(t *testing.T, mode string) (*exec.Cmd, *os.File, *bufio.Reader) {
	t.Helper()
	stdin, send, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = send.Close() })
	receive, stdout, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = receive.Close(); _ = stdout.Close() })
	reader := bufio.NewReader(receive)
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessHelper$")
	cmd.Env = append(os.Environ(), "NOCTIS_ENGINE_PROCESS_HELPER="+mode)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, os.Stderr
	containChild(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	_ = stdin.Close()
	_ = stdout.Close()
	return cmd, send, reader
}

func readProcessHelper(t *testing.T, out *bufio.Reader) string {
	t.Helper()
	line := make(chan string, 1)
	go func() {
		s, _, _ := out.ReadLine()
		line <- string(s)
	}()
	select {
	case s := <-line:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not report readiness")
		return ""
	}
}

func waitProcessHelper(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("helper did not exit within 5 seconds")
		return nil
	}
}

func TestWindowsProcessHelper(t *testing.T) {
	switch os.Getenv("NOCTIS_ENGINE_PROCESS_HELPER") {
	case "console":
		cmd, _, out := startProcessHelper(t, "interrupt")
		if got := readProcessHelper(t, out); got != "ready" {
			t.Fatalf("helper readiness = %q", got)
		}
		if err := terminateChild(cmd); err != nil {
			t.Fatal(err)
		}
		if err := waitProcessHelper(t, cmd); err != nil {
			t.Fatalf("CTRL_BREAK did not cause a clean exit: %v", err)
		}
	case "interrupt":
		interrupt := make(chan os.Signal, 1)
		signal.Notify(interrupt, os.Interrupt)
		defer signal.Stop(interrupt)
		fmt.Println("ready")
		select {
		case <-interrupt:
			os.Exit(0)
		case <-time.After(10 * time.Second):
			t.Fatal("no os.Interrupt received")
		}
	case "tree":
		input := bufio.NewScanner(os.Stdin)
		if !input.Scan() || input.Text() != "spawn" {
			t.Fatal("missing spawn request")
		}
		child := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessHelper$")
		child.Env = append(os.Environ(), "NOCTIS_ENGINE_PROCESS_HELPER=grandchild")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(child.Process.Pid)
		if input.Scan() && input.Text() == "exit" {
			os.Exit(0)
		}
	case "grandchild":
		time.Sleep(30 * time.Second)
	}
}
