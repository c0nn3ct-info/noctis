package service

import (
	"fmt"
	"os/exec"
	"strings"
)

// System runs a command and returns its standard output. A failure carries
// what the command said, so an error names its cause.
type System interface {
	Run(name string, args ...string) ([]byte, error)
}

// ExecSystem is the real machine.
type ExecSystem struct{}

func (ExecSystem) Run(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
