//go:build !windows

package grok

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func Test_GrokConstructionContext_runner_captures_stdout_without_a_stderr_pipe(t *testing.T) {
	const (
		helper = "HEADROOM_GROK_STDOUT_HELPER"
		stdout = "Fixture\n/home/grok\n"
	)
	if os.Getenv(helper) == "1" {
		// Cmd.Output captures stderr into a pipe. Assert the subprocess's
		// actual descriptor is the null device, not merely omitted in output.
		stderr, err := os.Stderr.Stat()
		null, nullErr := os.Stat(os.DevNull)
		if err != nil || nullErr != nil || !os.SameFile(stderr, null) {
			os.Exit(42)
		}
		if _, err := fmt.Fprint(os.Stderr, "fixture stderr"); err != nil {
			os.Exit(43)
		}
		if _, err := fmt.Fprint(os.Stdout, stdout); err != nil {
			os.Exit(44)
		}
		os.Exit(0)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"startup", context.Background()},
		{"runtime", t.Context()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commandCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(commandCtx, executable, "-test.run=^Test_GrokConstructionContext_runner_captures_stdout_without_a_stderr_pipe$")
			cmd.Env = []string{helper + "=1"}
			got, err := runWSLGrokPath(tc.ctx, cmd)
			if err != nil || string(got) != stdout {
				t.Fatalf("runner stdout = %q, %v (helper exit 42 means stderr was not the null device)", got, err)
			}
		})
	}
}
