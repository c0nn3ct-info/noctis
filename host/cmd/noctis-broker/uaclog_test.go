package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// trustLogs replaces the OS's handle reader with one that opens the file and
// reports it plain, single-named, owned by owner and at the path named, so a
// test of what is said reaches the file on any host.
func trustLogs(t *testing.T, owner string) {
	t.Helper()
	oldOf, oldOpen := logPathOf, openLogHandle
	t.Cleanup(func() { logPathOf, openLogHandle = oldOf, oldOpen })
	logPathOf = func(p string) (string, error) { return filepath.Clean(p), nil }
	openLogHandle = func(p string) (*os.File, logFacts, error) {
		f, err := os.OpenFile(p, os.O_RDWR|os.O_APPEND, 0)
		if err != nil {
			return nil, logFacts{}, err
		}
		b, _ := os.ReadFile(p)
		return f, logFacts{Regular: true, Links: 1, Owner: owner, Path: p, FirstLine: firstLine(b)}, nil
	}
}

// Each check of the handle refuses on its own (reviews C2, B6).
func TestCheckLogRefusals(t *testing.T) {
	tok := strings.Repeat("0f", 32)
	const sid = "S-1-5-21-1-2-3-1001"
	want := `C:\Users\u\AppData\Local\Temp\noctis-broker-1.log`
	good := logFacts{Regular: true, Links: 1, Owner: sid, Path: `\\?\` + want, FirstLine: tok}
	if err := checkLog(good, want, tok, sid, true); err != nil {
		t.Fatalf("the CLI's own file was refused: %v", err)
	}
	// Windows compares paths without case.
	lower := good
	lower.Path = strings.ToLower(good.Path)
	if err := checkLog(lower, want, tok, sid, true); err != nil {
		t.Errorf("a path in another case was refused: %v", err)
	}
	if err := checkLog(lower, want, tok, sid, false); err == nil {
		t.Error("a case-sensitive system took a path in another case")
	}
	for _, tc := range []struct {
		name string
		edit func(*logFacts)
		want string
	}{
		{"a link", func(f *logFacts) { f.Reparse = true }, "a link"},
		{"a directory or device", func(f *logFacts) { f.Regular = false }, "not a plain file"},
		{"a hard link", func(f *logFacts) { f.Links = 2 }, "2 names"},
		{"another owner", func(f *logFacts) { f.Owner = "S-1-5-32-544" }, "owned by S-1-5-32-544"},
		{"a junction in a parent", func(f *logFacts) { f.Path = `\\?\C:\Windows\System32\noctis-broker-1.log` }, `resolves to \\?\C:\Windows`},
		{"a share", func(f *logFacts) { f.Path = `\\?\UNC\host\share\noctis-broker-1.log` }, "resolves to"},
		{"no token", func(f *logFacts) { f.FirstLine = "" }, "token"},
		{"another run's token", func(f *logFacts) { f.FirstLine = strings.Repeat("1f", 32) }, "token"},
	} {
		fa := good
		tc.edit(&fa)
		if err := checkLog(fa, want, tok, sid, true); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	// macOS cannot say where a handle resolves: the other checks stand.
	unknown := good
	unknown.Path = ""
	if err := checkLog(unknown, want, tok, sid, false); err != nil {
		t.Errorf("an unknown path: %v", err)
	}
}

func TestSameLogPathDropsTheLongPrefix(t *testing.T) {
	if !sameLogPath(`\\?\UNC\h\s\a.log`, `\\h\s\a.log`, true) || !sameLogPath(`\\?\C:\a.log`, `C:\a.log`, true) {
		t.Fatal("the \\\\?\\ forms were not taken for their plain ones")
	}
	if sameLogPath(`\\?\C:\a.log`, `C:\b.log`, true) {
		t.Fatal("two files compared equal")
	}
}

func TestCheckLogArgs(t *testing.T) {
	tok := strings.Repeat("ab", 32)
	if err := checkLogArgs("/l", tok, "501"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][3]string{
		{"/l", "", "501"},
		{"/l", strings.ToUpper(tok), "501"},
		{"/l", tok[:62], "501"},
		{"/l", tok + "\nplanted", "501"},
		{"/l", tok, ""},
	} {
		if checkLogArgs(tc[0], tc[1], tc[2]) == nil {
			t.Errorf("%q passed", tc)
		}
	}
}

// The unix reader, on the file system itself: the CLI's file passes; a
// symlink, a second name, another token and a relative path do not.
func TestOpenLogOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uaclog_windows_test.go")
	}
	tok := strings.Repeat("ab", 32)
	me := strconv.Itoa(os.Getuid())
	dir := t.TempDir()
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r // macOS' temp folder is under a /var link
	}
	p := filepath.Join(dir, "broker.log")
	_ = os.WriteFile(p, []byte(tok+"\n"), 0o600)
	f, err := openLog(p, tok, me)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("said\n")
	_ = f.Close()
	if b, _ := os.ReadFile(p); string(b) != tok+"\nsaid\n" {
		t.Fatalf("log %q", b)
	}
	link := filepath.Join(dir, "link.log")
	_ = os.Symlink(p, link)
	if _, err := openLog(link, tok, me); err == nil || !strings.Contains(err.Error(), "a link") {
		t.Errorf("symlink: %v", err)
	}
	if _, err := openLog(p, strings.Repeat("cd", 32), me); err == nil || !strings.Contains(err.Error(), "token") {
		t.Errorf("other token: %v", err)
	}
	if _, err := openLog(p, tok, "4242"); err == nil || !strings.Contains(err.Error(), "owned by") {
		t.Errorf("other owner: %v", err)
	}
	if _, err := openLog("broker.log", tok, me); err == nil {
		t.Error("a relative path was opened")
	}
	if _, err := openLog(filepath.Join(dir, "none.log"), tok, me); err == nil {
		t.Error("a missing file was created")
	}
	if os.Link(p, filepath.Join(dir, "second.log")) == nil {
		if _, err := openLog(p, tok, me); err == nil || !strings.Contains(err.Error(), "2 names") {
			t.Errorf("hard link: %v", err)
		}
	}
}
