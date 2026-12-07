//go:build !windows

package main

import (
	"errors"
	"os"
)

// systemElevation has no UAC to ask off Windows; the install there goes
// through sudo and never reaches it.
type systemElevation struct{}

var errNoUAC = errors.New("there is no UAC on this system")

func (systemElevation) Elevated() (bool, error)                { return false, errNoUAC }
func (systemElevation) UserSID() (string, error)               { return "", errNoUAC }
func (systemElevation) RunAs(string, []string) (uint32, error) { return 0, errNoUAC }

// logFinalPath is the log file's name: off Windows nothing elevates with it.
func logFinalPath(f *os.File) (string, error) { return f.Name(), nil }
