package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Owners are who may drive the service: uids on unix, SIDs on Windows, each in
// the canonical string form the broker's --owner takes and compares peers by.
//
// A receipt stores a uid as a JSON number, as every receipt before Windows
// did, and a SID as a string, so a receipt an older release wrote reads the
// same and one written now reads back in an older release.
type Owners []string

var sidForm = regexp.MustCompile(`^S-1-[0-9]+(-[0-9]+)+$`)

// isUID reports the unix form: decimal digits.
func isUID(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// validOwner reports whether s is a uid or a SID.
func validOwner(s string) bool { return isUID(s) || sidForm.MatchString(s) }

func (o Owners) MarshalJSON() ([]byte, error) {
	out := make([]any, len(o))
	for i, v := range o {
		if n, err := strconv.Atoi(v); err == nil && isUID(v) {
			out[i] = n
		} else {
			out[i] = v
		}
	}
	return json.Marshal(out)
}

func (o *Owners) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make(Owners, 0, len(raw))
	for _, r := range raw {
		var n int
		if err := json.Unmarshal(r, &n); err == nil {
			out = append(out, strconv.Itoa(n))
			continue
		}
		var s string
		if err := json.Unmarshal(r, &s); err != nil || !validOwner(s) {
			return fmt.Errorf("owner %s is neither a uid nor a SID", r)
		}
		out = append(out, s)
	}
	*o = out
	return nil
}

// sortOwners orders owners as receipts always have: uids by value, then SIDs
// by text, without duplicates. Numeric order keeps a receipt an older
// release wrote equal to the one this install computes, so a same-build
// reinstall still reads as unchanged.
func sortOwners(o []string) []string {
	slices.SortFunc(o, func(a, b string) int {
		ua, ub := isUID(a), isUID(b)
		switch {
		case ua && ub:
			na, _ := strconv.Atoi(a)
			nb, _ := strconv.Atoi(b)
			return na - nb
		case ua:
			return -1
		case ub:
			return 1
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(o)
}
