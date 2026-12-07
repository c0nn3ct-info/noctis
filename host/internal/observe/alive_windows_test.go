package observe

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsProcessAlive(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("the test process is alive")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if ProcessAlive(cmd.Process.Pid) {
		t.Fatal("the helper has exited")
	}
}

func TestWindowsProcessAliveSince(t *testing.T) {
	pid := os.Getpid()
	if !ProcessAliveSince(pid, time.Now().Unix()) {
		t.Fatal("the live PID was rejected for a fresh owner record")
	}
	if ProcessAliveSince(pid, 1) {
		t.Fatal("the PID was created too recently to own this record")
	}
}

// denyOpen makes every OpenProcess fail as it does for a standard user asking
// about a LocalSystem service or another user's process.
func denyOpen(t *testing.T) {
	t.Helper()
	old := openProcess
	openProcess = func(uint32, bool, uint32) (windows.Handle, error) { return 0, windows.ERROR_ACCESS_DENIED }
	t.Cleanup(func() { openProcess = old })
}

// A PID the user cannot open still has its creation time checked: an owner
// record older than the process is PID reuse, not a live owner (review B3).
// With no recorded start time, a denied process stays alive.
func TestWindowsProcessAliveSinceDenied(t *testing.T) {
	denyOpen(t)
	pid := os.Getpid()
	if !ProcessAliveSince(pid, time.Now().Unix()) {
		t.Error("a fresh owner record was rejected")
	}
	if ProcessAliveSince(pid, 1) {
		t.Error("a process created after the record counts as its owner")
	}
	if !ProcessAliveSince(pid, 0) {
		t.Error("with no start time recorded, a denied process is dead")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if ProcessAliveSince(cmd.Process.Pid, 0) {
		t.Error("an exited PID is alive")
	}
}

// pidOf finds a running process by its image name.
func pidOf(t *testing.T, image string) int {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), image) {
			return int(e.ProcessID)
		}
	}
	t.Fatalf("no %s running", image)
	return 0
}

// A SYSTEM process whose PID an owner record names: alive for a record made
// after it started, dead for one made before (the PID was reused), whether
// or not this token may open it.
func TestWindowsProcessAliveSinceSystemProcess(t *testing.T) {
	pid := pidOf(t, "services.exe")
	for _, denied := range []bool{false, true} {
		if denied {
			denyOpen(t)
		}
		if !ProcessAliveSince(pid, time.Now().Unix()) {
			t.Errorf("denied %v: services.exe rejected for a fresh record", denied)
		}
		if ProcessAliveSince(pid, 1) {
			t.Errorf("denied %v: services.exe owns a record from 1970", denied)
		}
	}
}

// entry lays out one SYSTEM_PROCESS_INFORMATION record of size bytes.
func entry(size int, next uint32, pid uintptr, created int64) []byte {
	b := make([]byte, size)
	binary.LittleEndian.PutUint32(b[spiNext:], next)
	binary.LittleEndian.PutUint64(b[spiCreate:], uint64(created))
	putUintptr(b[spiPID:], pid)
	return b
}

func putUintptr(b []byte, v uintptr) {
	if unsafe.Sizeof(v) == 8 {
		binary.LittleEndian.PutUint64(b, uint64(v))
	} else {
		binary.LittleEndian.PutUint32(b, uint32(v))
	}
}

func TestFindProcessEntry(t *testing.T) {
	// Records carry their threads after them: the walk follows the offsets,
	// not the record size.
	size := int(spiSize)
	var buf []byte
	buf = append(buf, entry(size+64, uint32(size+64), 0, 0)...)
	buf = append(buf, entry(size+128, uint32(size+128), 4, 111)...)
	buf = append(buf, entry(size, 0, 4242, 222)...)
	cases := []struct {
		pid     uint32
		created int64
		found   bool
	}{
		{4, 111, true},
		{4242, 222, true},
		{77, 0, false},
	}
	for _, tc := range cases {
		created, found, err := findProcessEntry(buf, tc.pid)
		if err != nil || found != tc.found || created != tc.created {
			t.Errorf("pid %d: (%d, %v, %v), want (%d, %v)", tc.pid, created, found, err, tc.created, tc.found)
		}
	}
	// A buffer that ends inside a record, or an offset past its end, is no
	// answer: the caller falls back to opening the process.
	for name, bad := range map[string][]byte{
		"empty":     nil,
		"truncated": buf[:size/2],
		"past end":  entry(size, uint32(size*4), 9, 0),
	} {
		if _, _, err := findProcessEntry(bad, 7); !errors.Is(err, errMalformed) {
			t.Errorf("%s: err = %v, want malformed", name, err)
		}
	}
}

// A failing system query falls back to opening the process, as before.
func TestWindowsProcessAliveQueryFails(t *testing.T) {
	old := queryProcesses
	queryProcesses = func() ([]byte, error) { return nil, windows.STATUS_ACCESS_DENIED }
	t.Cleanup(func() { queryProcesses = old })
	if !ProcessAliveSince(os.Getpid(), time.Now().Unix()) || ProcessAliveSince(os.Getpid(), 1) {
		t.Error("the OpenProcess fallback misjudged the test process")
	}
}

// The process the list names can exit and its PID be reused before the open
// (review F6 9): when the handle opens and a start time is recorded, the
// handle's own creation time is checked too. A handle whose times cannot be
// read keeps the list's answer.
func TestWindowsProcessAliveSinceReusedBeforeTheOpen(t *testing.T) {
	pid := os.Getpid()
	now := time.Now()
	listed := windows.NsecToFiletime(now.Add(-time.Hour).UnixNano())
	oldQuery, oldTimes := queryProcesses, processTimes
	t.Cleanup(func() { queryProcesses, processTimes = oldQuery, oldTimes })
	queryProcesses = func() ([]byte, error) {
		return entry(int(spiSize), 0, uintptr(pid), int64(listed.HighDateTime)<<32|int64(listed.LowDateTime)), nil
	}
	opened := now.Add(-time.Hour)
	var timesErr error
	processTimes = func(_ windows.Handle, creation, _, _, _ *windows.Filetime) error {
		*creation = windows.NsecToFiletime(opened.UnixNano())
		return timesErr
	}
	startedAt := now.Add(-10 * time.Minute).Unix()
	if !ProcessAliveSince(pid, startedAt) {
		t.Fatal("the listed process, opened, was rejected")
	}
	opened = now.Add(time.Hour)
	if ProcessAliveSince(pid, startedAt) {
		t.Fatal("a process created after the record, opened under the listed PID, counts as its owner")
	}
	if !ProcessAliveSince(pid, 0) {
		t.Fatal("with no start time recorded, the opened process is dead")
	}
	timesErr = windows.ERROR_ACCESS_DENIED
	if !ProcessAliveSince(pid, startedAt) {
		t.Fatal("unreadable handle times overrode the list's answer")
	}
}
