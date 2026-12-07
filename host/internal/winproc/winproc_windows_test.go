package winproc

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOwnCommandLineAndImage(t *testing.T) {
	line, err := CommandLine(os.Getpid())
	if err != nil || !strings.Contains(line, "-test.") {
		t.Fatalf("command line %q err %v", line, err)
	}
	image, err := ImagePath(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(image, exe) {
		t.Fatalf("image %q, executable %q", image, exe)
	}
}

func TestExitedProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := CommandLine(cmd.Process.Pid); err == nil {
		t.Fatal("read the command line of an exited process")
	}
	if _, err := ImagePath(cmd.Process.Pid); err == nil {
		t.Fatal("read the image of an exited process")
	}
}
