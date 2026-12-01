//go:build !windows

package clirun_test

import (
	"context"
	"errors"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

func Test_Run_timeout_kills_the_process_tree(t *testing.T) {
	// Given a child that starts a grandchild and both sleep a minute.
	started := time.Now()

	// When
	result, err := clirun.Run(context.Background(), helper("tree", time.Second))

	// Then
	if !errors.Is(err, clirun.ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("run took %s", elapsed)
	}
	pid, convErr := strconv.Atoi(string(result.Stdout))
	if convErr != nil {
		t.Fatalf("grandchild pid %q: %v", result.Stdout, convErr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
