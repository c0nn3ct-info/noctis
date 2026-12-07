package domain

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Readers over decoded JSON/YAML values. Every subscription format arrives as
// `any`, and the difference between "absent", "wrong type" and "empty" is what
// each of these decides once so the parsers do not.

func asRec(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// asStr is the string, or "" for anything that is not one.
func asStr(v any) string {
	s, _ := v.(string)
	return s
}

// asNum accepts the number types JSON and YAML decoders produce. YAML gives
// int for integers; JSON gives float64 for everything.
func asNum(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

var digitsRe = regexp.MustCompile(`^\d+$`)

// asInt is a whole number. With loose set, a string of digits counts too:
// some panels emit ports as strings.
func asInt(v any, loose bool) (int, bool) {
	if f, ok := asNum(v); ok {
		if f != math.Trunc(f) || f > math.MaxInt32 || f < math.MinInt32 {
			return 0, false
		}
		return int(f), true
	}
	if s, ok := v.(string); ok && loose && digitsRe.MatchString(s) {
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	return 0, false
}

// asPort is a port in range, or 0.
func asPort(v any, loose bool) int {
	n, ok := asInt(v, loose)
	if !ok || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// asStrList keeps the strings out of an array; nil when the value is not an
// array at all.
func asStrList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// asStrOrList is asStrList that also accepts a lone string as a one-item list.
func asStrOrList(v any) []string {
	if s, ok := v.(string); ok {
		return []string{s}
	}
	return asStrList(v)
}

// asIntList keeps the whole numbers out of an array (wireguard `reserved`).
func asIntList(v any) []int {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []int
	for _, x := range arr {
		if n, ok := asInt(x, false); ok {
			out = append(out, n)
		}
	}
	return out
}

// truthy reads the several ways a document spells "yes".
func truthy(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return lower(b) == "true"
	}
	return false
}

// compactJSON renders a decoded value back to one line, for a server's Raw.
func compactJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

// jsonTooDeep reports whether a document nests past max. encoding/json has a
// hard ceiling of its own, but a subscription that needs sixty-four levels is
// not a subscription, and refusing it early keeps the failure legible.
func jsonTooDeep(text string, max int) bool {
	dec := json.NewDecoder(strings.NewReader(text))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > max {
				return true
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

// flowTooDeep is the YAML counterpart: block-style nesting costs indentation
// and cannot get deep inside a bounded body, but flow-style `[[[[` can, and
// the decoder builds that tree recursively.
func flowTooDeep(text string, max int) bool {
	depth := 0
	for _, r := range text {
		switch r {
		case '[', '{':
			depth++
			if depth > max {
				return true
			}
		case ']', '}':
			if depth > 0 {
				depth--
			}
		}
	}
	return false
}
