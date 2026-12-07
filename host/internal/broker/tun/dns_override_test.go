package tun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeScutil is the dynamic store as `scutil` reaches it, with the real output
// of each state measured as root on macOS 27.0.1 (testdata): `--dns` prints the
// "plain" fixture until the apply script has been read and the "forced" one
// after, the way configd publishes it. Like the real thing it exits 0 whatever
// it did.
type fakeScutil struct {
	t      *testing.T
	mu     sync.Mutex
	plain  string
	forced string
	// forcedShow and absentShow are `show <key>` with the key in the store and
	// without it.
	forcedShow, absentShow string
	on                     bool
	stdin                  []string
	// lag is how many `--dns` reads still show the old state after a script.
	lag int
	// stuck makes a script change nothing, as if the store refused it.
	stuck bool
	// dnsErr, showErr and scriptErr fail the corresponding call.
	dnsErr, showErr, scriptErr error
	// shows counts the `show` reads.
	shows int
}

func (f *fakeScutil) run(_ context.Context, stdin string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) == 1 && args[0] == "--dns" {
		if f.dnsErr != nil {
			return "", "no dns", f.dnsErr
		}
		if f.lag > 0 {
			f.lag--
			if f.on {
				return f.plain, "", nil
			}
			return f.forced, "", nil
		}
		if f.on {
			return f.forced, "", nil
		}
		return f.plain, "", nil
	}
	if len(args) != 0 {
		f.t.Errorf("scutil called with arguments %v", args)
	}
	if stdin == showScript {
		// The real answers (testdata): the dictionary while the key is there,
		// "No such key" when it is not, exit 0 either way.
		f.shows++
		if f.showErr != nil {
			return "", "no show", f.showErr
		}
		if f.on {
			return f.forcedShow, "", nil
		}
		return f.absentShow, "", nil
	}
	f.stdin = append(f.stdin, stdin)
	if f.scriptErr != nil {
		return "", "denied", f.scriptErr
	}
	if f.stuck {
		return "", "", nil
	}
	switch stdin {
	case applyScript:
		f.on = true
	case restoreScript:
		f.on = false
		// The real answer to removing a key that is not there, exit 0.
		return "  No such key\n", "", nil
	default:
		f.t.Errorf("an unexpected script on scutil's stdin: %q", stdin)
	}
	return "", "", nil
}

func (f *fakeScutil) scripts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stdin...)
}

func newFakeScutil(t *testing.T, plain, forced string) *fakeScutil {
	t.Helper()
	useOverrideOS(t, "darwin")
	old, oldP := dnsSettle, dnsPoll
	dnsSettle, dnsPoll = 80*time.Millisecond, time.Millisecond
	t.Cleanup(func() { dnsSettle, dnsPoll = old, oldP })
	return &fakeScutil{t: t, plain: fixture(t, plain), forced: fixture(t, forced),
		forcedShow: fixture(t, "scutil-show-override-darwin.txt"), absentShow: fixture(t, "scutil-show-absent-darwin.txt")}
}

// The script is fixed text with one address and one key in it, byte for byte what
// the measurements ran; nothing in it can come from a client or a record.
func TestDNSOverrideScriptsAreFixed(t *testing.T) {
	if applyScript != "d.init\n"+
		"d.add ServerAddresses * 172.19.0.2\n"+
		"d.add SupplementalMatchDomains * \"\"\n"+
		"d.add SupplementalMatchOrders # 1\n"+
		"set State:/Network/Service/NoctisTun/DNS\n" {
		t.Fatalf("the apply script is %q", applyScript)
	}
	if restoreScript != "remove State:/Network/Service/NoctisTun/DNS\n" {
		t.Fatalf("the restore script is %q", restoreScript)
	}
	if !strings.HasPrefix(DNSOverrideAddress, "172.19.0.") || DNSOverrideAddress == "172.19.0.1" {
		t.Fatalf("the target %s is not the far end of the capture's /30", DNSOverrideAddress)
	}
	if WantedDNSOverride() != (DNSOverride{Key: DNSOverrideKey, Address: DNSOverrideAddress}) {
		t.Fatalf("%+v", WantedDNSOverride())
	}
}

// What `scutil --dns` shows with the override in force, and without, on both
// kinds of network the measurements covered: DNS servers set by hand, and DNS
// from DHCP alone (the resolver then carries `if_index : 14 (en0)`).
func TestOverrideShowsAsTheFirstUnscopedResolverOnRealOutput(t *testing.T) {
	for _, c := range []struct {
		name, plain, forced string
	}{
		{"manual DNS", "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt"},
		{"DHCP DNS", "scutil-dns-dhcp-darwin.txt", "scutil-dns-override-dhcp-darwin.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain, forced := fixture(t, c.plain), fixture(t, c.forced)
			if overrideInForce(plain, DNSOverrideAddress) {
				t.Fatal("the override is seen in a configuration without it")
			}
			if !overrideInForce(forced, DNSOverrideAddress) {
				t.Fatal("the override is not seen in a configuration with it")
			}
			// The system's own resolvers are still listed, behind it.
			rs := unscopedResolvers(forced)
			if len(rs) < 2 || len(rs[1]) == 0 || rs[1][0] == DNSOverrideAddress {
				t.Fatalf("unscoped resolvers %v", rs)
			}
			// A resume reads the list with the override in force: the address is not
			// something it would route into the capture.
			for _, a := range FilterResolvers(ParseResolvers(forced), spec("proxy", "respect-rules")) {
				if a.String() == DNSOverrideAddress {
					t.Fatalf("the override's address is routed as a resolver")
				}
			}
		})
	}
}

// The only thing scutil is asked is the two scripts and `--dns`; a record that
// names anything else is refused before scutil runs.
func TestDNSOverriderAppliesAndRestoresOnBothNetworks(t *testing.T) {
	for _, c := range []struct{ name, plain, forced string }{
		{"manual DNS", "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt"},
		{"DHCP DNS", "scutil-dns-dhcp-darwin.txt", "scutil-dns-override-dhcp-darwin.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeScutil(t, c.plain, c.forced)
			apply, restore := DNSOverrider(f.run)
			if err := apply(WantedDNSOverride()); err != nil || !f.on {
				t.Fatalf("apply: %v (on %v)", err, f.on)
			}
			if err := restore(WantedDNSOverride()); err != nil || f.on {
				t.Fatalf("restore: %v (on %v)", err, f.on)
			}
			if got := f.scripts(); len(got) != 2 || got[0] != applyScript || got[1] != restoreScript {
				t.Fatalf("scripts %q", got)
			}
		})
	}
}

// configd publishes a moment after the store changes; both halves wait for it.
func TestDNSOverriderWaitsForConfigdToPublish(t *testing.T) {
	f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
	f.lag = 3
	apply, restore := DNSOverrider(f.run)
	if err := apply(WantedDNSOverride()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	f.lag = 3
	if err := restore(WantedDNSOverride()); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

// Removing what is not there is what a restore after a crash that never wrote it,
// or a second restore, does: scutil prints "No such key" and exits 0, which is
// success (testdata/scutil-remove-missing-darwin.txt).
func TestDNSRestoreOfAMissingKeyIsSuccess(t *testing.T) {
	if got := fixture(t, "scutil-remove-missing-darwin.txt"); strings.TrimSpace(got) != "No such key" {
		t.Fatalf("fixture %q", got)
	}
	f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
	_, restore := DNSOverrider(f.run)
	if err := restore(WantedDNSOverride()); err != nil {
		t.Fatal(err)
	}
}

func TestDNSOverriderDoesNotBelieveScutilsExitStatus(t *testing.T) {
	t.Run("an apply the store did not take", func(t *testing.T) {
		f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
		f.stuck = true
		apply, _ := DNSOverrider(f.run)
		err := apply(WantedDNSOverride())
		if err == nil || !strings.Contains(err.Error(), "first resolver is not 172.19.0.2") {
			t.Fatalf("apply: %v", err)
		}
	})
	t.Run("a restore the store did not take", func(t *testing.T) {
		f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
		apply, restore := DNSOverrider(f.run)
		if err := apply(WantedDNSOverride()); err != nil {
			t.Fatal(err)
		}
		f.stuck = true
		err := restore(WantedDNSOverride())
		if err == nil || !strings.Contains(err.Error(), "is still in the store") {
			t.Fatalf("restore: %v", err)
		}
	})
}

// The restore is verified by the key, with `show`, and by nothing else. Both
// answers are real (testdata, captured as root): the dictionary while the key is
// in the store and "No such key" when it is not.
func TestKeyAbsentReadsRealShowOutput(t *testing.T) {
	if keyAbsent(fixture(t, "scutil-show-override-darwin.txt")) {
		t.Fatal("the key is reported absent while it is in the store")
	}
	for _, n := range []string{"scutil-show-absent-darwin.txt", "scutil-remove-missing-darwin.txt"} {
		if !keyAbsent(fixture(t, n)) {
			t.Fatalf("%s is not read as an absent key", n)
		}
	}
	// The whole answer is the test: the phrase inside other text is not absence.
	for _, out := range []string{
		fixture(t, "scutil-show-override-darwin.txt") + "  No such key\n",
		"  No such key\n  No such key\n",
		"warning: No such key\n",
		"",
	} {
		if keyAbsent(out) {
			t.Fatalf("%q is read as an absent key", out)
		}
	}
}

// A network that lists 172.19.0.2 as a resolver of its own (an AWS VPC's, which
// sits at base+2) must not make the restore fail: the key is gone, and the
// address in `scutil --dns` is not the broker's to remove.
func TestDNSRestoreIgnoresTheAddressWhenTheKeyIsGone(t *testing.T) {
	f := newFakeScutil(t, "scutil-dns-override-manual-darwin.txt", "scutil-dns-override-manual-darwin.txt")
	_, restore := DNSOverrider(f.run)
	if err := restore(WantedDNSOverride()); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if f.shows == 0 {
		t.Fatal("the key was never read back")
	}
}

// configd needs a moment too: a key that is still there on the first read and
// gone on the next is a restore that worked.
func TestDNSRestoreWaitsForTheKeyToGo(t *testing.T) {
	f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
	f.on = true
	var reads int
	run := func(ctx context.Context, stdin string, args ...string) (string, string, error) {
		if stdin == showScript {
			reads++
			if reads < 3 {
				return f.forcedShow, "", nil
			}
		}
		return f.run(ctx, stdin, args...)
	}
	_, restore := DNSOverrider(run)
	if err := restore(WantedDNSOverride()); err != nil || reads < 3 {
		t.Fatalf("restore: %v after %d reads", err, reads)
	}
}

func TestDNSOverriderReportsScutilFailures(t *testing.T) {
	boom := errors.New("exit status 1")
	t.Run("apply script", func(t *testing.T) {
		f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
		f.scriptErr = boom
		apply, restore := DNSOverrider(f.run)
		if err := apply(WantedDNSOverride()); !errors.Is(err, boom) || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("apply: %v", err)
		}
		if err := restore(WantedDNSOverride()); !errors.Is(err, boom) {
			t.Fatalf("restore: %v", err)
		}
	})
	t.Run("reading the result", func(t *testing.T) {
		f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
		f.dnsErr, f.showErr = boom, boom
		apply, restore := DNSOverrider(f.run)
		if err := apply(WantedDNSOverride()); !errors.Is(err, boom) {
			t.Fatalf("apply: %v", err)
		}
		if err := restore(WantedDNSOverride()); !errors.Is(err, boom) {
			t.Fatalf("restore: %v", err)
		}
	})
}

// The journal is root's own, but what reaches scutil's stdin is checked anyway.
func TestDNSOverriderRefusesAnOverrideItDoesNotApply(t *testing.T) {
	f := newFakeScutil(t, "scutil-dns-darwin.txt", "scutil-dns-override-manual-darwin.txt")
	apply, restore := DNSOverrider(f.run)
	for _, o := range []DNSOverride{
		{Key: "State:/Network/Global/DNS", Address: DNSOverrideAddress},
		{Key: DNSOverrideKey, Address: "8.8.8.8"},
		{Key: DNSOverrideKey + "\nquit", Address: DNSOverrideAddress},
		{},
	} {
		if err := apply(o); err == nil || !strings.Contains(err.Error(), "not the one this broker applies") {
			t.Fatalf("apply %+v: %v", o, err)
		}
		if err := restore(o); err == nil {
			t.Fatalf("restore %+v", o)
		}
	}
	if len(f.scripts()) != 0 {
		t.Fatalf("scutil ran %q for a record it should have refused", f.scripts())
	}
}

func TestUnscopedResolversStopsAtTheScopedSection(t *testing.T) {
	out := "DNS configuration\n\nresolver #1\n  nameserver[0] : 1.1.1.1\n\nresolver #2\n  domain : local\n" +
		"\nDNS configuration (for scoped queries)\n\nresolver #1\n  nameserver[0] : 172.19.0.2\n  if_index : 14 (en0)\n"
	rs := unscopedResolvers(out)
	if len(rs) != 2 || len(rs[0]) != 1 || len(rs[1]) != 0 {
		t.Fatalf("%v", rs)
	}
	if overrideInForce("", "172.19.0.2") || overrideInForce("nameserver[0] : 172.19.0.2\n", "172.19.0.2") {
		t.Fatal("an empty or header-less output is read as the override in force")
	}
}

func useOverrideOS(t *testing.T, os string) {
	t.Helper()
	if overrideGOOS != os {
		old := overrideGOOS
		overrideGOOS = os
		t.Cleanup(func() { overrideGOOS = old })
	}
}

func TestCheckOverrideForOS(t *testing.T) {
	for _, tc := range []struct {
		name    string
		record  DNSOverride
		validOS string
	}{
		{"legacy scutil", WantedDNSOverride(), "darwin"},
		{"resolved", DNSOverride{Backend: "resolved", Link: "noctis0", Address: DNSOverrideAddress}, "linux"},
		{"resolvconf is gone", DNSOverride{Backend: "resolvconf", Link: "noctis0", Address: DNSOverrideAddress}, ""},
		{"file is gone", DNSOverride{Backend: "file", Address: DNSOverrideAddress}, ""},
		{"wrong link", DNSOverride{Backend: "resolved", Link: "eth0", Address: DNSOverrideAddress}, ""},
		{"wrong address", DNSOverride{Backend: "resolved", Link: "noctis0", Address: "8.8.8.8"}, ""},
		{"a key", DNSOverride{Backend: "resolved", Link: "noctis0", Address: DNSOverrideAddress, Key: DNSOverrideKey}, ""},
		{"unknown", DNSOverride{Backend: "other", Link: "noctis0", Address: DNSOverrideAddress}, ""},
	} {
		for _, os := range []string{"darwin", "linux"} {
			t.Run(os+"/"+tc.name, func(t *testing.T) {
				useOverrideOS(t, os)
				if err := checkOverride(tc.record); (err == nil) != (os == tc.validOS) {
					t.Fatalf("validation: %v", err)
				}
			})
		}
	}
}

// A refusal names the field that is wrong and what it should be, and nothing else.
func TestCheckOverrideNamesTheOffendingField(t *testing.T) {
	useOverrideOS(t, "linux")
	good := DNSOverride{Backend: DNSBackendResolved, Link: CaptureIface, Address: DNSOverrideAddress}
	for _, tc := range []struct {
		name   string
		edit   func(*DNSOverride)
		wanted string
	}{
		{"backend", func(o *DNSOverride) { o.Backend = "file" }, `backend "file", want "resolved"`},
		{"link", func(o *DNSOverride) { o.Link = "eth0" }, `link "eth0", want "noctis0"`},
		{"address", func(o *DNSOverride) { o.Address = "8.8.8.8" }, `address "8.8.8.8", want "172.19.0.2"`},
		{"key", func(o *DNSOverride) { o.Key = "k" }, `key "k", want none`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := good
			tc.edit(&o)
			err := checkOverride(o)
			if err == nil || !strings.Contains(err.Error(), tc.wanted) {
				t.Fatalf("got %v, want it to contain %q", err, tc.wanted)
			}
		})
	}
}
