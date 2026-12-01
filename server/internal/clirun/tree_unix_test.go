//go:build !windows

package clirun_test

import "syscall"

func processRunning(pid int) bool { return syscall.Kill(pid, 0) == nil }
