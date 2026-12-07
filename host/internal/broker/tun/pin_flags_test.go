package tun

import (
	"context"
	"os"
	"strings"
	"testing"
)

// The gateway's own ARP entry answers a scoped lookup with the pin's destination
// and interface (review I1). It is not a pin: a start finds nothing to refuse and
// adds the route.
func TestGatewayPinIsNotFooledByTheNeighbourEntry(t *testing.T) {
	f := newFakeRoute(&events{})
	pin, unpin := pinFuncs(f)
	got, err := pin(addrs(t, "10.50.0.1"))
	if err != nil || got == nil || !f.has("10.50.0.1", "en0") {
		t.Fatalf("a gateway with an ARP entry was not pinned: %+v %v", got, err)
	}
	// Our route is gone but the neighbour entry answers: the delete says "not in
	// table" (the entry is not a /32 network route) and nothing else happens.
	delete(f.table, "en0 10.50.0.1")
	if err := unpin(*got); err != nil {
		t.Fatal(err)
	}
}

// Once traffic has used the pin, the neighbour entry is cloned from it and a
// scoped lookup answers with that entry, the same answer as with no pin. A removal
// that looked first would take the route for gone and leave it behind; it did, in
// the first real session of the final fix wave.
func TestGatewayUnpinRemovesARouteTheLookupCannotSee(t *testing.T) {
	f := newFakeRoute(&events{})
	pin, unpin := pinFuncs(f)
	got, err := pin(addrs(t, "10.50.0.1"))
	if err != nil || got == nil {
		t.Fatalf("pin %+v %v", got, err)
	}
	f.shadow = true
	if err := unpin(*got); err != nil {
		t.Fatal(err)
	}
	if f.has("10.50.0.1", "en0") {
		t.Fatal("the route is still in the table")
	}
}

// A delete that keeps reporting success is not believed forever.
func TestGatewayUnpinGivesUpOnARouteThatKeepsComingBack(t *testing.T) {
	run := func(_ context.Context, _ string, args ...string) (string, string, error) {
		return "delete net 10.50.0.1\n", "", nil
	}
	_, unpin := GatewayPin(run)
	err := unpin(ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true})
	if err == nil || !strings.Contains(err.Error(), "still there") {
		t.Fatalf("err %v", err)
	}
}

// What makes an answer a foreign route is read from the answer, in every shape it
// can come in. The first three are real captures. A route is foreign only when the
// answer is static and neither the neighbour entry's LLINFO nor WASCLONED: only
// then does the pin refuse to add.
func TestGatewayPinReadsTheFlagsOfTheAnswer(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("testdata/route-get-scoped-" + name + "-darwin.txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, c := range map[string]struct {
		out     string
		foreign bool
	}{
		"our route":            {read("pin"), true},
		"neighbour entry":      {read("arp"), false},
		"covering route":       {read("covering"), false},
		"no flags line":        {strings.Replace(read("pin"), "flags:", "flagz:", 1), false},
		"static but cloned":    {strings.Replace(read("pin"), "CLONING,STATIC", "STATIC,WASCLONED", 1), false},
		"static but link-info": {strings.Replace(read("pin"), "CLONING,STATIC", "STATIC,LLINFO", 1), false},
		"other interface":      {strings.Replace(read("pin"), "interface: en0", "interface: en1", 1), false},
		"no destination":       {strings.Replace(read("pin"), "destination:", "dest:", 1), false},
	} {
		var calls []string
		run := func(_ context.Context, _ string, args ...string) (string, string, error) {
			a := strings.Join(args, " ")
			calls = append(calls, a)
			switch {
			case a == "-n get default":
				return "    gateway: 10.50.0.1\n  interface: en0\n", "", nil
			case strings.HasPrefix(a, "-n get -ifscope"):
				return c.out, "", nil
			}
			return "add net\n", "", nil
		}
		pin, _ := GatewayPin(run)
		_, err := pin(addrs(t, "10.50.0.1"))
		added := false
		for _, a := range calls {
			added = added || strings.Contains(a, " add ")
		}
		if added == c.foreign {
			t.Errorf("%s: the pin %s (err %v), want foreign = %v", name, map[bool]string{true: "added", false: "refused"}[added], err, c.foreign)
		}
	}
}
