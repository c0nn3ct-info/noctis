// Package winjob contains a Windows child and its descendants in a job.
package winjob

import (
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Job owns a non-inheritable handle so an owner's exit also cleans up the tree.
type Job struct {
	mu     sync.Mutex
	handle windows.Handle
}

// Adopt returns setup errors to callers that need to verify containment.
// No process in the job may leave it: everything the child starts is ended
// with it.
func Adopt(pid int) (*Job, error) { return adopt(pid, 0) }

// AdoptBreakaway is Adopt for a job a descendant may leave by asking for it
// (CREATE_BREAKAWAY_FROM_JOB), as a process that calls setsid leaves its
// process group on unix. The rest of the tree is still ended with the job.
func AdoptBreakaway(pid int) (*Job, error) {
	return adopt(pid, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
}

func adopt(pid int, limits uint32) (*Job, error) {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	job, err := createJob(process, limits)
	if err != nil {
		_ = windows.CloseHandle(process)
		return nil, err
	}
	go func() {
		defer windows.CloseHandle(process)
		// A descendant can keep a stdio pipe open after the direct child
		// exits, so close the job even if exec.Cmd.Wait is still draining I/O.
		if event, err := windows.WaitForSingleObject(process, windows.INFINITE); err == nil && event == windows.WAIT_OBJECT_0 {
			job.Close()
		}
	}()
	return job, nil
}

func createJob(process windows.Handle, limits uint32) (*Job, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	job := &Job{handle: handle}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | limits
	// The x/sys wrapper takes a uintptr, so pin the struct across the call.
	var pinner runtime.Pinner
	pinner.Pin(&info)
	_, err = windows.SetInformationJobObject(handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	pinner.Unpin()
	if err != nil {
		job.Close()
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(handle, process); err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

// Terminate ends the whole job. A closed handle has already ended the tree.
func (j *Job) Terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.handle, 1)
}

// Close releases the job and ends any processes still in it.
func (j *Job) Close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle != 0 {
		_ = windows.CloseHandle(j.handle)
		j.handle = 0
	}
}
