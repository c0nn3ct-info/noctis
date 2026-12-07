package i18n

import "strings"

// Plurals and the pseudolocale (§5.11), the two pieces of localisation that have
// to exist before a second locale does rather than after it.
//
// A count in a sentence is not a number followed by a fixed noun. English has
// two forms and picks between them on the number; Russian has three and picks on
// the last two digits; a message written as "{n} servers" cannot be translated
// into either without rewriting the code that emits it. So a counted message is
// stored as a family — key.one, key.other — from the first one, and the catalog
// picks the form.
//
// The pseudolocale is the other half. A layout tested only against English is
// tested against the shortest language it will ever run in: German and Russian
// routinely run forty to sixty per cent longer, and the column that fits "State"
// does not fit "Состояние". Rather than wait for a real translation to find the
// overflows, `--locale pseudo` renders every message expanded by about half and
// visibly accented, so a truncation is obvious and an untranslated string —
// which stays plain ASCII — is obvious too.

// pluralForm is the CLDR category a count selects. Only the two English needs
// are listed: a locale with more (Russian's few and many) adds its own keys, and
// pluralFor is where its rule goes.
const (
	pluralOne   = "one"
	pluralOther = "other"
)

// pluralFor picks the form n takes in the given locale. English is one/other on
// exactly one; a locale with different rules is added here, next to the others,
// rather than in the message that uses it.
func pluralFor(locale string, n int) string {
	switch base(locale) {
	case "ru", "uk":
		// Russian and Ukrainian: 1, 21, 31 take "one"; 2-4, 22-24 take "few";
		// the rest take "many". The teens are all "many".
		switch mod100 := abs(n) % 100; {
		case mod100 >= 11 && mod100 <= 14:
			return "many"
		default:
			switch abs(n) % 10 {
			case 1:
				return pluralOne
			case 2, 3, 4:
				return "few"
			}
			return "many"
		}
	}
	if abs(n) == 1 {
		return pluralOne
	}
	return pluralOther
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// base is a locale's language part: "ru-RU" is "ru".
func base(locale string) string {
	if lang, _, found := strings.Cut(locale, "-"); found {
		return lang
	}
	return locale
}

// N renders a counted message. The key names a family — "tui.group.count" —
// and the form is looked up as "tui.group.count.one" and so on; n is available
// to the message as {n} without being passed again.
//
// A key with no family falls back to the key itself, so a message that has not
// been split yet still renders rather than showing its own name.
func (c *Catalog) N(key string, n int, args ...any) string {
	form := pluralFor(c.active, n)
	if _, ok := c.lookup(key + "." + form); !ok {
		// The active locale may not have the form the count wants; the base
		// locale's "other" is the honest fallback, and a family that does not
		// exist at all falls back to the bare key.
		if _, ok := c.lookup(key + "." + pluralOther); ok {
			form = pluralOther
		} else if _, ok := c.lookup(key); ok {
			return c.T(key, append([]any{"n", n}, args...)...)
		}
	}
	return c.T(key+"."+form, append([]any{"n", n}, args...)...)
}
