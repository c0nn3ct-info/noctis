package tun

import "testing"

// On darwin the Manager's optional hooks stay nil, so it runs its own defaults:
// pf has no change feed, the core leaves no policy rules, there is no reverse
// path filter and no conntrack. A hook that turned non-nil would run on a
// machine that has nothing for it to do.
func TestDarwinOptionalHooksAreNil(t *testing.T) {
	if NewDNSWanter() != nil {
		t.Error("NewDNSWanter is not nil: the Manager's default WantedDNSOverride would be replaced")
	}
	if NewFilterWatcher() != nil {
		t.Error("NewFilterWatcher is not nil")
	}
	if NewRoutesCleaner() != nil {
		t.Error("NewRoutesCleaner is not nil")
	}
	if NewSystemReplyRule() != nil {
		t.Error("NewSystemReplyRule is not nil")
	}
	if NewSystemConntrackKeeper() != nil {
		t.Error("NewSystemConntrackKeeper is not nil")
	}
}

// pf lets the core out by its gid, so the path given for it changes nothing,
// and the filter is the pfctl one, not the "unsupported" stand-in.
func TestDarwinSystemFilterIsPfctl(t *testing.T) {
	for name, f := range map[string]PF{"plain": NewSystemFilter(), "for a path": NewSystemFilterFor("/x/sing-box")} {
		if _, ok := f.(*pf); !ok {
			t.Errorf("%s: %T, want *pf", name, f)
		}
	}
}

// The boot identity is what tells a restarted broker that the machine
// rebooted; an empty one would read as "unknown".
func TestDarwinBootIDIsRead(t *testing.T) {
	id := NewBootID()()
	if id == "" {
		t.Fatal("kern.bootsessionuuid was not read")
	}
	if again := NewBootID()(); again != id {
		t.Fatalf("the boot id changed between reads: %q then %q", id, again)
	}
}
