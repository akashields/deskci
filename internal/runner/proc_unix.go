//go:build !windows

package runner

import (
	"context"
	"os/exec"
	"syscall"
)

// startWithProcessTree launches cmd in its own process group so cancelling ctx
// terminates the entire child process tree cleanly on Linux/WSL/macOS.
func startWithProcessTree(ctx context.Context, cmd *exec.Cmd) (cleanup func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return func() {}, err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-done:
		}
	}()
	return func() { close(done) }, nil
}
