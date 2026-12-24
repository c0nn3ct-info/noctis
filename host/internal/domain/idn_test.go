package domain

import (
	"reflect"
	"testing"
)

func TestHostASCII(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":        "example.com",
		"Example.com":        "Example.com",
		"":                   "",
		"пример.рф":          "xn--e1afmkfd.xn--p1ai",
		"ПРИМЕР.РФ":          "xn--e1afmkfd.xn--p1ai",
		"госуслуги.рф":       "xn--c1aapkosapc.xn--p1ai",
		"испытание.example":  "xn--80akhbyknj4f.example",
		"www.bücher.example": "www.xn--bcher-kva.example",
		"例え.テスト":             "xn--r8jz45g.xn--zckzah",
		"*.рф":               "*.xn--p1ai",
		"при*ер.рф":          "при*ер.рф",
	} {
		if got := HostASCII(in); got != want {
			t.Errorf("HostASCII(%q) = %q, want %q", in, got, want)
		}
	}
}

// A rule reaches a core in the form the core compares with.
func TestSplitDomainPatternsInOtherAlphabets(t *testing.T) {
	got := SplitDomainPatterns([]string{"госуслуги.рф", "*.рф", "example.com"})
	want := DomainPatterns{
		Plain: []string{"xn--c1aapkosapc.xn--p1ai", "example.com"},
		Regex: []string{`^(?:.*\.)?.*\.xn--p1ai$`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
