package app

import (
	"os"
	"testing"

	"noctis/internal/observe"
)

// writeRecord plants a session record in the app's registry.
func writeRecord(t *testing.T, a *App, id string, ownerPID, childPID int) {
	t.Helper()
	reg := observe.Open(a.Dirs.Run)
	if err := reg.Write(&observe.Record{
		SessionID: id, Surface: "system",
		Owner: observe.Owner{PID: ownerPID},
		Child: observe.Child{PID: childPID},
		Core:  observe.CoreRef{ID: "sing-box"},
	}); err != nil {
		t.Fatal(err)
	}
}

// deadPID is a pid that is not running, so a record's owner reads as gone.
const deadPID = 2147480000

func stubReap(t *testing.T, alive map[int]bool, ours bool) *[]int {
	t.Helper()
	killed := &[]int{}
	oldAlive, oldOurs, oldReap := ownerAlive, processIsOurs, reapProcess
	ownerAlive = func(pid int, _ int64) bool { return alive[pid] }
	processIsOurs = func(pid int, token string) bool { return ours }
	reapProcess = func(pid int) error { *killed = append(*killed, pid); return nil }
	t.Cleanup(func() { ownerAlive, processIsOurs, reapProcess = oldAlive, oldOurs, oldReap })
	return killed
}

func TestReapKillsOrphanedCore(t *testing.T) {
	a := testApp(t)
	writeRecord(t, a, "sess-1", deadPID, 4242) // owner dead, child alive
	killed := stubReap(t, map[int]bool{4242: true}, true)
	res, err := a.ReapStale(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Outcome != "killed" {
		t.Fatalf("result = %+v", res)
	}
	if len(*killed) != 1 || (*killed)[0] != 4242 {
		t.Errorf("killed = %v, want [4242]", *killed)
	}
	// The stale record is cleared.
	listing, _ := a.Status()
	if len(listing.Entries) != 0 {
		t.Errorf("record not removed: %+v", listing.Entries)
	}
}

func TestReapSkipsLiveOwner(t *testing.T) {
	a := testApp(t)
	writeRecord(t, a, "sess-live", os.Getpid(), 4242) // owner is this test: alive
	killed := stubReap(t, map[int]bool{4242: true}, true)
	res, err := a.ReapStale(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Errorf("a live owner's session was reaped: %+v", res)
	}
	if len(*killed) != 0 {
		t.Errorf("killed a live owner's core")
	}
}

func TestReapSparesForeignPID(t *testing.T) {
	a := testApp(t)
	writeRecord(t, a, "sess-2", deadPID, 5555)
	// The pid is alive but the command is not ours (pid reuse).
	killed := stubReap(t, map[int]bool{5555: true}, false)
	res, err := a.ReapStale(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Outcome != "gone" {
		t.Errorf("result = %+v", res)
	}
	if len(*killed) != 0 {
		t.Errorf("killed a foreign pid: %v", *killed)
	}
	// The record is still cleared.
	listing, _ := a.Status()
	if len(listing.Entries) != 0 {
		t.Errorf("record not removed")
	}
}

func TestReapPreview(t *testing.T) {
	a := testApp(t)
	writeRecord(t, a, "sess-3", deadPID, 6666)
	killed := stubReap(t, map[int]bool{6666: true}, true)
	res, err := a.ReapStale(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Outcome != "preview" {
		t.Errorf("result = %+v", res)
	}
	if len(*killed) != 0 {
		t.Errorf("preview killed a core")
	}
	// Preview leaves the record.
	listing, _ := a.Status()
	if len(listing.Entries) != 1 {
		t.Errorf("preview removed the record")
	}
}

func TestReapNoChildPID(t *testing.T) {
	a := testApp(t)
	writeRecord(t, a, "sess-4", deadPID, 0) // no child recorded
	killed := stubReap(t, map[int]bool{}, true)
	res, err := a.ReapStale(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Outcome != "gone" || len(*killed) != 0 {
		t.Errorf("result = %+v killed=%v", res, *killed)
	}
}
