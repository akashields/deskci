//go:build windows

package runner

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startWithProcessTree launches cmd and binds it to a Windows Job Object configured
// with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so cancelling ctx terminates the entire
// process tree (pwsh -> dotnet -> MSBuild -> VBCSCompiler) without leaving file locks.
func startWithProcessTree(ctx context.Context, cmd *exec.Cmd) (cleanup func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}

	jobHandle, jerr := windows.CreateJobObject(nil, nil)
	if jerr != nil {
		// Fallback to normal start if Job Object creation is unavailable
		if err := cmd.Start(); err != nil {
			return func() {}, err
		}
		go func() {
			<-ctx.Done()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}()
		return func() {}, nil
	}

	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, _ = windows.SetInformationJobObject(
		jobHandle,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)

	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(jobHandle)
		return func() {}, err
	}

	assigned := false
	if procHandle, herr := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); herr == nil {
		if windows.AssignProcessToJobObject(jobHandle, procHandle) == nil {
			assigned = true
		}
		_ = windows.CloseHandle(procHandle)
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.TerminateJobObject(jobHandle, 1)
			if cmd.Process != nil {
				// Always run taskkill /F /T as a belt-and-suspenders fallback in case
				// a grandchild process escaped or AssignProcessToJobObject was blocked.
				if !assigned {
					_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
				}
				_ = cmd.Process.Kill()
			}
		case <-done:
		}
	}()

	return func() {
		close(done)
		_ = windows.CloseHandle(jobHandle)
	}, nil
}
