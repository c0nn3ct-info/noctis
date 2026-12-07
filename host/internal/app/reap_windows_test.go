package app

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsCommandMentions(t *testing.T) {
	const token = "noctis-session-9aeca67d-テスト"
	for _, arg := range []string{token, "another-session"} {
		t.Run(arg, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsReapHelper$", "--", arg)
			cmd.Env = append(os.Environ(), "NOCTIS_REAP_HELPER=1")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			})
			pid := cmd.Process.Pid
			if got := commandMentions(pid, token); got != (arg == token) {
				t.Errorf("commandMentions(%q) = %t for helper arg %q", token, got, arg)
			}
			h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			if err := killProcessGroup(pid); err != nil {
				t.Fatal(err)
			}
			if result, err := windows.WaitForSingleObject(h, 5000); err != nil || result != windows.WAIT_OBJECT_0 {
				t.Fatalf("helper did not exit: %v, %v", result, err)
			}
		})
	}
}

func TestWindowsReapHelper(t *testing.T) {
	if os.Getenv("NOCTIS_REAP_HELPER") == "1" {
		time.Sleep(30 * time.Second)
	}
}
