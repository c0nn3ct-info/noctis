// The Windows constructors (design §4.2). The filter is WFP (wfp.go,
// wfp_windows.go); the route probe, the route cleaner, the DNS flush and the
// boot id are in capture_net_windows.go, over the logic in capture_win.go.
// The filter watcher is WFP's change notifications (wfp_watch_windows.go).
//
// Seams that stay nil here, and why:
//   - gateway pin and resolver reader: the capture takes no resolver routes
//     (CaptureConfigFor refuses them), so there is no gateway to pin;
//   - DNS override and wanter: sing-tun points the TUN adapter's DNS at its own
//     next address, where hijack-dns answers, and the filter closes every other
//     adapter's resolvers;
//   - reply rule: there is no reverse-path filter to satisfy;
//   - conntrack keeper: WFP's ALE keeps its own flow state.

package tun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"noctis/internal/privileged"
	"noctis/internal/winjob"
	"noctis/internal/winproc"
)

// Console calls x/sys does not wrap.
var (
	modKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole         = modKernel32.NewProc("AttachConsole")
	procFreeConsole           = modKernel32.NewProc("FreeConsole")
	procSetConsoleCtrlHandler = modKernel32.NewProc("SetConsoleCtrlHandler")
)

// NewCapture supervises the core at binary, run by the broker (LocalSystem)
// as its own child with its config in dir. uid and gid are ignored: the filter
// lets the core out by its path (its ALE app id), not by an id.
//
// The core gets a hidden console of its own and a process group of its own
// (CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP), so a CTRL_BREAK sent to that
// console reaches the core and nothing else: that is the polite stop, after
// which sing-box removes its Wintun adapter and its routes itself. Once started
// it is adopted into a Job Object that kills the whole tree when its handle
// closes, so a broker that dies takes its core along, and a forced stop ends
// whatever the core spawned. A core that cannot be contained is killed and
// reaped, and Start fails: a capture never runs outside the broker's reach.
//
// Start verifies the binary against digest (VerifyCore) immediately before it
// runs it. A nil probe is the real one; a nil start is (*exec.Cmd).Start.
func NewCapture(binary, digest string, uid, gid int, dir string, probe RouteProbe, start Starter) Capture {
	if probe == nil {
		probe = NewRouteProbe()
	}
	if start == nil {
		start = (*exec.Cmd).Start
	}
	c := newCapture(binary, digest, uid, gid, dir, probe, contained(start), launchAttrs)
	c.noIDs = true
	// A core that was killed leaves its Wintun device; the next start removes
	// it before it looks for a noctis0 that is in the way.
	c.clearStale = NewCaptureDeviceCleaner()
	return c
}

// launchAttrs gives the core its hidden console and its process group.
func launchAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
}

// contained is start followed by the job adoption. The core runs for the
// moment between the two outside the job; sing-box spawns nothing while it
// starts, so nothing escapes in that window.
func contained(start Starter) Starter {
	return func(cmd *exec.Cmd) error {
		if err := start(cmd); err != nil || cmd.Process == nil {
			return err
		}
		job, err := winjob.Adopt(cmd.Process.Pid)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("containing the core in a job object: %w", err)
		}
		coreJobs.put(cmd.Process, job)
		return nil
	}
}

// coreJobs holds each running core's job, keyed by its process: signalGroup
// and sweepGroup are handed the process alone. An entry goes when the core is
// reaped (sweepGroup), so a pid the system hands out again never finds it.
var coreJobs = &jobTable{m: map[*os.Process]*winjob.Job{}}

type jobTable struct {
	mu sync.Mutex
	m  map[*os.Process]*winjob.Job
}

func (t *jobTable) put(p *os.Process, j *winjob.Job) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.m[p] = j
}

func (t *jobTable) get(p *os.Process) *winjob.Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.m[p]
}

func (t *jobTable) take(p *os.Process) *winjob.Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	j := t.m[p]
	delete(t.m, p)
	return j
}

// signalGroup is the capture's stop and kill on Windows. SIGTERM is the polite
// stop (politeStop); SIGKILL terminates the core's job, the whole tree, and the
// process alone when it has no job. A failed polite stop is not reported: the
// grace timer that follows ends in the kill either way.
func signalGroup(p *os.Process, sig syscall.Signal) {
	if sig != syscall.SIGKILL {
		_ = politeStop(p.Pid)
		return
	}
	if j := coreJobs.get(p); j != nil && j.Terminate() == nil {
		return
	}
	_ = p.Kill()
}

// sweepGroup closes the reaped core's job, which ends anything the core
// spawned and left behind (KILL_ON_JOB_CLOSE).
func sweepGroup(p *os.Process) { coreJobs.take(p).Close() }

// consoleMu serialises politeStop: a process has one console at a time, and
// the attach, the event and the detach must not interleave with another stop's.
var consoleMu sync.Mutex

// politeStop sends CTRL_BREAK to the console group of the core at pid. The
// event can only be sent to a console the sender is attached to, so the broker
// attaches to the core's hidden console for the call. Ctrl+C handling is turned
// off in the broker while it is attached and turned back on after it detaches,
// so whatever reaches the shared console is no stop of the broker's; the event
// itself goes only to the core's group, which the broker is not in. sing-box
// takes CTRL_BREAK as os.Interrupt and shuts down cleanly.
//
// It needs a broker without a console of its own, which the service is: a
// broker run from a terminal cannot attach (AttachConsole fails with
// ERROR_ACCESS_DENIED), and its captures are stopped by the kill that follows
// the grace period instead.
func politeStop(pid int) error {
	consoleMu.Lock()
	defer consoleMu.Unlock()
	if err := attachConsole(pid); err != nil {
		return err
	}
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 1)
	err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
	_, _, _ = procFreeConsole.Call()
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 0)
	if err != nil {
		return fmt.Errorf("GenerateConsoleCtrlEvent(%d): %w", pid, err)
	}
	return nil
}

// consoleWait bounds how long attachConsole waits for a new core's console.
var consoleWait = 2 * time.Second

// attachConsole attaches to the console of the process at pid. A process
// started with CREATE_NO_WINDOW makes its console itself, while it
// initialises, after CreateProcess has returned to the broker; until then
// AttachConsole fails with ERROR_INVALID_HANDLE ("no console"). Measured on
// Windows 11 arm64: a stop sent right after the start found no console and the
// core was killed at the end of the grace period instead. So that error is
// retried for consoleWait while the process runs; any other is final.
func attachConsole(pid int) error {
	deadline := time.Now().Add(consoleWait)
	for {
		r, _, err := procAttachConsole.Call(uintptr(pid))
		if r != 0 {
			return nil
		}
		if !errors.Is(err, windows.ERROR_INVALID_HANDLE) || time.Now().After(deadline) || !processRunning(pid) {
			return fmt.Errorf("AttachConsole(%d): %w", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processRunning is whether the process at pid exists and has not exited. A
// process the broker may not even synchronise with exists all the same.
func processRunning(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err == nil && ev == uint32(windows.WAIT_TIMEOUT)
}

// procAlive is whether the core still runs. os.Process.Signal on Windows only
// knows Kill, so signal 0 cannot ask; the pid is safe to open by number while
// the core is unreaped, since the os.Process still holds its handle.
func procAlive(p *os.Process) bool { return processRunning(p.Pid) }

// Seams over the orphan sweep's kill and wait: killPid terminates the process;
// pidAlive is whether it still runs.
var (
	killPid = func(pid int) {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		_ = windows.TerminateProcess(h, 1)
	}
	pidAlive = processRunning
)

// The sweep's PS takes no arguments and prints JSON (orphansFromJSON).
var (
	psArgs    []string
	orphansIn = orphansFromJSON
)

// psRunner lists every process with its image path and command line, as a
// JSON array of procRow, for the orphan sweep.
func psRunner() Runner {
	return func(context.Context, string, ...string) (string, string, error) {
		rows, err := processList()
		if err != nil {
			return "", err.Error(), err
		}
		b, err := json.Marshal(rows)
		if err != nil {
			return "", err.Error(), err
		}
		return string(b), "", nil
	}
}

// processList walks a Toolhelp snapshot. A process whose image cannot be read
// (a protected one, or one that just exited) is left out: it cannot be shown
// to be the core. The command line is read through winproc, which the app's
// stale-core reaper shares.
func processList() ([]procRow, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var rows []procRow
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		pid := int(e.ProcessID)
		if pid <= 4 {
			continue
		}
		image, ierr := winproc.ImagePath(pid)
		if ierr != nil {
			continue
		}
		cmdline, _ := winproc.CommandLine(pid)
		rows = append(rows, procRow{PID: pid, Image: image, Cmdline: cmdline})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("Process32Next: %w", err)
	}
	return rows, nil
}

// lsRun is unused on Windows: checkACL is the macOS ls reader.
var lsRun Runner

// aclCheck passes on Windows: the DACL is read with the owner, from the same
// handle (lstatCore, fstatCore), and judged with it in rootOnly (systemOnly).
var aclCheck = func(string) error { return nil }

// lstatCore reads a directory's kind, owner and DACL without following a
// reparse point: the handle is opened on the point itself.
func lstatCore(path string) (CoreInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return CoreInfo{}, err
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return CoreInfo{}, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	return infoOfHandle(h)
}

// fstatCore reads the kind, owner and DACL of the core already open, so the
// rule is judged on the very file that is hashed.
func fstatCore(f *os.File) (CoreInfo, error) { return infoOfHandle(windows.Handle(f.Fd())) }

func infoOfHandle(h windows.Handle) (CoreInfo, error) {
	var d windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &d); err != nil {
		return CoreInfo{}, fmt.Errorf("GetFileInformationByHandle: %w", err)
	}
	dir := d.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	reparse := d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	info := CoreInfo{Regular: !dir && !reparse, Symlink: reparse, OwnerUID: -1, SIDs: true}
	if dir {
		info.Mode |= fs.ModeDir
	}
	if reparse {
		info.Mode |= fs.ModeSymlink
	}
	owner, acl, err := privileged.HandleSecurity(h)
	if err != nil {
		return CoreInfo{}, fmt.Errorf("reading the security of the core: %w", err)
	}
	info.OwnerSID, info.ACL = owner, acl
	return info, nil
}

// openNoFollow opens the core for hashing on the file itself, never what a
// reparse point leads to, and shares it for reading only: while it is open
// nobody can open it to write or delete it.
func openNoFollow(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	var d windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &d); err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("GetFileInformationByHandle %s: %w", path, err)
	}
	if d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s is a reparse point", path)
	}
	return os.NewFile(uintptr(h), path), nil
}

// EnsureCaptureDir makes the capture directory, or secures the one there, the
// way the state directory is secured (privileged.SecureStateDir): owned by
// Administrators, a protected DACL of SYSTEM and Administrators alone. The
// core runs as LocalSystem, so nothing is handed to another user, and uid is
// ignored. A reparse point or a file in its place is refused, not replaced.
func EnsureCaptureDir(dir string, _ int) error {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("stat %s: %w", dir, err)
	default:
		if a, ok := fi.Sys().(*syscall.Win32FileAttributeData); fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 ||
			ok && a.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("refusing %s: it is a reparse point", dir)
		}
		if !fi.IsDir() {
			return fmt.Errorf("refusing %s: not a directory", dir)
		}
	}
	if err := privileged.SecureStateDir(dir); err != nil {
		return fmt.Errorf("securing %s: %w", dir, err)
	}
	return nil
}

// captureIfaceName: the capture is the adapter aliased CaptureIface.
var captureIfaceName = namedCapture

// NewGatewayPin is nil on Windows (see the file comment).
func NewGatewayPin() (PinFunc, UnpinFunc) { return nil, nil }

// NewGatewayRoute has no route to put back: the capture replaces none here.
func NewGatewayRoute() (FindGatewayRouteFunc, RestoreGatewayRouteFunc) { return nil, nil }

// NewResolverReader is nil on Windows (see the file comment).
func NewResolverReader() func() ([]netip.Addr, error) { return nil }

// NewDNSOverrider is nil on Windows (see the file comment).
func NewDNSOverrider() (DNSApplyFunc, DNSRestoreFunc) { return nil, nil }

// NewDNSWanter is nil on Windows: there is no overrider.
func NewDNSWanter() func() (DNSOverride, error) { return nil }

// NewSystemFilter is the WFP filter with no capture core to let out: enough to
// read, flush or unblock it, not to render one.
func NewSystemFilter() PF { return NewWFP("") }

// NewSystemFilterFor is the WFP filter letting out the capture core at
// corePath (design §4.1).
func NewSystemFilterFor(corePath string) PF { return NewWFP(corePath) }

// NewFilterWatcher reports every add and delete of a Noctis WFP filter, so
// the guard puts back a set another program removed at once; the 5 s check
// stays for what a notification does not cover (adapters that come and go).
func NewFilterWatcher() func(stop <-chan struct{}) <-chan struct{} {
	return NewWFPWatcher(wfpSubscribeFor(wfpProviderID, "Noctis watch"))
}

// NewSystemReplyRule is nil on Windows (see the file comment).
func NewSystemReplyRule() func() error { return nil }

// NewSystemConntrackKeeper is nil on Windows (see the file comment).
func NewSystemConntrackKeeper() *ConntrackKeeper { return nil }
