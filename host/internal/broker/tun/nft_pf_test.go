package tun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNFTArgv(t *testing.T) {
	f := &fakeRun{}
	n := NewNFT(f.run)
	if tok, err := n.Enable(); err != nil || tok != "nft" {
		t.Fatalf("Enable = %q, %v", tok, err)
	}
	if err := n.Load(Anchor, "R"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Rules(Anchor); err != nil {
		t.Fatal(err)
	}
	if err := n.Flush(Anchor); err != nil {
		t.Fatal(err)
	}
	f.out = map[string]string{"-j list chain inet noctis output": `{"hook": "output"}`}
	if err := n.Hooked(); err != nil {
		t.Fatal(err)
	}
	want := []call{
		{"", "-j list tables"},
		{"R", "-f -"},
		{"", "-j list table inet noctis"},
		{"", "delete table inet noctis"},
		{"", "-j list chain inet noctis output"},
	}
	if len(f.calls) != len(want) {
		t.Fatalf("calls = %+v", f.calls)
	}
	for i := range want {
		if f.calls[i] != want[i] {
			t.Errorf("call %d = %+v, want %+v", i, f.calls[i], want[i])
		}
	}
}

func TestNFTRefusesOtherAnchor(t *testing.T) {
	f := &fakeRun{}
	n := NewNFT(f.run)
	if n.Load("other/anchor", "R") == nil {
		t.Error("Load accepted a foreign anchor")
	}
	if _, err := n.Rules("x"); err == nil {
		t.Error("Rules accepted a foreign anchor")
	}
	if n.Flush("x") == nil {
		t.Error("Flush accepted a foreign anchor")
	}
	if len(f.calls) != 0 {
		t.Fatalf("runner called: %+v", f.calls)
	}
}

func TestNFTFlushOfAMissingTableIsSuccess(t *testing.T) {
	const key = "delete table inet noctis"
	f := &fakeRun{
		err:    map[string]error{key: errors.New("exit status 1")},
		errOut: map[string]string{key: "Error: Could not process rule: No such file or directory\ndelete table inet noctis\n"},
	}
	if err := NewNFT(f.run).Flush(Anchor); err != nil {
		t.Fatalf("Flush of a missing table: %v", err)
	}
	f.errOut[key] = "Error: Operation not permitted"
	err := NewNFT(f.run).Flush(Anchor)
	if err == nil || !strings.Contains(err.Error(), "nft delete table inet noctis") {
		t.Fatalf("Flush = %v", err)
	}
}

func TestNFTEnableFailsWithoutNFT(t *testing.T) {
	missing := errors.New("nft is not installed")
	n := NewNFT(func(context.Context, string, ...string) (string, string, error) { return "", "", missing })
	tok, err := n.Enable()
	if !errors.Is(err, missing) || tok != "" {
		t.Fatalf("Enable = %q, %v", tok, err)
	}
}

func TestNFTHooked(t *testing.T) {
	const key = "-j list chain inet noctis output"
	good := `{"nftables": [{"chain": {"family": "inet", "table": "noctis", "name": "output", "type": "filter", "hook": "output", "prio": 0, "policy": "accept"}}]}`
	f := &fakeRun{out: map[string]string{key: good}}
	if err := NewNFT(f.run).Hooked(); err != nil {
		t.Fatalf("hooked chain: %v", err)
	}
	f.out[key] = `{"nftables": [{"chain": {"family": "inet", "table": "noctis", "name": "output"}}]}`
	if NewNFT(f.run).Hooked() == nil {
		t.Error("accepted a chain without the hook")
	}
	f = &fakeRun{err: map[string]error{key: errors.New("exit status 1")}}
	if NewNFT(f.run).Hooked() == nil {
		t.Error("accepted a runner error")
	}
}

func TestNFTKillStatesAndRelease(t *testing.T) {
	f := &fakeRun{}
	n := NewNFT(f.run)
	if err := n.KillStates("foreign"); err != nil {
		t.Errorf("KillStates(foreign) = %v", err)
	}
	if n.KillStates("all") == nil {
		t.Error("KillStates(all) accepted")
	}
	if err := n.Release("nft"); err != nil {
		t.Errorf("Release = %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("runner called: %+v", f.calls)
	}
}

func TestNFTRenderVerifyRoundTrip(t *testing.T) {
	n := NewNFT((&fakeRun{}).run)
	r, err := n.Render("noctis0", 961, "respect-rules")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "nft-respect-rules.nft"))
	if err != nil {
		t.Fatal(err)
	}
	if r != string(want) {
		t.Fatalf("render differs from fixture:\n%s", r)
	}
	back, err := os.ReadFile(filepath.Join("testdata", "nft-readback-respect-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Verify(r, string(back)); err != nil {
		t.Fatal(err)
	}
}

// Review Focus 4: a host without nft stops the start at the probe, before the
// filter is touched. The runner records every call, so a start that got past
// Enable and failed at Load cannot pass as the probe stopping it.
func TestManagerStartStopsWhenNFTIsMissing(t *testing.T) {
	f := &fakeRun{err: map[string]error{"-j list tables": errors.New("nft is not installed")}}
	r := newRig(t, "", func(c *ManagerConfig) { c.PF = NewNFT(f.run) })
	_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err == nil || !strings.Contains(err.Error(), "nft is not installed") {
		t.Fatalf("Start = %v, want the probe's error", err)
	}
	// The probe, then the rollback's own teardown deleting the table: it is
	// idempotent and runs because the Manager cannot know the filter is empty.
	// Nothing is loaded: no `-f -` call.
	want := []call{{"", "-j list tables"}, {"", "delete table inet noctis"}}
	if len(f.calls) != len(want) || f.calls[0] != want[0] || f.calls[1] != want[1] {
		t.Fatalf("runner calls = %+v, want %+v", f.calls, want)
	}
	// Enable fails after the Preparing record and before FilterUp, with no
	// capture and no token: the rollback has nothing to take down, so it clears
	// the journal.
	if rec := r.record(); rec != nil {
		t.Fatalf("journal left at %s, want no record", rec.Phase)
	}
}
