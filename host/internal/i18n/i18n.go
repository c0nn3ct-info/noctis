// Package i18n is the string catalog every user-visible message goes through.
//
// It exists from the first command rather than after the UI, because the cost
// of the two orders is not the same: routing a string through a key as it is
// written is free, and finding every literal later in a TUI, a CLI and their
// error paths is the kind of sweep that quietly misses a third of them.
//
// The catalog is deliberately small. Locales are keyed message maps, lookups
// fall back to English, and a key with no message anywhere renders as the key
// itself in brackets — visible in a screenshot, not a silent empty line.
package i18n

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Base is the locale every other one falls back to.
const Base = "en"

// Catalog holds the messages for one set of locales.
type Catalog struct {
	locales map[string]map[string]string
	active  string
}

// New builds a catalog from per-locale message maps. The maps are copied, so a
// caller cannot mutate the catalog after the fact.
func New(locales map[string]map[string]string) *Catalog {
	c := &Catalog{locales: make(map[string]map[string]string, len(locales)), active: Base}
	for name, msgs := range locales {
		copied := make(map[string]string, len(msgs))
		for k, v := range msgs {
			copied[k] = v
		}
		c.locales[name] = copied
	}
	return c
}

// Use switches the active locale. An unknown locale is reported rather than
// silently ignored: a user who asked for `fa` and got English should be told.
func (c *Catalog) Use(locale string) bool {
	if locale == "" {
		c.active = Base
		return true
	}
	if _, ok := c.locales[locale]; ok {
		c.active = locale
		return true
	}
	// `ru-RU` should find `ru`. The reverse — `ru` finding `ru-RU` — is not
	// done: picking one region's dialect for a bare language is a guess.
	if base, _, found := strings.Cut(locale, "-"); found {
		if _, ok := c.locales[base]; ok {
			c.active = base
			return true
		}
	}
	c.active = Base
	return false
}

// Active reports the locale lookups currently resolve against.
func (c *Catalog) Active() string { return c.active }

// Locales lists every locale the catalog knows, sorted.
func (c *Catalog) Locales() []string {
	out := make([]string, 0, len(c.locales))
	for name := range c.locales {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// T renders a message. Arguments are name/value pairs substituted into `{name}`
// placeholders:
//
//	T("paths.fellback", "dir", "/run/user/1000")
//
// A placeholder with no argument is left as written. That is on purpose: an
// empty gap in the output hides the bug, and the literal `{dir}` names it.
func (c *Catalog) T(key string, args ...any) string {
	msg, ok := c.lookup(key)
	if !ok {
		return "[" + key + "]"
	}
	return substitute(msg, args)
}

// Has reports whether the key resolves in the active locale or the base one.
// Used by the catalog test that walks every key the binary can emit.
func (c *Catalog) Has(key string) bool {
	_, ok := c.lookup(key)
	return ok
}

func (c *Catalog) lookup(key string) (string, bool) {
	if msgs, ok := c.locales[c.active]; ok {
		if msg, ok := msgs[key]; ok {
			return msg, true
		}
	}
	if c.active != Base {
		if msgs, ok := c.locales[Base]; ok {
			if msg, ok := msgs[key]; ok {
				return msg, true
			}
		}
	}
	return "", false
}

// format renders one argument value. Kept narrow on purpose: a catalog
// placeholder carries a name, a count or a path, and %v on an arbitrary struct
// in a user-facing string is a bug worth making obvious.
func format(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case error:
		return t.Error()
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprint(v)
	}
}

// substitute walks the message once, replacing `{name}` where a matching
// argument exists. A single pass, so a value that itself contains `{name}` is
// never re-expanded.
func substitute(msg string, args []any) string {
	if len(args) == 0 || !strings.ContainsRune(msg, '{') {
		return msg
	}
	values := make(map[string]string, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		name, ok := args[i].(string)
		if !ok {
			continue
		}
		values[name] = format(args[i+1])
	}
	var b strings.Builder
	b.Grow(len(msg))
	for {
		open := strings.IndexByte(msg, '{')
		if open < 0 {
			b.WriteString(msg)
			break
		}
		close := strings.IndexByte(msg[open:], '}')
		if close < 0 {
			b.WriteString(msg)
			break
		}
		close += open
		b.WriteString(msg[:open])
		name := msg[open+1 : close]
		if v, ok := values[name]; ok {
			b.WriteString(v)
		} else {
			b.WriteString(msg[open : close+1])
		}
		msg = msg[close+1:]
	}
	return b.String()
}
