//go:build !windows

package clirun_test

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

func processRunning(pid int) bool { return syscall.Kill(pid, 0) == nil }

func Test_Run_child_leads_its_own_session(t *testing.T) {
	if os.Getenv(helperMode) == "session" {
		sid, err := unix.Getsid(0)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Print(sid == os.Getpid())
		os.Exit(0)
	}

	// Given
	command := helper("session", 10*time.Second)
	command.Args = []string{"-test.run=^Test_Run_child_leads_its_own_session$"}

	// When
	result, err := clirun.Run(context.Background(), command)

	// Then
	if err != nil || result.ExitCode != 0 || string(result.Stdout) != "true" {
		t.Fatalf("err=%v exit=%d session leader=%q, want true", err, result.ExitCode, result.Stdout)
	}
}
