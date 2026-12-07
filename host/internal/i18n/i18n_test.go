package i18n

import (
	"errors"
	"reflect"
	"testing"
)

func testCatalog() *Catalog {
	return New(map[string]map[string]string{
		Base: {
			"greet":  "Hello {name}",
			"only":   "English only",
			"counts": "{a} of {b}",
		},
		"ru":    {"greet": "Привет, {name}"},
		"pt-BR": {"greet": "Olá {name}"},
	})
}

func TestTSubstitutes(t *testing.T) {
	c := testCatalog()
	if got := c.T("greet", "name", "Ada"); got != "Hello Ada" {
		t.Errorf("got %q", got)
	}
	if got := c.T("counts", "a", 1, "b", 3); got != "1 of 3" {
		t.Errorf("got %q", got)
	}
}

// A message with no placeholders, or a call with no arguments, skips the walk
// entirely and must come back untouched.
func TestTWithoutPlaceholders(t *testing.T) {
	c := testCatalog()
	if got := c.T("only"); got != "English only" {
		t.Errorf("got %q", got)
	}
	if got := c.T("greet"); got != "Hello {name}" {
		t.Errorf("got %q", got)
	}
}

// A gap in the output hides the bug; the literal placeholder names it.
func TestTUnfilledPlaceholderStays(t *testing.T) {
	c := testCatalog()
	if got := c.T("counts", "a", 1); got != "1 of {b}" {
		t.Errorf("got %q, want the unfilled placeholder left as written", got)
	}
}

func TestTMissingKey(t *testing.T) {
	if got := testCatalog().T("nope.at.all"); got != "[nope.at.all]" {
		t.Errorf("got %q", got)
	}
}

func TestTMalformedPlaceholders(t *testing.T) {
	c := New(map[string]map[string]string{Base: {
		"open":  "a { b",
		"empty": "a {} b",
	}})
	if got := c.T("open", "b", "x"); got != "a { b" {
		t.Errorf("unclosed brace: got %q", got)
	}
	if got := c.T("empty", "", "x"); got != "a x b" {
		t.Errorf("empty name: got %q", got)
	}
}

// Odd argument counts and non-string names are caller bugs; they must not
// panic and must not eat the following pair.
func TestTBadArguments(t *testing.T) {
	c := testCatalog()
	if got := c.T("greet", "name"); got != "Hello {name}" {
		t.Errorf("dangling name: got %q", got)
	}
	if got := c.T("counts", 7, "x", "b", 2); got != "{a} of 2" {
		t.Errorf("non-string name: got %q", got)
	}
}

func TestUse(t *testing.T) {
	c := testCatalog()
	if !c.Use("ru") || c.Active() != "ru" {
		t.Fatalf("Use(ru) failed, active = %q", c.Active())
	}
	if got := c.T("greet", "name", "Ада"); got != "Привет, Ада" {
		t.Errorf("got %q", got)
	}
	// A key the locale does not carry falls back to English.
	if got := c.T("only"); got != "English only" {
		t.Errorf("fallback: got %q", got)
	}
}

func TestUseRegionFallsBackToLanguage(t *testing.T) {
	c := testCatalog()
	if !c.Use("ru-RU") || c.Active() != "ru" {
		t.Fatalf("ru-RU should resolve to ru, active = %q", c.Active())
	}
	// The reverse is a guess and is not made: a bare `pt` must not silently
	// become Brazilian Portuguese.
	if c.Use("pt") {
		t.Error("pt should not resolve to pt-BR")
	}
	if c.Active() != Base {
		t.Errorf("active = %q, want the base locale", c.Active())
	}
}

func TestUseUnknownReports(t *testing.T) {
	c := testCatalog()
	if c.Use("xx") {
		t.Error("an unknown locale must report that it was not honoured")
	}
	if c.Active() != Base {
		t.Errorf("active = %q", c.Active())
	}
	// Empty means "whatever the base is", and is not a failure.
	if !c.Use("") || c.Active() != Base {
		t.Errorf("Use(\"\") = false or active %q", c.Active())
	}
}

func TestHas(t *testing.T) {
	c := testCatalog()
	if !c.Has("greet") || c.Has("nope") {
		t.Error("Has disagrees with T")
	}
	c.Use("ru")
	if !c.Has("only") {
		t.Error("Has must follow the same fallback T does")
	}
}

// A locale that is not in the catalog at all cannot be active, but the lookup
// path guards against it anyway.
func TestLookupUnknownActiveLocale(t *testing.T) {
	c := testCatalog()
	c.active = "xx"
	if got := c.T("greet", "name", "x"); got != "Hello x" {
		t.Errorf("got %q, want the English fallback", got)
	}
}

func TestLocales(t *testing.T) {
	want := []string{"en", "pt-BR", "ru"}
	if got := testCatalog().Locales(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// New copies the maps it is given, so a caller mutating its own map afterwards
// cannot change what the binary prints.
func TestNewCopiesMessages(t *testing.T) {
	src := map[string]string{"greet": "Hello"}
	c := New(map[string]map[string]string{Base: src})
	src["greet"] = "Goodbye"
	if got := c.T("greet"); got != "Hello" {
		t.Errorf("got %q, want the catalog to hold its own copy", got)
	}
}

func TestFormat(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"s", "s"},
		{errors.New("bad"), "bad"},
		{7, "7"},
		{int64(-2), "-2"},
		{true, "true"},
		{3.5, "3.5"},
		{nil, "<nil>"},
	}
	for _, tc := range cases {
		if got := format(tc.in); got != tc.want {
			t.Errorf("format(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Every key the binary can emit must exist in the base catalog. A key added to
// a command and forgotten here renders as "[cmd.thing]" in front of a user.
func TestDefaultCatalogHasEnglish(t *testing.T) {
	if Default.Active() != Base {
		t.Errorf("default active locale = %q", Default.Active())
	}
	for key := range English {
		if !Default.Has(key) {
			t.Errorf("English key %q is missing from the default catalog", key)
		}
	}
}
