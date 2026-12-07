package tun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// captureTable is the routing table the capture core's policy rules point at.
const captureTable = "2022"

// maxRuleDels bounds the removal loop: a core installs about a dozen rules, so a
// runaway means `ip` keeps succeeding without the rules going away.
const maxRuleDels = 64

// NewRouteCleaner removes every policy rule pointing at the capture's routing table (2022), IPv4 and IPv6,
// and checks none is left. A core that stops cleanly removes its rules itself; one that was killed leaves
// them, and with the table empty the machine's traffic falls through to main. sing-box also leaves rules
// that point elsewhere (a goto, a nop, a DNS exception into main) between priorities 9000 and 9010; those
// shapes, and only those, are removed too.
func NewRouteCleaner(ip Runner) func() error {
	families := []string{"-4", "-6"}
	return func() error {
		ctx := context.Background()
		var absent []string // families the kernel does not have
		for _, fam := range families {
			for n := 0; ; n++ {
				_, stderr, err := ip(ctx, "", fam, "rule", "del", "table", captureTable)
				if err != nil {
					if strings.Contains(stderr, "No such file or directory") {
						break
					}
					// ipv6.disable=1: there is no IPv6 to hold a rule, and failing here
					// would keep the filter, and the machine offline, for good.
					if fam == "-6" && strings.Contains(stderr, "Address family not supported by protocol") {
						absent = append(absent, fam)
						break
					}
					return fmt.Errorf("ip %s rule del table %s: %w: %s", fam, captureTable, err, strings.TrimSpace(stderr))
				}
				if n >= maxRuleDels {
					return fmt.Errorf("too many routing rules of the capture")
				}
			}
		}
		dels := 0
		for _, fam := range families {
			if slices.Contains(absent, fam) {
				continue
			}
			rules, err := showRules(ctx, ip, fam)
			if err != nil {
				return err
			}
			var shapes []coreRule
			for _, r := range rules {
				if r.otherShape() {
					shapes = append(shapes, r)
				}
			}
			for _, r := range shapes {
				if dels++; dels > maxRuleDels {
					return fmt.Errorf("too many routing rules of the capture")
				}
				_, stderr, err := ip(ctx, "", r.delArgs(fam)...)
				if err != nil && !strings.Contains(stderr, "No such file or directory") {
					return fmt.Errorf("ip %s rule del pref %d: %w: %s", fam, r.Priority, err, strings.TrimSpace(stderr))
				}
			}
			if len(shapes) > 0 {
				if rules, err = showRules(ctx, ip, fam); err != nil {
					return err
				}
			}
			left := 0
			for _, r := range rules {
				if r.Table == captureTable || r.otherShape() {
					left++
				}
			}
			if left > 0 {
				return fmt.Errorf("%d routing rule(s) of the capture are still in place", left)
			}
		}
		return nil
	}
}

// replyRulePref is ahead of the capture core's own rules (sing-box numbers them
// from 9000), so the lookup below is answered before the core's goto skips it.
const replyRulePref = "8990"

// NewReplyRule adds the IPv6 policy rule that routes lookups from the capture's
// own address back into the capture's table: `from <captureInet6> iif lo lookup
// 2022`, at replyRulePref. sing-box installs the same rule behind its own
// `from 8000::/1 iif lo goto` and so never reaches it; a reverse-path filter
// (firewalld's IPv6_rpfilter, on by default) looks a reply's source up exactly
// that way and, finding no route, drops every IPv6 reply on the capture's
// interface. It points at table 2022, so the teardown's sweep removes it.
func NewReplyRule(ip Runner) func() error {
	// The network, as `ip rule show` prints it: the rule is the core's own, which
	// names the /126, not the interface's address in it.
	from := netip.MustParsePrefix(captureInet6).Masked().String()
	return func() error {
		_, stderr, err := ip(context.Background(), "", "-6", "rule", "add", "pref", replyRulePref, "from", from, "iif", "lo", "lookup", captureTable)
		if err == nil {
			return nil
		}
		// A rule a crashed broker left, or ipv6.disable=1: nothing to add.
		if strings.Contains(stderr, "File exists") || strings.Contains(stderr, "Address family not supported by protocol") {
			return nil
		}
		return fmt.Errorf("ip -6 rule add pref %s from %s iif lo lookup %s: %w: %s", replyRulePref, from, captureTable, err, strings.TrimSpace(stderr))
	}
}

// coreRule is one `ip -j rule show` entry, with the keys the cleaner reads. The
// rest stays raw: `"nop":null` and `"not":null` carry their meaning in the key
// alone, which a typed field cannot tell from an absent one.
type coreRule struct {
	Priority          int    `json:"priority"`
	Src               string `json:"src"`
	SrcLen            *int   `json:"srclen"`
	Iif               string `json:"iif"`
	Dport             *int   `json:"dport"`
	Table             string `json:"table"`
	Goto              *int   `json:"goto"`
	SuppressPrefixlen *int   `json:"suppress_prefixlen"`
	keys              map[string]json.RawMessage
}

func (r *coreRule) UnmarshalJSON(b []byte) error {
	type plain coreRule
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return err
	}
	return json.Unmarshal(b, &r.keys)
}

func (r coreRule) has(key string) bool {
	_, ok := r.keys[key]
	return ok
}

// otherShape reports whether the rule is one the capture core installs without
// pointing at its table: a goto to 9010, the nop at 9010, or the DNS exception
// into main. Any other rule, at any priority, is another program's.
func (r coreRule) otherShape() bool {
	if r.Priority < 9000 || r.Priority > 9010 {
		return false
	}
	switch {
	case r.Goto != nil:
		return *r.Goto == 9010
	case r.has("nop"):
		return true
	}
	return r.has("not") && r.Dport != nil && *r.Dport == 53 && r.Table == "main" && r.SuppressPrefixlen != nil && *r.SuppressPrefixlen == 0
}

// delArgs rebuilds the rule from its JSON as the `ip rule del` selector.
func (r coreRule) delArgs(fam string) []string {
	args := []string{fam, "rule", "del", "pref", strconv.Itoa(r.Priority)}
	if r.has("not") {
		args = append(args, "not")
	}
	if r.Src != "all" {
		from := r.Src
		if r.SrcLen != nil {
			from += "/" + strconv.Itoa(*r.SrcLen)
		}
		args = append(args, "from", from)
	}
	if r.Iif != "" {
		args = append(args, "iif", r.Iif)
	}
	if r.Dport != nil {
		args = append(args, "dport", strconv.Itoa(*r.Dport))
	}
	switch {
	case r.Goto != nil:
		args = append(args, "goto", strconv.Itoa(*r.Goto))
	case r.has("nop"):
		args = append(args, "nop")
	default:
		args = append(args, "lookup", r.Table)
		if r.SuppressPrefixlen != nil {
			// The JSON key drops the "th" the ip(8) keyword has.
			args = append(args, "suppress_prefixlength", strconv.Itoa(*r.SuppressPrefixlen))
		}
	}
	return args
}

func showRules(ctx context.Context, ip Runner, fam string) ([]coreRule, error) {
	out, stderr, err := ip(ctx, "", "-j", fam, "rule", "show")
	if err != nil {
		return nil, fmt.Errorf("ip -j %s rule show: %w: %s", fam, err, strings.TrimSpace(stderr))
	}
	var rules []coreRule
	if err := json.Unmarshal([]byte(out), &rules); err != nil {
		return nil, fmt.Errorf("ip -j %s rule show: %w", fam, err)
	}
	return rules, nil
}
