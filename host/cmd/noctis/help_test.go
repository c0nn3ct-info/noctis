package main

import (
	"strings"
	"testing"
)

// The top-level help promises `noctis <command> --help`; every command must keep
// that promise: its own usage on stdout, exit 0, nothing on stderr.
func TestEveryCommandHasHelp(t *testing.T) {
	isolateHome(t)
	for _, c := range commands() {
		for _, flag := range []string{"--help", "-h"} {
			out, errOut, code := exec(t, c.name, flag)
			if code != exitOK {
				t.Errorf("%s %s: exit %d, stderr %q", c.name, flag, code, errOut)
				continue
			}
			if errOut != "" {
				t.Errorf("%s %s: stderr %q", c.name, flag, errOut)
			}
			if !strings.Contains(out, "noctis "+c.name) {
				t.Errorf("%s %s: usage does not name the command:\n%s", c.name, flag, out)
			}
			if strings.Contains(out, "[cli.") || strings.Contains(out, "[cmd.") {
				t.Errorf("%s %s: unresolved catalog key:\n%s", c.name, flag, out)
			}
		}
	}
}

func TestCommandHelpListsItsOptions(t *testing.T) {
	isolateHome(t)
	out, _, code := exec(t, "up", "--help")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"Usage:", "noctis up", "Options:", "--system", "--json"} {
		if !strings.Contains(out, want) {
			t.Errorf("up --help is missing %q:\n%s", want, out)
		}
	}
	// --locale is an internal switch with no description; it stays off the screen.
	if strings.Contains(out, "--locale") {
		t.Errorf("up --help shows --locale:\n%s", out)
	}
}

func TestVerbHelp(t *testing.T) {
	isolateHome(t)
	out, errOut, code := exec(t, "service", "install", "--help")
	if code != exitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "noctis service install") {
		t.Errorf("verb help does not name the verb:\n%s", out)
	}
}

func TestHelpCommand(t *testing.T) {
	isolateHome(t)
	want, _, _ := exec(t, "up", "--help")
	got, errOut, code := exec(t, "help", "up")
	if code != exitOK || errOut != "" || got != want {
		t.Errorf("help up: exit %d, stderr %q\ngot:\n%s\nwant:\n%s", code, errOut, got, want)
	}
	got, _, code = exec(t, "help", "service", "install")
	if code != exitOK || !strings.Contains(got, "noctis service install") {
		t.Errorf("help service install: exit %d\n%s", code, got)
	}
	got, _, code = exec(t, "help")
	if code != exitOK || !strings.Contains(got, "Commands:") {
		t.Errorf("help: exit %d\n%s", code, got)
	}
	_, errOut, code = exec(t, "help", "nosuch")
	if code != exitUsage || !strings.Contains(errOut, "nosuch") {
		t.Errorf("help nosuch: exit %d, stderr %q", code, errOut)
	}
}

// Help must not need a data directory: it is read before anything is set up.
func isolateHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
}

// `noctis help <command> …` must never run the command: `help add <link>` would
// store it, `help run cmd` would start a core.
func TestHelpRunsNothing(t *testing.T) {
	isolateHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_DATA_HOME", home)
	link := "vless://c2892218-e891-45c7-83d4-4acb0c0b5e0f@192.0.2.1:443?encryption=none&type=tcp#x"
	for _, args := range [][]string{{"help", "add", link}, {"help", "run", "echo"}, {"help", "ping", "x"}} {
		out, errOut, code := exec(t, args...)
		if code != exitOK || !strings.Contains(out, "noctis "+args[1]) || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q\n%s", args, code, errOut, out)
		}
	}
	if out, _, _ := exec(t, "ls"); strings.Contains(out, "192.0.2.1") {
		t.Errorf("help add stored the link:\n%s", out)
	}
	if _, errOut, code := exec(t, "help", "up", "a", "b"); code != exitUsage || !strings.Contains(errOut, "b") {
		t.Errorf("help with extra arguments: exit %d, %q", code, errOut)
	}
	for _, args := range [][]string{{"help", "help"}, {"help", "--help"}} {
		if out, _, code := exec(t, args...); code != exitOK || !strings.Contains(out, "Commands:") {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	if out, _, code := exec(t, "help", "service"); code != exitOK || !strings.Contains(out, "noctis service") {
		t.Errorf("help service: exit %d\n%s", code, out)
	}
}

// --help after a positional argument is still a request for help, and runs
// nothing; after a `--` it is an argument, and run hands it to its command.
func TestHelpAfterArguments(t *testing.T) {
	isolateHome(t)
	for _, args := range [][]string{{"up", "x", "--help"}, {"parse", "vless://x", "-h"}, {"rename", "a", "b", "--help"}} {
		out, errOut, code := exec(t, args...)
		if code != exitOK || errOut != "" || !strings.Contains(out, "noctis "+args[0]) {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if !askedForHelp([]string{"x", "--help"}, []string{"x", "--help"}) {
		t.Error("help after a positional")
	}
	if askedForHelp([]string{"--", "curl", "--help"}, []string{"curl", "--help"}) {
		t.Error("help after a -- that ended the flags")
	}
	if askedForHelp([]string{"x", "--", "--help"}, []string{"x", "--", "--help"}) {
		t.Error("help after a -- among the arguments")
	}
	out, _, _ := exec(t, "run", "--", "curl", "--help")
	if strings.Contains(out, "Usage:") {
		t.Errorf("run -- cmd --help printed noctis' help:\n%s", out)
	}
}
