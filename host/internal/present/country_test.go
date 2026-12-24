package present

import (
	"reflect"
	"strings"
	"testing"
)

func TestCountryName(t *testing.T) {
	for code, want := range map[string]string{"NL": "Netherlands", "nl": "Netherlands", "GB": "United Kingdom", "XX": "", "": ""} {
		if got := CountryName(code); got != want {
			t.Errorf("%q = %q, want %q", code, got, want)
		}
	}
	if n := len(countryNames); n < 240 {
		t.Errorf("%d countries", n)
	}
}

func TestFlagCountries(t *testing.T) {
	for name, want := range map[string][]string{
		"\U0001F1E9\U0001F1EA Frankfurt":                          {"DE"},
		"Amsterdam \U0001F1F3\U0001F1F1 via \U0001F1E9\U0001F1EA": {"NL", "DE"},
		"no flag":                                  nil,
		"half \U0001F1E9 a flag":                   nil,
		"\U0001F1FF\U0001F1FF nowhere":             nil,
		"\U0001F1E9\U0001F1EA\U0001F1EB\U0001F1F7": {"DE", "FR"},
	} {
		if got := FlagCountries(name); !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %v, want %v", name, got, want)
		}
	}
}

func TestNamedCountries(t *testing.T) {
	for name, want := range map[string]string{
		"🇩🇪 Frankfurt us": "DE", // the flag is what the name says
		"de-fra-2":        "DE",
		"UK London":       "GB",
		"nl1":             "NL",
		"edge_fi.example": "FI",
		"US 4":            "US",
		"сервер-DE":       "DE",
		"My VPS in town":  "",
		"home":            "",
		"zz-1":            "",
	} {
		if got := strings.Join(NamedCountries(name), ","); got != want {
			t.Errorf("NamedCountries(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestCountryWords(t *testing.T) {
	for code, want := range map[string]string{
		"DE": "DE Germany", "GB": "GB United Kingdom UK", "US": "US United States USA", "AE": "AE United Arab Emirates UAE",
	} {
		if got := strings.Join(CountryWords(code), " "); got != want {
			t.Errorf("CountryWords(%q) = %q, want %q", code, got, want)
		}
	}
}
