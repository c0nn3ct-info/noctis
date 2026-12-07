package domain

import "strings"

// Small string helpers shared by the parsers. They exist so the call sites read
// as intent rather than as a chain of stdlib calls.

func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// nonEmpty is the first argument that is not blank.
func nonEmpty(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
