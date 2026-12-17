package domain

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// HTTP proxies as proxy sellers hand them out: credentials, not a share link.
//
//	http://user:pass@host:port   a web address in form, but a subscription has
//	                             a path; this has a login and a port instead
//	host:port:user:pass          the line most proxy lists are made of
//	user:pass@host:port          the same without a scheme
//
// The bare forms name no protocol and are read as HTTP. Each form comes back as
// the http:// link parseHTTP reads; anything else as false. Mirrors
// extension/src/lib/uri-parsers/plain-proxy.ts so both clients read a pasted
// proxy the same way.

var (
	plainHTTPProxyRe = regexp.MustCompile(`(?i)^https?://[^\s/?#]+@[^\s/?#@]+:\d{1,5}/?(?:#.*)?$`)

	plainSchemeRe = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)

	// A dotted IPv4 address or a domain name with a top-level label. The dot
	// keeps times (`12:30:45:00`) and other colon-separated text out.
	plainHost = `(?:\d{1,3}(?:\.\d{1,3}){3}|(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*)`

	// The password takes the rest of the line, colons included: a user name
	// with a colon cannot be told apart from a password with one, and
	// passwords have them far more often.
	plainHostPortUserPassRe = regexp.MustCompile(`(?i)^(` + plainHost + `):(\d{1,5}):([^\s:]+):(\S+)$`)

	// The password runs to the last `@`, so one written unencoded stays whole.
	plainUserPassAtHostPortRe = regexp.MustCompile(`(?i)^([^\s:@/]+):(\S+)@(` + plainHost + `|\[[0-9a-f:.]+\]):(\d{1,5})$`)
)

// plainProxyURI recognises one HTTP-proxy line, in the shapes proxy sellers
// hand out, and returns the `http://...` link parseHTTP reads.
func plainProxyURI(line string) (string, bool) {
	text := strings.TrimSpace(line)
	if plainHTTPProxyRe.MatchString(text) {
		return text, true
	}
	if plainSchemeRe.MatchString(text) {
		return "", false
	}

	var host, port, user, pass string
	if m := plainHostPortUserPassRe.FindStringSubmatch(text); m != nil {
		host, port, user, pass = m[1], m[2], m[3], m[4]
	} else if m := plainUserPassAtHostPortRe.FindStringSubmatch(text); m != nil {
		user, pass, host, port = m[1], m[2], m[3], m[4]
	} else {
		return "", false
	}

	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", false
	}
	// UserPassword escapes what userinfo cannot carry raw, `@` above all, so
	// the link parseHTTP gets has exactly one.
	return "http://" + url.UserPassword(user, pass).String() + "@" + host + ":" + strconv.Itoa(portNumber), true
}
