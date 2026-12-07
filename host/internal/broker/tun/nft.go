package tun

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
)

const (
	NFTTable     = "noctis"
	CaptureIface = "noctis0"
)

type nftObject = map[string]any

// localBridges are the bridges container and VM managers create for networks
// that stay on this machine: Docker (docker0, br-<id>), podman (netavark
// podman<n>, CNI cni-podman<n>) and libvirt (virbr<n>). Traffic to them never
// leaves the machine, so mode 3 lets it pass whatever the LAN policy; what
// those guests send further out is routed into the capture like anything else.
var localBridges = []string{"docker0", "br-*", "podman*", "cni-podman*", "virbr*"}

// Keep the command and its kernel readback together. nft normalizes some
// expressions, including anonymous sets and the default reject verdict.
type nftRule struct {
	line string
	expr []any
}

type nftChain struct {
	name  string
	rules []nftRule
}

func nftChains(iface string, gid int, lan string) []nftChain {
	num := func(n int) json.Number { return json.Number(strconv.Itoa(n)) }
	match := func(op string, left nftObject, right any) nftObject {
		return nftObject{"match": nftObject{"op": op, "left": left, "right": right}}
	}
	meta := func(key string, right any) nftObject {
		return match("==", nftObject{"meta": nftObject{"key": key}}, right)
	}
	ct := func(op, key string, right any) nftObject {
		return match(op, nftObject{"ct": nftObject{"key": key}}, right)
	}
	payload := func(proto, field string, right any) nftObject {
		return match("==", nftObject{"payload": nftObject{"protocol": proto, "field": field}}, right)
	}
	set := func(items ...any) nftObject { return nftObject{"set": items} }
	prefix := func(addr string, bits int) nftObject {
		return nftObject{"prefix": nftObject{"addr": addr, "len": num(bits)}}
	}
	accept := func(line string, matches ...any) nftRule {
		return nftRule{line + " accept", append(matches, nftObject{"accept": nil})}
	}
	icmpReject := func(reason string) nftObject { return nftObject{"reject": nftObject{"type": "icmpx", "expr": reason}} }

	output := []nftRule{
		accept(`oif "lo"`, meta("oif", "lo")),
		// Keep existing inbound sessions reachable while output is restricted.
		accept("ct direction reply", ct("==", "direction", "reply")),
	}
	// The forward chain opens with the same reply rule: a flow someone else
	// opened towards this machine or its guests (a published container port
	// reached from the LAN) must get its answers out.
	forward := []nftRule{accept("ct direction reply", ct("==", "direction", "reply"))}
	for _, name := range localBridges {
		bridge := accept("oifname "+strconv.Quote(name), meta("oifname", name))
		output = append(output, bridge)
		forward = append(forward, bridge)
	}
	if iface != "" {
		tunOut := accept("oifname "+strconv.Quote(iface), meta("oifname", iface))
		output = append(output, tunOut)
		forward = append(forward, tunOut, accept("iifname "+strconv.Quote(iface)+" ct state established,related",
			meta("iifname", iface), ct("in", "state", []any{"established", "related"})))
	}
	linkLocal := payload("ip6", "daddr", set(prefix("fe80::", 10), prefix("ff02::", 16)))
	const linkDaddr = "ip6 daddr { fe80::/10, ff02::/16 } "
	output = append(output,
		accept("meta skgid "+strconv.Itoa(gid), meta("skgid", num(gid))),
		accept("udp sport 68 udp dport 67", payload("udp", "sport", num(68)), payload("udp", "dport", num(67))),
		accept(linkDaddr+"udp sport 546 udp dport 547", linkLocal, payload("udp", "sport", num(546)), payload("udp", "dport", num(547))),
		accept(linkDaddr+"icmpv6 type { nd-router-solicit, nd-neighbor-solicit, nd-neighbor-advert }",
			linkLocal, payload("icmpv6", "type", set("nd-router-solicit", "nd-neighbor-solicit", "nd-neighbor-advert"))),
		accept("ip6 daddr ff02::16 icmpv6 type mld2-listener-report", payload("ip6", "daddr", "ff02::16"), payload("icmpv6", "type", "mld2-listener-report")),
		accept("ip daddr 224.0.0.22 ip protocol igmp", payload("ip", "daddr", "224.0.0.22"), payload("ip", "protocol", "igmp")),
		accept("ip daddr 224.0.0.251 udp dport 5353", payload("ip", "daddr", "224.0.0.251"), payload("udp", "dport", num(5353))),
		accept("ip6 daddr ff02::fb udp dport 5353", payload("ip6", "daddr", "ff02::fb"), payload("udp", "dport", num(5353))),
	)
	if lan == "bypass" {
		output = append(output, nftRule{"meta l4proto { tcp, udp } th dport { 53, 853 } reject",
			[]any{meta("l4proto", set("tcp", "udp")), payload("th", "dport", set(num(53), num(853))), icmpReject("port-unreachable")}})
		lanRules := []nftRule{
			accept("ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16 }",
				payload("ip", "daddr", set(prefix("10.0.0.0", 8), prefix("169.254.0.0", 16), prefix("172.16.0.0", 12), prefix("192.168.0.0", 16)))),
			accept("ip6 daddr { fc00::/7, fe80::/10 }", payload("ip6", "daddr", set(prefix("fc00::", 7), prefix("fe80::", 10)))),
		}
		output = append(output, lanRules...)
		forward = append(forward, lanRules...)
	}
	end := []nftRule{
		{"meta l4proto tcp reject with tcp reset", []any{meta("l4proto", "tcp"), nftObject{"reject": nftObject{"type": "tcp reset"}}}},
		{"reject with icmpx admin-prohibited", []any{icmpReject("admin-prohibited")}},
	}
	return []nftChain{{"output", append(output, end...)}, {"forward", append(forward, end...)}}
}

// RenderTable emits one replacement transaction. Creating the empty table
// first also lets the delete succeed on the very first load.
func RenderTable(iface string, gatewayGID int, lan string) (string, error) {
	if iface != "" && iface != CaptureIface {
		return "", fmt.Errorf("nft: unknown capture interface %q", iface)
	}
	if gatewayGID < 1 || gatewayGID > 65535 {
		return "", fmt.Errorf("nft: gateway gid %d is outside 1-65535", gatewayGID)
	}
	if lan != "respect-rules" && lan != "bypass" {
		return "", fmt.Errorf("nft: unknown lan policy %q", lan)
	}
	return nftScript(nftChains(iface, gatewayGID, lan)), nil
}

func nftScript(chains []nftChain) string {
	var b strings.Builder
	const table = "table inet " + NFTTable
	b.WriteString(table + " {}\ndelete " + table + "\n" + table + " {\n")
	for _, c := range chains {
		fmt.Fprintf(&b, "\tchain %s {\n\t\ttype filter hook %s priority filter; policy accept;\n", c.name, c.name)
		for _, r := range c.rules {
			b.WriteString("\t\t" + r.line + "\n")
		}
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// The caller supplies a RenderTable result. Recover its three inputs, then
// require the entire canonical script so an incomplete policy cannot verify.
func renderedChains(rendered string) ([]nftChain, error) {
	iface, lan := "", "respect-rules"
	if strings.Contains(rendered, `oifname "`+CaptureIface+`"`) {
		iface = CaptureIface
	}
	if strings.Contains(rendered, "th dport { 53, 853 }") {
		lan = "bypass"
	}
	_, rest, _ := strings.Cut(rendered, "\t\tmeta skgid ")
	group, _, _ := strings.Cut(rest, " ")
	gid, err := strconv.Atoi(group)
	if err != nil || gid < 1 || gid > 65535 {
		return nil, fmt.Errorf("nft: missing or invalid rendered gateway gid")
	}
	chains := nftChains(iface, gid, lan)
	if nftScript(chains) != rendered {
		return nil, fmt.Errorf("nft: unrecognized rendered table")
	}
	return chains, nil
}

// VerifyTable checks both base chains and every expression in evaluation order.
// Kernel handles and comments do not affect filtering.
func VerifyTable(rendered, readBackJSON string) error {
	chains, err := renderedChains(rendered)
	if err != nil {
		return err
	}
	var doc struct {
		NFTables []map[string]nftObject `json:"nftables"`
	}
	d := json.NewDecoder(strings.NewReader(readBackJSON))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		return fmt.Errorf("nft: invalid table readback: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("nft: trailing data in table readback")
	}

	want := map[string][]nftRule{}
	for _, c := range chains {
		want[c.name] = c.rules
	}
	tableSeen := false
	seen := map[string]bool{}
	count := map[string]int{}
	for _, entry := range doc.NFTables {
		if len(entry) != 1 {
			return fmt.Errorf("nft: malformed table entry")
		}
		for kind, obj := range entry {
			delete(obj, "handle")
			delete(obj, "comment")
			switch kind {
			case "metainfo":
				continue
			case "table":
				if tableSeen || !reflect.DeepEqual(obj, nftObject{"family": "inet", "name": NFTTable}) {
					return fmt.Errorf("nft: unexpected table definition")
				}
				tableSeen = true
			case "chain":
				name, _ := obj["name"].(string)
				base := nftObject{"family": "inet", "table": NFTTable, "name": name, "type": "filter", "hook": name, "prio": json.Number("0"), "policy": "accept"}
				if want[name] == nil || seen[name] || !reflect.DeepEqual(obj, base) {
					return fmt.Errorf("nft: unexpected %q chain definition", name)
				}
				seen[name] = true
			case "rule":
				name, _ := obj["chain"].(string)
				i := count[name]
				if i >= len(want[name]) {
					return fmt.Errorf("nft: unexpected rule %d in %q", i+1, name)
				}
				r := want[name][i]
				expected := nftObject{"family": "inet", "table": NFTTable, "chain": name, "expr": r.expr}
				if !reflect.DeepEqual(obj, expected) {
					return fmt.Errorf("nft: %s rule %d differs from %q", name, i+1, r.line)
				}
				count[name]++
			default:
				return fmt.Errorf("nft: unexpected table object %q", kind)
			}
		}
	}
	if !tableSeen {
		return fmt.Errorf("nft: missing inet %s table", NFTTable)
	}
	for _, c := range chains {
		if !seen[c.name] {
			return fmt.Errorf("nft: missing %s chain", c.name)
		}
		if count[c.name] != len(c.rules) {
			return fmt.Errorf("nft: %s has %d rules, want %d", c.name, count[c.name], len(c.rules))
		}
	}
	return nil
}
