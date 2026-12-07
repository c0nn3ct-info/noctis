package service

import (
	"reflect"
	"strings"
	"testing"
)

func TestEscapeArg(t *testing.T) {
	for in, want := range map[string]string{
		"":                        `""`,
		"plain":                   "plain",
		`\\.\pipe\noctis-broker`:  `\\.\pipe\noctis-broker`,
		`C:\Program Files\Noctis`: `"C:\Program Files\Noctis"`,
		`a"b`:                     `a\"b`,
		`a\"b`:                    `a\\\"b`,
		`dir with\`:               `"dir with\\"`,
		"tab\there":               "\"tab\there\"",
	} {
		if got := escapeArg(in); got != want {
			t.Errorf("escapeArg(%q) = %s, want %s", in, got, want)
		}
	}
}

// What WindowsCommandLine joins, splitWindowsCommandLine gives back word for
// word, whatever the words hold.
func TestWindowsCommandLineRoundTrip(t *testing.T) {
	for _, argv := range [][]string{
		{`C:\Program Files\Noctis\1.7.0-ba7816bf8f01-0123abcd\noctis-broker.exe`, "--endpoint", `\\.\pipe\noctis-broker`,
			"--state", `C:\ProgramData\Noctis`, "--owner", "S-1-5-21-1-2-3-1001", "--owner", "S-1-5-21-1-2-3-1002",
			"--capture-core", `C:\Program Files\Noctis\1.7.0-ba7816bf8f01-0123abcd\sing-box.exe`, "--capture-digest", strings.Repeat("ab", 32)},
		{`C:\noctis-broker.exe`, "", "x"},
		{`C:\p.exe`, `say "hi"`, `back\slash\`, `"`, `\\`, `trailing \`, "tab\tin"},
		{`C:\p.exe`},
	} {
		line := WindowsCommandLine(argv)
		got, err := splitWindowsCommandLine(line)
		if err != nil || !reflect.DeepEqual(got, argv) {
			t.Errorf("%s\n -> %q (%v)\nwant %q", line, got, err, argv)
		}
	}
}

func TestSplitWindowsCommandLine(t *testing.T) {
	for line, want := range map[string][]string{
		`C:\p.exe a b`:               {`C:\p.exe`, "a", "b"},
		`"C:\Program Files\p.exe" a`: {`C:\Program Files\p.exe`, "a"},
		`  C:\p.exe   "a b"  c`:      {`C:\p.exe`, "a b", "c"},
		`C:\p.exe a\\\"b`:            {`C:\p.exe`, `a\"b`},
		`C:\p.exe "a\\"`:             {`C:\p.exe`, `a\`},
		`C:\p.exe a"b c"d`:           {`C:\p.exe`, "ab cd"},
		`"C:\dir\" a`:                {`C:\dir\`, "a"},
	} {
		got, err := splitWindowsCommandLine(line)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s -> %q (%v), want %q", line, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", `"C:\p.exe`, `C:\p.exe "open`} {
		if _, err := splitWindowsCommandLine(bad); err == nil {
			t.Errorf("%q split", bad)
		}
	}
}
