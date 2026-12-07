package service

import (
	"errors"
	"strings"
)

// fakeSystem answers commands from a table keyed by the whole command line and
// records every call, so a test can assert the exact argv a step ran.
type fakeSystem struct {
	answers map[string]answer
	// handle, when set, is asked first; ok=false falls through to answers.
	handle func(argv []string) (out string, err error, ok bool)
	calls  [][]string
}

type answer struct {
	out string
	err error
}

func newFake() *fakeSystem { return &fakeSystem{answers: map[string]answer{}} }

func (f *fakeSystem) on(line, out string, err error) { f.answers[line] = answer{out, err} }

func (f *fakeSystem) Run(name string, args ...string) ([]byte, error) {
	argv := append([]string{name}, args...)
	f.calls = append(f.calls, argv)
	if f.handle != nil {
		if out, err, ok := f.handle(argv); ok {
			return []byte(out), err
		}
	}
	a, ok := f.answers[strings.Join(argv, " ")]
	if !ok {
		return nil, errors.New("unexpected command: " + strings.Join(argv, " "))
	}
	return []byte(a.out), a.err
}

// ran reports whether a call with exactly this argv was made.
func (f *fakeSystem) ran(argv ...string) bool {
	for _, c := range f.calls {
		if strings.Join(c, "\x00") == strings.Join(argv, "\x00") {
			return true
		}
	}
	return false
}

// ranPrefix reports whether any call started with these words.
func (f *fakeSystem) ranPrefix(words ...string) bool {
	for _, c := range f.calls {
		if len(c) >= len(words) && strings.Join(c[:len(words)], "\x00") == strings.Join(words, "\x00") {
			return true
		}
	}
	return false
}

var errNotFound = errors.New("DS Error: -14136 (eDSRecordNotFound)")
