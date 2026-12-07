package service

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A receipt an earlier release wrote names owners as numbers; it reads the same.
func TestOwnersReadOldReceipts(t *testing.T) {
	var r Receipt
	if err := json.Unmarshal([]byte(`{"owners":[501,1000]}`), &r); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual([]string(r.Owners), []string{"501", "1000"}) {
		t.Fatalf("owners = %q", r.Owners)
	}
}

// uids are written as numbers, so an older release reads a unix receipt
// written now; SIDs as strings.
func TestOwnersWriteUIDsAsNumbers(t *testing.T) {
	b, err := json.Marshal(Owners{"501", "1000"})
	if err != nil || string(b) != `[501,1000]` {
		t.Fatalf("%s %v", b, err)
	}
	sids := Owners{"S-1-5-21-1-2-3-1001"}
	b, err = json.Marshal(sids)
	if err != nil || string(b) != `["S-1-5-21-1-2-3-1001"]` {
		t.Fatalf("%s %v", b, err)
	}
	var back Owners
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back, sids) {
		t.Fatalf("%q %v", back, err)
	}
	if b, _ := json.Marshal(Owners(nil)); string(b) != "[]" {
		t.Errorf("no owners = %s", b)
	}
}

func TestOwnersRefuseOtherShapes(t *testing.T) {
	for _, in := range []string{`["BA"]`, `["root"]`, `[-1]`, `[true]`, `{}`, `["S-1-"]`} {
		var o Owners
		if err := json.Unmarshal([]byte(in), &o); err == nil && in != `[-1]` {
			t.Errorf("%s read as %q", in, o)
		}
	}
	// A negative number is not a uid: it reads, but no install accepts it.
	if validOwner("-1") || validOwner("BA") || !validOwner("0") || !validOwner("S-1-5-18") {
		t.Error("validOwner drifted")
	}
}

// uids sort by value, as receipts always have, so one an older release wrote
// compares equal to the same owners computed now; SIDs follow, by text.
func TestSortOwners(t *testing.T) {
	got := sortOwners([]string{"S-1-5-21-9", "1000", "501", "S-1-5-21-1", "501"})
	want := []string{"501", "1000", "S-1-5-21-1", "S-1-5-21-9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestParseBrokerArgvOwners(t *testing.T) {
	a, err := parseBrokerArgv([]string{"p", "--owner", "S-1-5-21-1-2-3-1001", "--owner", "501"})
	if err != nil || !reflect.DeepEqual(a.Owners, []string{"S-1-5-21-1-2-3-1001", "501"}) {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := parseBrokerArgv([]string{"p", "--owner", "BA"}); err == nil || !strings.Contains(err.Error(), "neither a uid nor a SID") {
		t.Fatalf("an alias owner: %v", err)
	}
}
