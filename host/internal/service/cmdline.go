package service

import (
	"errors"
	"strings"
)

// A Windows service's definition is one command line: the SCM keeps the
// program and its arguments as a single string and hands it to the process,
// which splits it with CommandLineToArgvW's rules. The broker renders it, the
// platform stores it and reads it back, so both directions live here, written
// out rather than taken from x/sys/windows: they run, and are tested, on every
// host. A Windows-only test holds them to windows.EscapeArg and
// windows.DecomposeCommandLine.

// WindowsCommandLine joins argv the way windows.EscapeArg quotes each word, so
// CommandLineToArgvW gives exactly argv back.
func WindowsCommandLine(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = escapeArg(a)
	}
	return strings.Join(out, " ")
}

// escapeArg is windows.EscapeArg: a word with no space, tab, quote or
// backslash is left as it is; otherwise every quote is escaped with a
// backslash, the backslashes before it are doubled, and a word with a space or
// a tab is wrapped in quotes, the backslashes before the closing one doubled.
func escapeArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, "\"\\ \t") {
		return s
	}
	quote := strings.ContainsAny(s, " \t")
	var b strings.Builder
	if quote {
		b.WriteByte('"')
	}
	slashes := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			slashes++
			b.WriteByte(c)
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes+1))
			b.WriteByte(c)
			slashes = 0
		default:
			slashes = 0
			b.WriteByte(c)
		}
	}
	if quote {
		b.WriteString(strings.Repeat(`\`, slashes))
		b.WriteByte('"')
	}
	return b.String()
}

// splitWindowsCommandLine is CommandLineToArgvW. The program name is read as
// the system reads it: up to the closing quote when it opens with one, else to
// the first space or tab, with no escapes. Each later word follows the C
// runtime's rules: 2n backslashes before a quote are n backslashes and the
// quote opens or closes a quoted part, 2n+1 are n and a literal quote, and
// backslashes before anything else are themselves.
func splitWindowsCommandLine(s string) ([]string, error) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return nil, errors.New("the service's command line is empty")
	}
	var argv []string
	i := 0
	if s[0] == '"' {
		end := strings.IndexByte(s[1:], '"')
		if end < 0 {
			return nil, errors.New("the service's command line has an unterminated quote")
		}
		argv = append(argv, s[1:1+end])
		i = end + 2
	} else {
		end := strings.IndexAny(s, " \t")
		if end < 0 {
			end = len(s)
		}
		argv = append(argv, s[:end])
		i = end
	}
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return argv, nil
		}
		var b strings.Builder
		quoted := false
	word:
		for i < len(s) {
			switch c := s[i]; {
			case c == '\\':
				n := 0
				for i < len(s) && s[i] == '\\' {
					n++
					i++
				}
				if i < len(s) && s[i] == '"' {
					b.WriteString(strings.Repeat(`\`, n/2))
					if n%2 == 1 {
						b.WriteByte('"')
						i++
					}
				} else {
					b.WriteString(strings.Repeat(`\`, n))
				}
			case c == '"':
				quoted = !quoted
				i++
			case !quoted && (c == ' ' || c == '\t'):
				break word
			default:
				b.WriteByte(c)
				i++
			}
		}
		if quoted {
			return nil, errors.New("the service's command line has an unterminated quote")
		}
		argv = append(argv, b.String())
	}
}
