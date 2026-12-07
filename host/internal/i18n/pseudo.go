package i18n

import "strings"

// Pseudo is the locale name the pseudolocale registers under.
const Pseudo = "pseudo"

// pseudoMap is the letter substitution: every accented form is one column wide
// and one grapheme, so a pseudolocalised frame measures like a real one. A
// substitution that changed the width would test the wrong thing.
var pseudoMap = map[rune]rune{
	'a': 'á', 'b': 'ḅ', 'c': 'ç', 'd': 'ḍ', 'e': 'é', 'f': 'ƒ', 'g': 'ǥ', 'h': 'ḥ',
	'i': 'í', 'j': 'ĵ', 'k': 'ḳ', 'l': 'ḷ', 'm': 'ṃ', 'n': 'ñ', 'o': 'ó', 'p': 'ṗ',
	'q': 'ʠ', 'r': 'ṛ', 's': 'ș', 't': 'ṭ', 'u': 'ú', 'v': 'ṿ', 'w': 'ẃ', 'x': 'ẋ',
	'y': 'ý', 'z': 'ẓ',
	'A': 'Á', 'B': 'Ḅ', 'C': 'Ç', 'D': 'Ḍ', 'E': 'É', 'F': 'Ƒ', 'G': 'Ǥ', 'H': 'Ḥ',
	'I': 'Í', 'J': 'Ĵ', 'K': 'Ḳ', 'L': 'Ḷ', 'M': 'Ṃ', 'N': 'Ñ', 'O': 'Ó', 'P': 'Ṗ',
	'Q': 'Q', 'R': 'Ṛ', 'S': 'Ș', 'T': 'Ṭ', 'U': 'Ú', 'V': 'Ṿ', 'W': 'Ẃ', 'X': 'Ẋ',
	'Y': 'Ý', 'Z': 'Ẓ',
}

// pseudoPad is the run appended to reach the expansion. It is letters rather
// than a repeated symbol so a wrapped line still breaks where a real sentence
// would.
const pseudoPad = " ẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋẋ"

// PseudoLocale builds the layout-testing locale from a real one: every message
// accented and grown by half, with its placeholders left exactly as they are.
//
// The expansion is what the locale is for. A layout proved against English is
// proved against the shortest language noctis will run in; German and Russian
// run forty to sixty per cent longer, so half is the middle of the range a
// translation actually lands in. Anything still plain ASCII on a pseudolocalised
// screen is a string that never went through the catalog.
//
// A placeholder is copied verbatim: substituting inside {name} would break the
// substitution, and padding inside it would put the pad in the value.
func PseudoLocale(msgs map[string]string) map[string]string {
	out := make(map[string]string, len(msgs))
	for k, v := range msgs {
		out[k] = pseudoText(v)
	}
	return out
}

// pseudoText accents one message and pads it to about one and a half times its
// length, counting only the letters it may touch.
func pseudoText(msg string) string {
	var b strings.Builder
	b.Grow(len(msg) * 2)
	letters := 0
	inPlaceholder := false
	for _, r := range msg {
		switch {
		case r == '{':
			inPlaceholder = true
			b.WriteRune(r)
		case r == '}':
			inPlaceholder = false
			b.WriteRune(r)
		case inPlaceholder:
			b.WriteRune(r)
		default:
			if sub, ok := pseudoMap[r]; ok {
				letters++
				b.WriteRune(sub)
				continue
			}
			b.WriteRune(r)
		}
	}
	// Half again, rounded up, capped by the pad's own length. A message of two
	// letters gains one; a sentence gains a clause's worth.
	want := (letters + 1) / 2
	if want > len([]rune(pseudoPad))-1 {
		want = len([]rune(pseudoPad)) - 1
	}
	if want > 0 {
		b.WriteString(string([]rune(pseudoPad)[:want+1]))
	}
	return b.String()
}
