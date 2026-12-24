package tun

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Every way the read-back can differ from the rendered table is refused with
// the reason, so a log line says which part of the policy is off.
func TestVerifyTableSaysWhatDiffers(t *testing.T) {
	rendered := fixture(t, "nft-respect-rules.nft")
	readback := fixture(t, "nft-readback-respect-rules.json")
	type entry = map[string]map[string]any
	edit := func(t *testing.T, f func([]entry) []entry) string {
		t.Helper()
		var doc map[string][]entry
		if err := json.Unmarshal([]byte(readback), &doc); err != nil {
			t.Fatal(err)
		}
		doc["nftables"] = f(doc["nftables"])
		return mustJSON(t, doc)
	}
	for _, tc := range []struct {
		name, want string
		edit       func([]entry) []entry
	}{
		{"two objects in one entry", "malformed table entry", func(e []entry) []entry {
			e[1]["chain"] = map[string]any{}
			return e
		}},
		{"the table twice", "unexpected table definition", func(e []entry) []entry {
			return slices.Insert(e, 2, e[1])
		}},
		{"a table with flags", "unexpected table definition", func(e []entry) []entry {
			e[1]["table"]["flags"] = []string{"dormant"}
			return e
		}},
		{"a chain twice", `unexpected "output" chain definition`, func(e []entry) []entry {
			return slices.Insert(e, 4, e[2], e[3])
		}},
		{"a chain of another name", `unexpected "prerouting" chain definition`, func(e []entry) []entry {
			e[2]["chain"]["name"] = "prerouting"
			return e
		}},
		{"a base chain with another policy", "chain definition", func(e []entry) []entry {
			e[2]["chain"]["policy"] = "drop"
			return e
		}},
		{"a rule in a chain nobody asked for", `unexpected rule 1 in "input"`, func(e []entry) []entry {
			return append(e, entry{"rule": {"family": "inet", "table": "noctis", "chain": "input", "expr": []any{map[string]any{"accept": nil}}}})
		}},
		{"a rule of other content", "rule 1 differs from", func(e []entry) []entry {
			for _, x := range e {
				if r, ok := x["rule"]; ok {
					r["expr"] = []any{map[string]any{"drop": nil}}
					break
				}
			}
			return e
		}},
		{"an object of a kind not known", `unexpected table object "set"`, func(e []entry) []entry {
			return append(e, entry{"set": {"name": "x"}})
		}},
		{"no table", "missing inet noctis table", func(e []entry) []entry {
			return slices.Delete(e, 1, 2)
		}},
		{"no output chain", "missing output chain", func(e []entry) []entry {
			var out []entry
			for _, x := range e {
				if c, ok := x["chain"]; ok && c["name"] == "output" {
					continue
				}
				if r, ok := x["rule"]; ok && r["chain"] == "output" {
					continue
				}
				out = append(out, x)
			}
			return out
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifyTable(rendered, edit(t, tc.edit))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("fewer rules than rendered", func(t *testing.T) {
		got := edit(t, func(e []entry) []entry {
			for i := len(e) - 1; i >= 0; i-- {
				if e[i]["rule"]["chain"] == "forward" {
					return slices.Delete(e, i, i+1)
				}
			}
			return e
		})
		err := VerifyTable(rendered, got)
		if err == nil || !strings.Contains(err.Error(), "forward has") || !strings.Contains(err.Error(), "rules, want") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("not json", func(t *testing.T) {
		if err := VerifyTable(rendered, "{"); err == nil || !strings.Contains(err.Error(), "invalid table readback") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("trailing data", func(t *testing.T) {
		if err := VerifyTable(rendered, readback+"\n{}"); err == nil || !strings.Contains(err.Error(), "trailing data") {
			t.Fatalf("error = %v", err)
		}
	})
}

// A script that is not one RenderTable made is refused before its read-back is
// looked at, so an incomplete policy cannot verify.
func TestVerifyTableRefusesAForeignScript(t *testing.T) {
	rendered := fixture(t, "nft-respect-rules.nft")
	readback := fixture(t, "nft-readback-respect-rules.json")
	if err := VerifyTable(strings.ReplaceAll(rendered, "meta skgid 961", "meta skgid x"), readback); err == nil || !strings.Contains(err.Error(), "gateway gid") {
		t.Errorf("a gid that is no number: %v", err)
	}
	if err := VerifyTable(strings.ReplaceAll(rendered, "meta skgid 961", "meta skgid 0"), readback); err == nil || !strings.Contains(err.Error(), "gateway gid") {
		t.Errorf("gid 0: %v", err)
	}
	if err := VerifyTable(rendered+"\tchain extra {}\n", readback); err == nil || !strings.Contains(err.Error(), "unrecognized rendered table") {
		t.Errorf("an extra chain: %v", err)
	}
}

func TestNewNFT(t *testing.T) {
	if _, ok := NewNFT(nil).(unsupportedPF); !ok {
		t.Errorf("NewNFT(nil) is not the unsupported filter")
	}
	f := NewNFT(func(_ context.Context, _ string, _ ...string) (string, string, error) { return "", "", nil })
	if _, ok := f.(*nftPF); !ok {
		t.Fatalf("NewNFT(run) = %T", f)
	}
	// nftables has no global switch: a loaded table is evaluated.
	if on, err := f.Enabled(); !on || err != nil {
		t.Errorf("Enabled = %v, %v", on, err)
	}
}
