package tun

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// A resolver that DHCP supplies is interface-scoped in mDNSResponder
// (`if_index : 14 (en0)` in `scutil --dns`): its queries are made on a socket
// bound to the physical interface, which ignores the utun host routes the capture
// installs, takes the path to en0 and meets the filter. Every lookup by name then
// fails on a network whose DNS comes from DHCP alone, though the capture is up
// (Task 13 final fix wave, scenario router-gw-dns-dhcp). The filter does not get a
// pass for it: that would be clear-text DNS from a process the capture does not
// own. The system's DNS is pointed at the capture instead, for as long as mode 3
// holds the machine (ADR 0006).
//
// The mechanism is a service entry of the broker's own, with a supplemental
// match-all resolver that sorts ahead of every service's default one:
//
//	State:/Network/Service/NoctisTun/DNS
//	  ServerAddresses = (172.19.0.2)
//	  SupplementalMatchDomains = ("")
//	  SupplementalMatchOrders = 1
//
// Measured as root on this Mac (ADR 0006): overriding the primary service's
// State key changes nothing when the DNS servers are set by hand, because the
// Setup entry wins; writing State:/Network/Global/DNS changes nothing, it is
// configd's output; the supplemental entry becomes resolver #1 of `scutil --dns`
// with manual servers and with DHCP's, the system's own default resolver follows
// as #2, and dscacheutil answers from it.
//
// Why it stays first: configd gives a supplemental resolver the base order
// DEFAULT_SEARCH_ORDER/2 + (DEFAULT_SEARCH_ORDER/1000)*i, pushed back by the number
// of services when the entry is outside the service order (measured here: 102200),
// while a primary service's default resolver sorts at DEFAULT_SEARCH_ORDER (200000).
// The position comes from that formula, not from SupplementalMatchOrders = 1, so a
// new primary service (a network switch) leaves it first. A service that carries
// an explicit DNS SearchOrder below about 102200 (some VPN clients and
// configuration profiles set one) would sort ahead of it. Lookups then go to a
// resolver the filter does not pass and are blocked until a retry, never leaked.
const (
	// DNSOverrideKey is the dynamic-store key of the broker's own entry. Nothing
	// else writes it, so removing it is restoring: the original is absence.
	DNSOverrideKey = "State:/Network/Service/NoctisTun/DNS"
	// DNSOverrideAddress is where the system's queries go: the far end of the
	// capture's /30. It routes via the utun, and the capture's DNS hijack answers
	// whatever reaches port 53 there.
	DNSOverrideAddress = "172.19.0.2"
)

// DNSBackendResolved points systemd-resolved's capture link at the capture. It is the
// only Linux backend: without resolved every query already reaches the capture, so
// nothing else needs overriding (measured, spike L3).
const DNSBackendResolved = "resolved"

// ErrNoDNSOverride is WantDNS saying this machine needs no override: its DNS already reaches the capture.
var ErrNoDNSOverride = errors.New("no DNS override is needed on this system")

// DNSOverride records how to undo a capture's DNS change. The empty backend
// denotes scutil so journals from earlier macOS brokers remain readable.
type DNSOverride struct {
	Key     string
	Address string
	Backend string `json:",omitempty"`
	Link    string `json:",omitempty"`
}

// WantedDNSOverride is the macOS broker's supplemental resolver.
func WantedDNSOverride() DNSOverride {
	return DNSOverride{Key: DNSOverrideKey, Address: DNSOverrideAddress}
}

// DNSApplyFunc writes the override and checks that the system's resolver uses it.
type DNSApplyFunc func(DNSOverride) error

// DNSRestoreFunc removes the override and checks that it went. Removing one
// that is not there succeeds.
type DNSRestoreFunc func(DNSOverride) error

// The scripts scutil reads on stdin. Nothing in them is chosen by a client or
// read from a record: they are built from the two constants above.
const (
	applyScript = "d.init\n" +
		"d.add ServerAddresses * " + DNSOverrideAddress + "\n" +
		"d.add SupplementalMatchDomains * \"\"\n" +
		"d.add SupplementalMatchOrders # 1\n" +
		"set " + DNSOverrideKey + "\n"
	restoreScript = "remove " + DNSOverrideKey + "\n"
	// showScript reads the key back: once removed, the store answers "No such key".
	showScript = "show " + DNSOverrideKey + "\n"
)

// Package vars so tests can shorten them: how long to wait for configd to
// publish the change in `scutil --dns`, and how often to look.
var (
	dnsSettle = 3 * time.Second
	dnsPoll   = 100 * time.Millisecond
)

var (
	resolverHeader = regexp.MustCompile(`^resolver #\d+\s*$`)
	scopedSection  = "DNS configuration (for scoped queries)"
)

// unscopedResolvers returns, in order, the nameserver addresses of each resolver
// in the section of `scutil --dns` that unscoped lookups use (the part before
// the scoped one). Resolver #1 is what a lookup tries first.
func unscopedResolvers(out string) [][]string {
	if i := strings.Index(out, scopedSection); i >= 0 {
		out = out[:i]
	}
	var res [][]string
	for _, l := range strings.Split(out, "\n") {
		if resolverHeader.MatchString(l) {
			res = append(res, nil)
			continue
		}
		if m := nameserverLine.FindStringSubmatch(l); m != nil && len(res) > 0 {
			res[len(res)-1] = append(res[len(res)-1], m[1])
		}
	}
	return res
}

// overrideInForce says whether the system's first unscoped resolver is the
// override's address alone, which is how the entry shows when it works.
func overrideInForce(out, addr string) bool {
	rs := unscopedResolvers(out)
	return len(rs) > 0 && len(rs[0]) == 1 && rs[0][0] == addr
}

// keyAbsent says whether `show <key>` answered that the key is not in the store.
// A restore is checked by that answer, not by the address in `scutil --dns`: a
// network may list 172.19.0.2 as a resolver of its own (an AWS VPC's resolver
// sits at base+2 of a 172.19.0.0/16), which removing the key neither touches
// nor should. The whole answer is compared, not a phrase in it: scutil prints
// exactly that line for a missing key, and anything else (a dictionary, a banner,
// a second command's output) is not the store saying the key is gone.
func keyAbsent(out string) bool {
	return strings.TrimSpace(out) == "No such key"
}

var overrideGOOS = runtime.GOOS

// checkOverride accepts only the fixed target of a backend on this OS.
func checkOverride(o DNSOverride) error {
	switch overrideGOOS {
	case "darwin":
		return checkScutilOverride(o)
	case "linux":
		return checkResolvedOverride(o)
	}
	return fmt.Errorf("invalid DNS override for %s (backend %q)", overrideGOOS, o.Backend)
}

// checkResolvedOverride accepts exactly the record ResolvedOverrider writes. A
// refusal names the field and the value it must have, nothing more of the record.
func checkResolvedOverride(o DNSOverride) error {
	switch {
	case o.Backend != DNSBackendResolved:
		return fmt.Errorf("invalid DNS override: backend %q, want %q", o.Backend, DNSBackendResolved)
	case o.Link != CaptureIface:
		return fmt.Errorf("invalid DNS override: link %q, want %q", o.Link, CaptureIface)
	case o.Address != DNSOverrideAddress:
		return fmt.Errorf("invalid DNS override: address %q, want %q", o.Address, DNSOverrideAddress)
	case o.Key != "":
		return fmt.Errorf("invalid DNS override: key %q, want none", o.Key)
	}
	return nil
}

// scutil must refuse a Linux backend even when that backend is valid for the host.
func checkScutilOverride(o DNSOverride) error {
	if overrideGOOS != "darwin" || o != WantedDNSOverride() {
		return fmt.Errorf("the journalled DNS override (%q, %q) is not the one this broker applies", o.Key, o.Address)
	}
	return nil
}

// DNSOverrider returns the apply and restore halves of the override over
// scutil, through a Runner (a seam; the argv is fixed and the stdin is one of
// three constants).
//
// scutil exits 0 whether or not the store took the change (measured: removing a
// key that is not there prints "No such key" and exits 0), so no exit status is
// believed. The apply reads `scutil --dns` back, waiting up to dnsSettle for
// configd to publish: one that does not show as resolver #1 is an error. The
// restore reads the key itself back with `show`: one after which the key is
// still in the store is an error.
func DNSOverrider(scutil Runner) (DNSApplyFunc, DNSRestoreFunc) {
	ctx := context.Background()
	// poll runs read until ok says it shows what was wanted, or dnsSettle is up.
	poll := func(what string, ok func(out string) bool, read func() (string, string, error)) (string, error) {
		deadline := time.Now().Add(dnsSettle)
		for {
			out, errOut, err := read()
			if err != nil {
				return out, fmt.Errorf("%s: %w: %s", what, err, strings.TrimSpace(errOut))
			}
			if ok(out) || time.Now().After(deadline) {
				return out, nil
			}
			time.Sleep(dnsPoll)
		}
	}
	settle := func(ok func(out string) bool) (string, error) {
		return poll("scutil --dns", ok, func() (string, string, error) { return scutil(ctx, "", "--dns") })
	}
	apply := func(o DNSOverride) error {
		if err := checkScutilOverride(o); err != nil {
			return err
		}
		if out, errOut, err := scutil(ctx, applyScript); err != nil {
			return fmt.Errorf("scutil: %w: %s", err, strings.TrimSpace(out+errOut))
		}
		out, err := settle(func(out string) bool { return overrideInForce(out, o.Address) })
		if err != nil {
			return err
		}
		if !overrideInForce(out, o.Address) {
			return fmt.Errorf("scutil took the DNS entry, but the system's first resolver is not %s", o.Address)
		}
		return nil
	}
	restore := func(o DNSOverride) error {
		if err := checkScutilOverride(o); err != nil {
			return err
		}
		if out, errOut, err := scutil(ctx, restoreScript); err != nil {
			return fmt.Errorf("scutil: %w: %s", err, strings.TrimSpace(out+errOut))
		}
		out, err := poll("scutil show", keyAbsent, func() (string, string, error) { return scutil(ctx, showScript) })
		if err != nil {
			return err
		}
		if !keyAbsent(out) {
			return fmt.Errorf("scutil removed the DNS entry, but %s is still in the store", o.Key)
		}
		return nil
	}
	return apply, restore
}
