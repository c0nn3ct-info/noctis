package domain

import "testing"

func TestParseUserInfo(t *testing.T) {
	if ParseUserInfo("") != nil || ParseUserInfo("   ") != nil {
		t.Error("missing header should be nil")
	}
	u := ParseUserInfo("upload=100; download=200; total=1000; expire=1700000000")
	if u == nil || u.Upload != 100 || u.Download != 200 || u.Total != 1000 || u.Expire != 1700000000 {
		t.Errorf("got %+v", u)
	}
	// Non-positive expire is "none"; missing fields default to zero.
	if u := ParseUserInfo("download=5;expire=0"); u == nil || u.Download != 5 || u.Expire != 0 || u.Upload != 0 || u.Total != 0 {
		t.Errorf("got %+v", u)
	}
	// Malformed parts and unknown keys are skipped.
	if u := ParseUserInfo("upload; download=abc; foo=1; total=7"); u == nil || u.Total != 7 || u.Download != 0 {
		t.Errorf("got %+v", u)
	}
	if ParseUserInfo("foo=1; bar=2") != nil || ParseUserInfo("upload=NaN") != nil {
		t.Error("no recognised field should be nil")
	}
	// Panels sometimes send floats.
	if u := ParseUserInfo("total=1.5e3"); u == nil || u.Total != 1500 {
		t.Errorf("got %+v", u)
	}
}

func TestParseProfileTitle(t *testing.T) {
	if got := ParseProfileTitle("  My Panel "); got != "My Panel" {
		t.Errorf("got %q", got)
	}
	if got := ParseProfileTitle("base64:" + b64("  Мой профиль ")); got != "Мой профиль" {
		t.Errorf("got %q", got)
	}
	if got := ParseProfileTitle("BASE64:!!!"); got != "" {
		t.Errorf("undecodable = %q", got)
	}
	if got := ParseProfileTitle("base64:" + b64("   ")); got != "" {
		t.Errorf("blank = %q", got)
	}
	if got := ParseProfileTitle(""); got != "" {
		t.Errorf("empty = %q", got)
	}
}
