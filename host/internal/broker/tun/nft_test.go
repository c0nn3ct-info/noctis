package tun

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRenderTableRefuses(t *testing.T) {
	for _, tc := range []struct {
		iface string
		gid   int
		lan   string
	}{
		{"eth0", 961, "respect-rules"}, {"noctis0;", 961, "bypass"},
		{"", 0, "bypass"}, {"noctis0", 65536, "bypass"}, {"", 961, "open"},
	} {
		if s, err := RenderTable(tc.iface, tc.gid, tc.lan); err == nil || s != "" {
			t.Errorf("RenderTable(%+v) = %q, %v", tc, s, err)
		}
	}
}

func TestRenderTableGolden(t *testing.T) {
	for _, tc := range []struct{ name, iface, lan string }{
		{"respect-rules", "noctis0", "respect-rules"}, {"bypass", "noctis0", "bypass"}, {"empty-iface", "", "respect-rules"},
	} {
		got, err := RenderTable(tc.iface, 961, tc.lan)
		if err != nil || got != fixture(t, "nft-"+tc.name+".nft") {
			t.Errorf("%s differs from fixture: %v\n%s", tc.name, err, got)
		}
	}
}

func TestRenderTableEndsInReject(t *testing.T) {
	for _, iface := range []string{"", "noctis0"} {
		for _, lan := range []string{"respect-rules", "bypass"} {
			s, err := RenderTable(iface, 961, lan)
			if err != nil {
				t.Fatal(err)
			}
			for _, chain := range []string{"output", "forward"} {
				_, rest, ok := strings.Cut(s, "\tchain "+chain+" {\n")
				body, _, closed := strings.Cut(rest, "\n\t}\n")
				if !ok || !closed || !strings.HasSuffix(body, "\t\tmeta l4proto tcp reject with tcp reset\n\t\treject with icmpx admin-prohibited") ||
					strings.Contains(body, "meta skgid 961 accept") != (chain == "output") {
					t.Errorf("unexpected %s chain for %q/%s:\n%s", chain, iface, lan, body)
				}
			}
		}
	}
}

func TestVerifyTable(t *testing.T) {
	for _, name := range []string{"respect-rules", "bypass", "empty-iface"} {
		if err := VerifyTable(fixture(t, "nft-"+name+".nft"), fixture(t, "nft-readback-"+name+".json")); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	rendered := fixture(t, "nft-respect-rules.nft")
	readback := fixture(t, "nft-readback-respect-rules.json")
	// Handles and formatting can change on every load.
	for _, gid := range []string{"1", "65535"} {
		got := strings.ReplaceAll(readback, "\"right\": 961", "\"right\": "+gid)
		got = strings.ReplaceAll(got, "\"handle\": 2,", "\"handle\": 72,")
		if err := VerifyTable(strings.ReplaceAll(rendered, "961", gid), got); err != nil {
			t.Error(err)
		}
	}
	type entry = map[string]map[string]any
	for _, tc := range []struct {
		name, wantError string
		edit            func([]entry) []entry
	}{
		{"missing output reject", "output", func(e []entry) []entry {
			for i := len(e) - 1; i >= 0; i-- {
				if e[i]["rule"]["chain"] == "output" {
					return slices.Delete(e, i, i+1)
				}
			}
			return e
		}},
		{"extra accept", "forward", func(e []entry) []entry {
			return append(e, entry{"rule": {"family": "inet", "table": "noctis", "chain": "forward", "expr": []any{map[string]any{"accept": nil}}}})
		}},
		{"missing hook", "output", func(e []entry) []entry { delete(e[2]["chain"], "hook"); return e }},
		{"missing priority", "forward", func(e []entry) []entry { delete(e[3]["chain"], "prio"); return e }},
		{"other table", "", func(e []entry) []entry { e[1]["table"]["name"] = "other"; return e }},
		{"dormant table", "", func(e []entry) []entry { e[1]["table"]["flags"] = []string{"dormant"}; return e }},
		{"reordered rules", "output", func(e []entry) []entry { e[4], e[5] = e[5], e[4]; return e }},
		{"wrong verdict", "output", func(e []entry) []entry {
			expr := e[4]["rule"]["expr"].([]any)
			expr[1] = map[string]any{"drop": nil}
			return e
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string][]entry
			if err := json.Unmarshal([]byte(readback), &doc); err != nil {
				t.Fatal(err)
			}
			doc["nftables"] = tc.edit(doc["nftables"])
			b, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyTable(rendered, string(b)); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want failure containing %q", err, tc.wantError)
			}
		})
	}
	if err := VerifyTable(strings.ReplaceAll(rendered, "961", "962"), readback); err == nil {
		t.Error("accepted wrong gateway gid")
	}
}

func TestVerifyTableRejectsGatewayRuleWithoutGID(t *testing.T) {
	rendered := fixture(t, "nft-respect-rules.nft")
	type entry = map[string]map[string]any
	var doc map[string][]entry
	if err := json.Unmarshal([]byte(fixture(t, "nft-readback-respect-rules.json")), &doc); err != nil {
		t.Fatal(err)
	}
	// The gateway rule stays an unconditional accept: the gid match is gone.
	n := 0
	for _, e := range doc["nftables"] {
		expr, ok := e["rule"]["expr"].([]any)
		if !ok || len(expr) != 2 || !strings.Contains(mustJSON(t, expr[0]), `"skgid"`) {
			continue
		}
		e["rule"]["expr"] = expr[1:]
		n++
	}
	if n != 1 {
		t.Fatalf("edited %d gateway rules, want 1", n)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyTable(rendered, string(b)); err == nil {
		t.Fatal("accepted a gateway rule without the gid match")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRenderTableKeepsLocalBridgesReachable(t *testing.T) {
	bridges := []string{`oifname "docker0" accept`, `oifname "br-*" accept`, `oifname "podman*" accept`,
		`oifname "cni-podman*" accept`, `oifname "virbr*" accept`}
	for _, lan := range []string{"respect-rules", "bypass"} {
		for _, iface := range []string{"", CaptureIface} {
			s, err := RenderTable(iface, 961, lan)
			if err != nil {
				t.Fatal(err)
			}
			for _, chain := range []string{"output", "forward"} {
				_, rest, _ := strings.Cut(s, "\tchain "+chain+" {\n")
				body, _, _ := strings.Cut(rest, "\n\t}\n")
				var lines []string
				for _, l := range strings.Split(body, "\n")[1:] {
					lines = append(lines, strings.TrimSpace(l))
				}
				want := append([]string{"ct direction reply accept"}, bridges...)
				start := 0
				if chain == "output" {
					start = slices.Index(lines, "ct direction reply accept")
				}
				if start < 0 || len(lines) < start+len(want) || !slices.Equal(lines[start:start+len(want)], want) {
					t.Errorf("%s chain for %q/%s lacks the ordered local bridge accepts:\n%s", chain, iface, lan, body)
				}
			}
		}
	}
}

func TestVerifyTableRefusesAMissingBridgeRule(t *testing.T) {
	rendered := fixture(t, "nft-respect-rules.nft")
	type entry = map[string]map[string]any
	var doc map[string][]entry
	if err := json.Unmarshal([]byte(fixture(t, "nft-readback-respect-rules.json")), &doc); err != nil {
		t.Fatal(err)
	}
	var kept []entry
	n := 0
	for _, e := range doc["nftables"] {
		if e["rule"]["chain"] == "output" && strings.Contains(mustJSON(t, e["rule"]["expr"]), `"br-*"`) {
			n++
			continue
		}
		kept = append(kept, e)
	}
	if n != 1 {
		t.Fatalf("dropped %d br-* rules, want 1", n)
	}
	doc["nftables"] = kept
	if err := VerifyTable(rendered, mustJSON(t, doc)); err == nil {
		t.Fatal("accepted a readback without the br-* bridge rule")
	}
}
