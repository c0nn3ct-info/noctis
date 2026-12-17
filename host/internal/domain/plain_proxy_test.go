package domain

import "testing"

func TestPlainProxyURI(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"proxy.example.com:8080:user:pass", "http://user:pass@proxy.example.com:8080", true},
		{"user:p@ss@proxy.example.com:8080", "http://user:p%40ss@proxy.example.com:8080", true},
		{"user:pass@1.2.3.4:3128", "http://user:pass@1.2.3.4:3128", true},
		{"proxy.example.com:8080:user:p@ss:x", "http://user:p%40ss%3Ax@proxy.example.com:8080", true},
		{"user:pass@[2001:db8::1]:8080", "http://user:pass@[2001:db8::1]:8080", true},
		{"http://user:pass@proxy.example.com:8080", "http://user:pass@proxy.example.com:8080", true},
		// The link form is returned as written, so a trailing slash and name survive.
		{"  https://user:pass@proxy.example.com:443/#name  ", "https://user:pass@proxy.example.com:443/#name", true},
		{"https://example.com/sub", "", false},
		{"localhost:8080:u:p", "", false},
		{"proxy.example.com:0:u:p", "", false},
		{"proxy.example.com:70000:u:p", "", false},
	}
	for _, tc := range cases {
		got, ok := plainProxyURI(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("plainProxyURI(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
