package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsConsoleExitCode(t *testing.T) {
	const status = 0xc000013a
	if os.Getenv("NOCTIS_CONSOLE_EXIT_HELPER") == "1" {
		os.Exit(status)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsConsoleExitCode$")
	cmd.Env = append(os.Environ(), "NOCTIS_CONSOLE_EXIT_HELPER=1")
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || uint32(exit.ExitCode()) != status {
		t.Fatalf("helper exit = %v, want status %#x", err, status)
	}
	if got := exitCode(err); got != 130 {
		t.Fatalf("exitCode = %d, want 130", got)
	}
}

// A stop request ends the command's job at once, within a second, and
// generates no console event: Ctrl+C to group 0 would reach every process on
// the console, the batch script that ran noctis and sibling sessions among
// them. The sender runs in a console of its own and listens for Ctrl+C there,
// so a regression shows as an interrupt it received, not as a dead runner.
func TestStopRequestEndsTheJob(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	helper := func(role string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStopRequestEndsTheJob$")
		cmd.Env = append(os.Environ(), "NOCTIS_STOP_HELPER="+role)
		return cmd
	}
	switch os.Getenv("NOCTIS_STOP_HELPER") {
	case "child":
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, os.Interrupt)
		defer signal.Stop(interrupts)
		fmt.Println("ready")
		select {
		case <-interrupts:
			fmt.Println("interrupted")
		case <-ctx.Done():
		}
	case "sender":
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, os.Interrupt)
		defer signal.Stop(interrupts)
		child := helper("child")
		stdout, err := child.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		job, release := adoptGroup(child)
		defer release()
		if job == nil {
			t.Fatal("the command has no job")
		}
		out := bufio.NewReader(stdout)
		line, err := out.ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "ready" {
			t.Fatalf("child readiness: %q, %v", line, err)
		}
		start := time.Now()
		if !requestGroupInterrupt(child, job) {
			t.Fatal("the request did not end the command")
		}
		rest, _ := io.ReadAll(out)
		err = child.Wait()
		if took := time.Since(start); took > time.Second {
			t.Errorf("the command took %v to end", took)
		}
		if code := exitCode(err); code != 1 {
			t.Errorf("exit = %d (%v), want 1, a killed command's", code, err)
		}
		if strings.Contains(string(rest), "interrupted") {
			t.Error("the command received a console interrupt")
		}
		select {
		case <-interrupts:
			t.Error("the console received Ctrl+C")
		case <-time.After(500 * time.Millisecond):
		}
	default:
		sender := helper("sender")
		sender.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
		if output, err := sender.CombinedOutput(); err != nil {
			t.Fatalf("sender: %v\n%s", err, output)
		}
	}
}
