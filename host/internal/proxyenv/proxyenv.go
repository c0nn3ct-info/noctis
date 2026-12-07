// Package proxyenv is the environment a proxy-aware program is pointed at a
// session with (§4.2): the variables, how they are set for a child process, and
// how they are printed for a shell.
//
// Only loopback endpoints ever appear here. No server, no link, no name.
package proxyenv

import (
	"errors"
	"fmt"
	"strings"
)

// Endpoints are the listeners a session opened, as host:port. HTTP is the
// HTTP CONNECT listener, SOCKS the SOCKS5 one; a mixed listener is both.
type Endpoints struct {
	HTTP  string
	SOCKS string
}

// names are the variables the proxy-aware world reads, in the two spellings
// that exist. Every one is removed from a child's environment before the
// session's are set, so a stale HTTP_PROXY from the parent shell cannot win
// over the new http_proxy — which is exactly what Go's transport would let it
// do.
var names = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}

// noProxy is the bypass: the machine itself. Nothing else is added silently;
// an inherited NO_PROXY=* is not carried over.
const noProxy = "localhost,127.0.0.1,::1"

// Var is one name=value.
type Var struct {
	Name  string
	Value string
}

// ErrNoEndpoints: a session with neither listener has nothing to export.
var ErrNoEndpoints = errors.New("the session has no http or socks listener")

// Vars are the variables a session sets, in order. Lowercase names carry the
// values; on Unix HTTPS, ALL and NO are duplicated in upper case for the
// programs that read only those, and HTTP_PROXY is deliberately not — a CGI
// context treats it as attacker-controlled. On Windows names are
// case-insensitive, so one entry per name.
func Vars(eps Endpoints, goos string) ([]Var, error) {
	if eps.HTTP == "" && eps.SOCKS == "" {
		return nil, ErrNoEndpoints
	}
	var out []Var
	if eps.HTTP != "" {
		http := "http://" + eps.HTTP
		out = append(out, Var{"http_proxy", http}, Var{"https_proxy", http})
	}
	if eps.SOCKS != "" {
		// socks5h: the proxy resolves names, so the program's DNS does not
		// leave the machine on its own — for clients that honour the h.
		out = append(out, Var{"all_proxy", "socks5h://" + eps.SOCKS})
	}
	out = append(out, Var{"no_proxy", noProxy})
	if goos != "windows" {
		for _, v := range out {
			if v.Name == "http_proxy" {
				continue
			}
			out = append(out, Var{strings.ToUpper(v.Name), v.Value})
		}
	}
	return out, nil
}

// isProxyVar reports whether an environment entry is one of the proxy
// variables, in either case.
func isProxyVar(entry string) bool {
	name, _, _ := strings.Cut(entry, "=")
	upper := strings.ToUpper(name)
	for _, n := range names {
		if upper == n {
			return true
		}
	}
	return false
}

// Strip removes every inherited proxy variable from an environment.
func Strip(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, e := range environ {
		if !isProxyVar(e) {
			out = append(out, e)
		}
	}
	return out
}

// Apply is a child's environment: the parent's without its proxy variables,
// plus the session's.
func Apply(environ []string, eps Endpoints, goos string) ([]string, error) {
	vars, err := Vars(eps, goos)
	if err != nil {
		return nil, err
	}
	out := Strip(environ)
	for _, v := range vars {
		out = append(out, v.Name+"="+v.Value)
	}
	return out, nil
}

// Environ is Apply for a session that is known to have listeners: the
// variables for what it has, and only the stripping when it has none.
func Environ(environ []string, eps Endpoints, goos string) []string {
	out, err := Apply(environ, eps, goos)
	if err != nil {
		return Strip(environ)
	}
	return out
}

// Shells the script can be written for.
var Shells = []string{"sh", "fish", "powershell", "cmd"}

// Script prints the commands that put a session into the current shell:
// first the removal of every proxy variable in either case, then the exports.
// With unset only the removals, for after the session is gone — the exports a
// user ran stay in their shell, and this is the symmetric way out.
func Script(shell string, eps Endpoints, unset bool, goos string) (string, error) {
	var vars []Var
	if !unset {
		var err error
		vars, err = Vars(eps, goos)
		if err != nil {
			return "", err
		}
	}
	var all []string
	for _, n := range names {
		all = append(all, n, strings.ToLower(n))
	}
	var b strings.Builder
	switch shell {
	case "sh", "":
		b.WriteString("unset " + strings.Join(all, " ") + "\n")
		for _, v := range vars {
			fmt.Fprintf(&b, "export %s=%s\n", v.Name, shQuote(v.Value))
		}
	case "fish":
		for _, n := range all {
			fmt.Fprintf(&b, "set -e %s\n", n)
		}
		for _, v := range vars {
			fmt.Fprintf(&b, "set -gx %s %s\n", v.Name, shQuote(v.Value))
		}
	case "powershell":
		for _, n := range names {
			fmt.Fprintf(&b, "Remove-Item Env:%s -ErrorAction SilentlyContinue\n", n)
		}
		for _, v := range vars {
			fmt.Fprintf(&b, "$env:%s = %s\n", v.Name, psQuote(v.Value))
		}
	case "cmd":
		for _, n := range names {
			fmt.Fprintf(&b, "set %s=\n", n)
		}
		for _, v := range vars {
			fmt.Fprintf(&b, "set %s=%s\n", v.Name, v.Value)
		}
	default:
		return "", fmt.Errorf("unknown shell %q; use one of %s", shell, strings.Join(Shells, ", "))
	}
	return b.String(), nil
}

// shQuote single-quotes for sh and fish. A single quote inside becomes the
// closing quote, an escaped quote and a reopening one.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuote single-quotes for PowerShell, where a quote is doubled.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
