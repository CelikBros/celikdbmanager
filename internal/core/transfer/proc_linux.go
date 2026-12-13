//go:build linux

package transfer

import (
	"os/exec"
	"runtime"
	"syscall"
)

// tieToTool starts a client program so that it ends with the tool
// (prctl(2), PR_SET_PDEATHSIG: the child is sent SIGKILL when the thread
// that started it ends; the goroutine is locked to its thread until the
// program has ended, so that this thread is the tool's for as long), in a
// process group of its own (setpgid(2)), the whole of which a stop or the
// time limit kills (kill(2) with a negative process id) rather than the
// program alone. It returns what to call once the program has ended.
func tieToTool(cmd *exec.Cmd) func() {
	runtime.LockOSThread()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return runtime.UnlockOSThread
}
