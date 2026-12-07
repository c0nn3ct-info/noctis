package tun

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"noctis/internal/privileged"
)

// Anchor is the broker's own pf anchor. The stock /etc/pf.conf already
// evaluates `anchor "com.apple/*"`, so the system file is never edited.
const Anchor = "com.apple/noctis"

// Runner runs pfctl with the given stdin and returns stdout and stderr apart:
// the rules are read from stdout only, and `pfctl -E` prints its token on
// stderr. A seam: tests answer from a table and no real filter is touched.
type Runner func(ctx context.Context, stdin string, args ...string) (stdout, stderr string, err error)

// PF is everything the broker does to the packet filter.
type PF interface {
	Render(iface string, gatewayGID int, lan string) (string, error)
	Verify(rendered, readBack string) error
	Enable() (token string, err error)
	Load(anchor, rules string) error
	Rules(anchor string) (string, error)
	Flush(anchor string) error
	Release(token string) error
	KillStates(policy string) error
	// Hooked fails unless the main ruleset evaluates com.apple/* anchors, so a
	// loaded anchor pf never reaches is not mistaken for a working filter.
	Hooked() error
	// Enabled reports whether the packet filter is switched on at all; a
	// loaded anchor does nothing while pf is off.
	Enabled() (bool, error)
}

var (
	utunName = regexp.MustCompile(`^utun[0-9]+$`)
	tokenRe  = regexp.MustCompile(`(?m)^\s*Token\s*:\s*([0-9]+)\s*$`)
	digits   = regexp.MustCompile(`^[0-9]+$`)
	pfStatus = regexp.MustCompile(`(?m)^Status:\s+(Enabled|Disabled)\b`)
)

// dnsBlockPorts are the ports bypass keeps clear DNS off the LAN on: 53, and 853
// (DNS over TLS), which is equally a lookup the capture's DNS hijack must see.
var dnsBlockPorts = []string{"53", "853"}

const (
	blockInet  = "block return out quick inet all"
	blockInet6 = "block return out quick inet6 all"
	// inboundRule is the anchor's one inbound rule, rendered and read back alike.
	inboundRule = "pass in all flags any keep state"
)

// RenderAnchor renders the anchor's rules, or refuses an interface, gid or lan
// value it does not accept. The broker calls this form: an error can never be
// mistaken for an empty ruleset. The rules are brace-free, one per element and
// each family explicit, so pfctl prints them back one for one and a failure
// names a single rule.
//
// An empty iface renders the anchor with no utun rule at all. It is what is
// loaded while the capture starts, before the kernel has named its utun: only
// loopback, the gateway's gid and the link-local protocols leave.
func RenderAnchor(iface string, gatewayGID int, lan string) (string, error) {
	if iface != "" && !utunName.MatchString(iface) {
		return "", fmt.Errorf("pf: %q is not a utun interface", iface)
	}
	if gatewayGID < 1 || gatewayGID > 65535 {
		return "", fmt.Errorf("pf: gateway gid %d is outside 1-65535", gatewayGID)
	}
	if lan != "respect-rules" && lan != "bypass" {
		return "", fmt.Errorf("pf: unknown lan policy %q", lan)
	}
	var b strings.Builder
	w := func(s string) { b.WriteString(s + "\n") }
	gid := strconv.Itoa(gatewayGID)
	w("# noctis fail-closed anchor: every outbound rule quick, one inbound rule.")
	// Stateless on loopback: pf adds `flags S/SA keep state` to a tcp pass by
	// default, so a connection already open on 127.0.0.1 when the anchor loads
	// (or whose state `KillStates` removes at filter-up) has no state and a
	// mid-stream packet does not match the SYN-only flag. It would fall through
	// to the block rules and be reset. `no state` passes every packet on its own
	// merits, so existing local flows (dev servers, the TUI's own sockets)
	// survive mode start.
	w("pass out quick on lo0 all no state")
	// The utun rule is stateless for the opposite reason: no flow predates the
	// interface, but sing-box's system stack ends the app's connection on the
	// tun's own subnet, so the SYN-ACK leaves on the utun with no state behind it
	// and a stateful `flags S/SA` pass does not match it. It fell to the blocks
	// and every connection hung in SYN_RCVD (the first root run, Task 13).
	if iface != "" {
		w("pass out quick on " + iface + " all no state")
	}
	// Connections the other side opens. pf keeps state only for a packet a rule
	// passed with keep state, and the stock pf.conf passes nothing, so without
	// this the reply to an inbound SYN (and every packet of a flow already open
	// when the filter came up) left with no state and met the blocks below: SSH,
	// Screen Sharing and local servers stopped answering, and the SSH session
	// that started mode 3 was cut, under either LAN policy (macOS 27.2.1 guest,
	// 2026-12-07). `flags any` lets an open flow pick its state up again from its
	// next inbound packet. It matches no outbound packet, and a state it makes
	// carries only that flow's replies to the peer that sent the packet, so no
	// connection this machine opens leaves by it (linux: `ct direction reply
	// accept`, the same reach). It is not quick, so a later inbound rule of the
	// user's own still decides.
	w(inboundRule)
	// pf matches user and group only for tcp and udp, so the gateway's
	// icmp and other protocols are not covered by these rules.
	w("pass out quick proto tcp group " + gid)
	w("pass out quick proto udp group " + gid)
	// User processes may bind ports 68 and 546 on macOS, so the link-local
	// protocols are pinned to their destinations, not only to their ports.
	// DHCPv4 is allowed to the broadcast address only: a unicast renewal to the
	// server fails, and the client falls back to broadcast at rebind.
	w("pass out quick inet proto udp from any port 68 to 255.255.255.255 port 67")
	w("pass out quick inet6 proto udp from any port 546 to ff02::1:2 port 547")
	for _, dst := range []string{"fe80::/10", "ff02::/16"} {
		for _, t := range []string{"neighbrsol", "neighbradv", "routersol"} {
			w("pass out quick inet6 proto icmp6 from any to " + dst + " icmp6-type " + t)
		}
	}
	w("pass out quick inet6 proto icmp6 from any to ff02::16 icmp6-type 143")
	// IGMPv3 reports carry the Router Alert option, and pf drops a packet with
	// IP options unless the rule passing it allows them.
	w("pass out quick inet proto igmp from any to 224.0.0.22 allow-opts")
	w("pass out quick inet proto udp to 224.0.0.251 port 5353")
	w("pass out quick inet6 proto udp to ff02::fb port 5353")
	if lan == "bypass" {
		// Clear DNS never leaves for a LAN resolver. A resolver the capture does not
		// route (one the network changed to mid-capture) and a scoped query (bound to
		// its interface, so it ignores the utun route) would otherwise take the LAN
		// passes below. The gateway's gid passes are earlier and quick, so its own
		// lookups are unaffected, and mDNS (5353) is another port. Respect-rules has
		// no LAN pass for these to precede: its final blocks already stop them.
		for _, p := range dnsBlockPorts {
			for _, proto := range []string{"tcp", "udp"} {
				w("block return out quick proto " + proto + " to any port " + p)
			}
		}
		for _, n := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"} {
			w("pass out quick inet to " + n)
		}
		for _, n := range []string{"fc00::/7", "fe80::/10"} {
			w("pass out quick inet6 to " + n)
		}
	}
	// return, not drop: an app fails at once, and the reply is made locally so
	// no packet leaves the machine.
	w(blockInet)
	w(blockInet6)
	return b.String(), nil
}

// checkRuleset is what Load demands of the rules before pfctl sees them: a
// ruleset that is empty or does not end in the two block rules would replace
// the anchor with something open.
func checkRuleset(rules string) error {
	l := ruleLines(rules)
	if len(l) < 3 || l[len(l)-2] != blockInet || l[len(l)-1] != blockInet6 {
		return fmt.Errorf("pf: refusing a ruleset that does not end in the block rules")
	}
	return nil
}

func ruleLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

func hasField(line, f string) bool {
	for _, x := range strings.Fields(line) {
		if x == f {
			return true
		}
	}
	return false
}

// onInterface is the interface a rule names with `on <iface>`, or "".
func onInterface(rule string) string {
	f := strings.Fields(rule)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "on" {
			return f[i+1]
		}
	}
	return ""
}

// renderedUTUN is the utun the rendered anchor passes, or "" for the anchor
// loaded before the kernel has named it.
func renderedUTUN(rendered string) string {
	for _, l := range ruleLines(rendered) {
		if i := onInterface(l); strings.HasPrefix(i, "utun") {
			return i
		}
	}
	return ""
}

// VerifyLoaded checks what pfctl read back against what was rendered. pfctl
// prints rules normalised and may merge addresses into tables, so the text is
// not compared. The check is structural: every rule is out and quick but the one
// inbound rule, which reads back exactly as rendered, the first is on lo0, the
// rules end in the two blocks with no pass after the first of them, and the pass
// count is between one and what was rendered. Task 3 pins the real printed form.
func VerifyLoaded(rendered, readBack string) error {
	got := ruleLines(readBack)
	if len(got) < 3 {
		return fmt.Errorf("pf: %d rules loaded", len(got))
	}
	inbound := 0
	for _, l := range got {
		if l == inboundRule {
			inbound++
			continue
		}
		if !hasField(l, "out") || !hasField(l, "quick") {
			return fmt.Errorf("pf: a loaded rule is not out and quick")
		}
	}
	// Without it, inbound connections and the session that started mode 3 are cut.
	if inbound != 1 {
		return fmt.Errorf("pf: %d inbound rules loaded, want 1", inbound)
	}
	if !strings.HasPrefix(got[0], "pass ") || !strings.Contains(" "+got[0]+" ", " on lo0 ") {
		return fmt.Errorf("pf: the first loaded rule is not on lo0")
	}
	// The loopback rule must read back stateless: pf adds `flags S/SA keep state`
	// to a tcp pass it was not told otherwise, and that is what resets a flow
	// that is already open on 127.0.0.1.
	if !strings.Contains(" "+got[0]+" ", " no state ") || strings.Contains(got[0], "keep state") ||
		strings.Contains(got[0], "flags") {
		return fmt.Errorf("pf: the lo0 rule did not load stateless")
	}
	// So must the utun rule, whenever one is loaded: a stateful pass does not
	// match the system stack's SYN-ACK on the tun's subnet.
	for _, l := range got {
		if strings.Contains(l, " on utun") &&
			(!strings.Contains(" "+l+" ", " no state ") || strings.Contains(l, "keep state") || strings.Contains(l, "flags")) {
			return fmt.Errorf("pf: the utun rule did not load stateless")
		}
	}
	// And it must be the rendered utun, and no other interface but lo0 may be
	// named: a read-back that passes a different interface than the one this
	// capture runs on is not what was loaded.
	want := renderedUTUN(rendered)
	seenUTUN := false
	for _, l := range got {
		iface := onInterface(l)
		switch {
		case iface == "" || iface == "lo0":
		case iface == want && want != "":
			seenUTUN = true
		default:
			return fmt.Errorf("pf: a loaded rule is on %s, not the rendered utun or lo0", iface)
		}
	}
	if want != "" && !seenUTUN {
		return fmt.Errorf("pf: the rendered utun rule for %s was not read back", want)
	}
	n := len(got)
	if !strings.HasPrefix(got[n-2], "block return out quick inet ") ||
		!strings.HasPrefix(got[n-1], "block return out quick inet6 ") {
		return fmt.Errorf("pf: the anchor does not end in its block rules")
	}
	passes, blocked := 0, false
	dnsAt := map[string]int{}
	bypass := renderedHasDNSBlocks(rendered)
	firstDNS, lastDNS, firstLAN, lastGroup := -1, -1, -1, -1
	for i, l := range got {
		if k, ok := dnsBlockKey(l); ok && bypass {
			// A pass may follow these: they sit before the LAN passes on purpose.
			dnsAt[k] = i
			if firstDNS < 0 {
				firstDNS = i
			}
			lastDNS = i
			continue
		}
		if hasField(l, "group") {
			lastGroup = i
		}
		// A pass with neither a protocol nor an interface is one of the LAN passes.
		if firstLAN < 0 && strings.HasPrefix(l, "pass ") && !hasField(l, "proto") && !hasField(l, "on") && l != inboundRule {
			firstLAN = i
		}
		switch {
		case strings.HasPrefix(l, "block "):
			blocked = true
		case blocked:
			return fmt.Errorf("pf: a rule follows the block rules")
		case strings.HasPrefix(l, "pass "):
			passes++
		}
	}
	rp := 0
	for _, l := range ruleLines(rendered) {
		if strings.HasPrefix(l, "pass ") {
			rp++
		}
	}
	// The first rule is a pass, so there is at least one.
	if passes > rp {
		return fmt.Errorf("pf: %d pass rules loaded, %d rendered", passes, rp)
	}
	// Under bypass the clear-DNS blocks must all be there, behind the gateway's
	// own passes (or its lookups would be blocked) and in front of the LAN passes
	// (or they would block nothing).
	if bypass {
		for _, k := range dnsBlockKeys() {
			if _, ok := dnsAt[k]; !ok {
				return fmt.Errorf("pf: the bypass anchor did not load its block of clear DNS (%s)", k)
			}
		}
		if firstDNS < lastGroup {
			return fmt.Errorf("pf: a block of clear DNS comes before the gateway's passes")
		}
		if firstLAN >= 0 && lastDNS > firstLAN {
			return fmt.Errorf("pf: a block of clear DNS comes after a LAN pass")
		}
	}
	return nil
}

// dnsBlockKeys are the "proto port" pairs the bypass anchor blocks.
func dnsBlockKeys() []string {
	var ks []string
	for _, p := range dnsBlockPorts {
		for _, proto := range []string{"tcp", "udp"} {
			ks = append(ks, proto+" "+p)
		}
	}
	return ks
}

// dnsBlockKey is the "proto port" of a loaded clear-DNS block, in the one form pf
// prints the rendered rule (`block return out quick proto tcp from any to any
// port = 53`). A block for a narrower destination is not it: it would leave the
// rest of the LAN's port 53 to the LAN passes (review m3).
func dnsBlockKey(l string) (string, bool) {
	for _, k := range dnsBlockKeys() {
		kf := strings.Fields(k)
		if l == "block return out quick proto "+kf[0]+" from any to any port = "+kf[1] {
			return k, true
		}
	}
	return "", false
}

func renderedHasDNSBlocks(rendered string) bool {
	for _, l := range ruleLines(rendered) {
		if strings.HasPrefix(l, "block return out quick proto ") {
			return true
		}
	}
	return false
}

type pf struct{ run Runner }

// NewPF returns the pfctl wrapper. A nil runner means the real one, which exists
// only on darwin; elsewhere every method reports ErrUnsupported.
func NewPF(run Runner) PF {
	if run == nil {
		run = realRunner()
	}
	if run == nil {
		return unsupportedPF{}
	}
	return &pf{run: run}
}

// do runs pfctl. The error names the arguments, with an enable token left out:
// it is the handle on the machine's pf, and logs travel.
func (p *pf) do(stdin string, args ...string) (string, string, error) {
	stdout, stderr, err := p.run(context.Background(), stdin, args...)
	if err != nil {
		shown := append([]string(nil), args...)
		for i := 1; i < len(shown); i++ {
			if shown[i-1] == "-X" {
				shown[i] = "<token>"
			}
		}
		return stdout, stderr, fmt.Errorf("pfctl %s: %w: %s", strings.Join(shown, " "), err, strings.TrimSpace(stderr))
	}
	return stdout, stderr, nil
}

func ownAnchor(a string) error {
	if a != Anchor {
		return fmt.Errorf("pf: refusing anchor %q", a)
	}
	return nil
}

func (p *pf) Render(iface string, gatewayGID int, lan string) (string, error) {
	return RenderAnchor(iface, gatewayGID, lan)
}

func (p *pf) Verify(rendered, readBack string) error {
	return VerifyLoaded(rendered, readBack)
}

func (p *pf) Enable() (string, error) {
	stdout, stderr, err := p.do("", "-E")
	if err != nil {
		return "", err
	}
	for _, out := range []string{stderr, stdout} {
		if m := tokenRe.FindStringSubmatch(out); m != nil {
			return m[1], nil
		}
	}
	return "", fmt.Errorf("pfctl -E gave no token")
}

func (p *pf) Load(anchor, rules string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	if err := checkRuleset(rules); err != nil {
		return err
	}
	_, _, err := p.do(rules, "-a", anchor, "-f", "-")
	return err
}

func (p *pf) Rules(anchor string) (string, error) {
	if err := ownAnchor(anchor); err != nil {
		return "", err
	}
	out, _, err := p.do("", "-a", anchor, "-s", "rules")
	return out, err
}

func (p *pf) Enabled() (bool, error) {
	stdout, stderr, err := p.do("", "-s", "info")
	if err != nil {
		return false, err
	}
	// Which stream carries the Status line is not pinned down (pfctl's ALTQ
	// warnings go to stderr), so both are read, as Enable reads both.
	for _, out := range []string{stdout, stderr} {
		if m := pfStatus.FindStringSubmatch(out); m != nil {
			return m[1] == "Enabled", nil
		}
	}
	return false, fmt.Errorf("pfctl -s info: no Status line")
}

func (p *pf) Hooked() error {
	out, _, err := p.do("", "-s", "rules")
	if err != nil {
		return err
	}
	// Only a line that is a filter anchor counts. A scrub-, nat-, rdr- or
	// dummynet-anchor of the same name sits on the same line shape but never
	// filters, and a label or a comment can carry the words anywhere.
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "anchor" && f[1] == `"com.apple/*"` {
			return nil
		}
	}
	return fmt.Errorf(`pf: the main ruleset does not evaluate anchor "com.apple/*"`)
}

func (p *pf) Flush(anchor string) error {
	if err := ownAnchor(anchor); err != nil {
		return err
	}
	_, _, err := p.do("", "-a", anchor, "-F", "all")
	return err
}

func (p *pf) Release(token string) error {
	if !digits.MatchString(token) {
		return fmt.Errorf("pf: not an enable token")
	}
	_, _, err := p.do("", "-X", token)
	return err
}

// KillStates drops pf states so flows opened before the filter existed do not
// outlive it. "foreign" kills every state: the broker calls it right after the
// filter is up and before the capture core starts, when no legitimate state
// exists yet.
func (p *pf) KillStates(policy string) error {
	switch policy {
	case "none":
		return nil
	case "foreign":
		for _, cidr := range []string{"0.0.0.0/0", "::/0"} {
			if _, _, err := p.do("", "-k", cidr); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("pf: unknown state policy %q", policy)
}

type unsupportedPF struct{}

func (unsupportedPF) Render(string, int, string) (string, error) {
	return "", privileged.ErrUnsupported
}
func (unsupportedPF) Verify(string, string) error  { return privileged.ErrUnsupported }
func (unsupportedPF) Enable() (string, error)      { return "", privileged.ErrUnsupported }
func (unsupportedPF) Load(string, string) error    { return privileged.ErrUnsupported }
func (unsupportedPF) Rules(string) (string, error) { return "", privileged.ErrUnsupported }
func (unsupportedPF) Flush(string) error           { return privileged.ErrUnsupported }
func (unsupportedPF) Release(string) error         { return privileged.ErrUnsupported }
func (unsupportedPF) KillStates(string) error      { return privileged.ErrUnsupported }
func (unsupportedPF) Hooked() error                { return privileged.ErrUnsupported }
func (unsupportedPF) Enabled() (bool, error)       { return false, privileged.ErrUnsupported }
