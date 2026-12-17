package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// The scheme set the extractor knows. http/https are deliberately absent: a
// web link embedded in a payload would be read as a proxy. Whole lines that
// are an HTTP proxy with a login and a port are still taken through
// plainProxyURI. Longer alternatives precede their prefixes (ssh before ss,
// ssr before ss, wireguard before wg, socks5h before socks5) so the engine
// does not stop at the shorter match.
const proxySchemes = `(?:naive\+https|naive\+quic|hysteria2|hysteria|vless|vmess|trojan|shadowtls|ssh|mierus|anytls|tuic|wireguard|hy2|wg|ssr|ss|socks5h|socks5|socks4a|socks4|socks)`

var (
	proxyURIRe     = regexp.MustCompile(`(?i)` + proxySchemes + `://[^\s]+`)
	proxyURILineRe = regexp.MustCompile(`(?i)^` + proxySchemes + `://`)
)

// extractURIs pulls share links out of free text.
//
// Line-oriented first: a subscription line is one URI, and its `#name`
// fragment routinely contains spaces (`##1 🇳🇱 Netherlands`), which the
// whitespace-terminated regexp would truncate. Only lines that hold something
// other than a single URI — prose, several links side by side — fall back to
// the regexp sweep. Lines starting with `#` are panel metadata
// (`#profile-title:`), not entries.
func extractURIs(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(u string) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if plain, ok := plainProxyURI(trimmed); ok {
			add(plain)
			continue
		}
		matches := proxyURIRe.FindAllString(trimmed, -1)
		if len(matches) == 1 && proxyURILineRe.MatchString(trimmed) {
			add(trimmed)
			continue
		}
		for _, m := range matches {
			add(strings.TrimSpace(m))
		}
	}
	return out
}

// parseURIs turns extracted links into servers, keeping the ones that parse and
// naming the ones that do not by position. The link itself is never quoted.
func parseURIs(uris []string) *Payload {
	p := &Payload{Servers: []*Server{}}
	for i, uri := range uris {
		if i >= MaxEntries {
			p.Skipped = append(p.Skipped, fmt.Sprintf("stopped after %d entries", MaxEntries))
			break
		}
		s, err := ParseURI(uri)
		if err != nil {
			p.Skipped = append(p.Skipped, fmt.Sprintf("entry %d: %v", i+1, err))
			continue
		}
		p.Servers = append(p.Servers, s)
	}
	return p
}

func parseURIList(raw string) *Payload {
	uris := extractURIs(raw)
	if len(uris) == 0 {
		return nil
	}
	return parseURIs(uris)
}

func parseBase64URIList(raw string) *Payload {
	decoded, ok := TryDecodeBase64(strings.TrimSpace(raw))
	if !ok {
		return nil
	}
	return parseURIList(decoded)
}
