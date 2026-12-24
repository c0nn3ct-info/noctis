package domain

import (
	"math"
	"strings"
)

// Host names in other alphabets.
//
// A name such as пример.рф goes over the wire in an ASCII form (RFC 3492 inside
// RFC 5890's `xn--` prefix), and that form is what a core sees in a request and
// compares a rule with. A rule kept as its writer typed it would never match, so
// it is turned into the wire form on its way into a config and nowhere else: the
// store and the screens keep the name a person can read.

// HostASCII is host in its wire form. One that is ASCII already is returned as
// it is, and so is one with a wildcard inside a label in another alphabet, which
// has no wire form.
func HostASCII(host string) string {
	if isASCII(host) {
		return host
	}
	labels := strings.Split(strings.ToLower(host), ".")
	for i, label := range labels {
		if isASCII(label) {
			continue
		}
		if HasWildcard(label) {
			return host
		}
		labels[i] = "xn--" + punycode(label)
	}
	return strings.Join(labels, ".")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// punycode is RFC 3492's encoding of one label, with the constants it gives for
// host names.
func punycode(label string) string {
	const base, tmin, tmax, skew, damp = 36, 1, 26, 38, 700
	runes := []rune(label)
	out := make([]byte, 0, 2*len(runes))
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
		}
	}
	basic := len(out)
	if basic > 0 {
		out = append(out, '-')
	}
	digit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}
	adapt := func(delta, points int, first bool) int {
		if first {
			delta /= damp
		} else {
			delta /= 2
		}
		delta += delta / points
		k := 0
		for ; delta > (base-tmin)*tmax/2; k += base {
			delta /= base - tmin
		}
		return k + (base-tmin+1)*delta/(delta+skew)
	}
	n, delta, bias := rune(0x80), 0, 72
	for done := basic; done < len(runes); {
		next := rune(math.MaxInt32)
		for _, r := range runes {
			if r >= n && r < next {
				next = r
			}
		}
		delta += int(next-n) * (done + 1)
		n = next
		for _, r := range runes {
			if r < n {
				delta++
			}
			if r != n {
				continue
			}
			q := delta
			for k := base; ; k += base {
				t := min(max(k-bias, tmin), tmax)
				if q < t {
					break
				}
				out = append(out, digit(t+(q-t)%(base-t)))
				q = (q - t) / (base - t)
			}
			out = append(out, digit(q))
			bias = adapt(delta, done+1, done == basic)
			delta = 0
			done++
		}
		delta++
		n++
	}
	return string(out)
}
