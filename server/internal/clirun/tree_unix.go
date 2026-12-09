//go:build !windows

package clirun

import (
	"os/exec"
	"syscall"
)

// processTree starts the child in a new session without a controlling terminal.
// The child also leads its own process group, so cancellation and cleanup
// reach every descendant that stayed in it.
type processTree struct{ pgid int }

func newProcessTree(cmd *exec.Cmd) *processTree {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return &processTree{}
}

func (t *processTree) started(cmd *exec.Cmd) error {
	t.pgid = cmd.Process.Pid
	return nil
}

// close stops descendants left behind after the child itself exited.
func (t *processTree) close() {
	if t.pgid > 0 {
		_ = syscall.Kill(-t.pgid, syscall.SIGKILL)
	}
}

// HideWindow prevents a child process from flashing a console window on
// Windows. It is a no-op on Unix.
func HideWindow(_ *exec.Cmd) {}
