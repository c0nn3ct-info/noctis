package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
)

// The --log channel of a UAC run (reviews C2, B6). The broker elevated through
// UAC has a console nobody sees, so the CLI makes a file in its own temp
// folder, writes a fresh random token as its first line and names both here.
// The broker's arguments are the user's to choose, and the path is the user's
// to change while the prompt is open, so nothing is written until the handle
// this process opened shows it is that file: not a link, a plain file with one
// name, owned by the --owner user, at the very path named (a junction in a
// parent folder resolves elsewhere), and starting with the token. Anything
// else is refused and the broker runs without a log; the CLI then says the
// output is unavailable and gives the exit code.

// logFacts is what an opened --log file's handle says about itself.
type logFacts struct {
	Reparse bool   // the object opened is itself a link (a reparse point, a symlink)
	Regular bool   // a plain file, not a directory, pipe or device
	Links   uint64 // the names the file has
	Owner   string // its owner: a SID on Windows, a uid elsewhere
	// Path is where the handle resolves to, every link on the way followed;
	// "" where the OS cannot say (macOS), which leaves the other checks.
	Path      string
	FirstLine string // the file's first line, read through the same handle
}

// Seams over the OS: the full path a --log argument names, in the form the
// handle reports (long names on Windows), and opening it for read and append
// without following a link in its last component.
var (
	logPathOf     = expectedLogPath
	openLogHandle = openLogFile
)

// logTokenSyntax is the CLI's token: 32 random bytes in lowercase hex.
var logTokenSyntax = regexp.MustCompile(`^[0-9a-f]{64}$`)

// checkLogArgs refuses a --log without the token and the owner it is checked
// against, before anything is opened.
func checkLogArgs(path, token, owner string) error {
	switch {
	case token == "":
		return errors.New("--log needs --log-token, the token the CLI wrote into it")
	case !logTokenSyntax.MatchString(token):
		return errors.New("--log-token is not 64 lowercase hex digits")
	case owner == "":
		return errors.New("--log needs --owner, the user whose file it is")
	case path == "":
		return errors.New("--log names no file")
	}
	return nil
}

// openLog opens the CLI's log to append to, or refuses it. It creates
// nothing: the file must be there already.
func openLog(path, token, owner string) (*os.File, error) {
	want, err := logPathOf(path)
	if err != nil {
		return nil, fmt.Errorf("the log file %s: %w", path, err)
	}
	f, facts, err := openLogHandle(want)
	if err != nil {
		return nil, fmt.Errorf("the log file %s: %w", path, err)
	}
	if err := checkLog(facts, want, token, owner, runtime.GOOS == "windows"); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("the log file %s: %w", path, err)
	}
	return f, nil
}

// checkLog is the handle's word against what the CLI said: each failure says
// which check it failed. fold compares paths without case, as Windows does.
func checkLog(fa logFacts, want, token, owner string, fold bool) error {
	switch {
	case fa.Reparse:
		return errors.New("it is a link")
	case !fa.Regular:
		return errors.New("it is not a plain file")
	case fa.Links != 1:
		return fmt.Errorf("it has %d names, not one", fa.Links)
	case fa.Owner != owner:
		return fmt.Errorf("it is owned by %s, not by %s", fa.Owner, owner)
	case fa.Path != "" && !sameLogPath(fa.Path, want, fold):
		return fmt.Errorf("it resolves to %s", fa.Path)
	case fa.FirstLine != token:
		return errors.New("it does not start with this run's token")
	}
	return nil
}

// sameLogPath compares a handle's path with the expected one, the \\?\
// prefix GetFinalPathNameByHandle adds left out.
func sameLogPath(got, want string, fold bool) bool {
	norm := func(p string) string {
		switch {
		case strings.HasPrefix(p, `\\?\UNC\`):
			p = `\\` + p[len(`\\?\UNC\`):]
		case strings.HasPrefix(p, `\\?\`):
			p = p[len(`\\?\`):]
		}
		return p
	}
	got, want = norm(got), norm(want)
	if fold {
		return strings.EqualFold(got, want)
	}
	return got == want
}

// firstLine is the text before the first line break, a CR before it dropped.
func firstLine(b []byte) string {
	s := string(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSuffix(s, "\r")
}

// logHead bounds what is read for the first line: the token and its break.
const logHead = 128
