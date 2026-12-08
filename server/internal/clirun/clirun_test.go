package clirun_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

const helperMode = "CLIRUN_TEST_HELPER"

// TestMain turns this test binary into the child process, so no test runs a
// real provider CLI.
func TestMain(m *testing.M) {
	switch os.Getenv(helperMode) {
	case "", "session":
		os.Exit(m.Run())
	case "env":
		fmt.Print(strings.Join(os.Environ(), "\n"))
	case "flood":
		fmt.Print(strings.Repeat("x", 1<<20+1))
	case "exit":
		fmt.Fprint(os.Stderr, "Error: not logged in")
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Minute)
	case "orphan":
		// The usage reply is complete, but a descendant keeps stdout open.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), helperMode+"=sleep")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		fmt.Printf("done %d", child.Process.Pid)
	case "tree":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), helperMode+"=sleep")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		fmt.Print(child.Process.Pid)
		os.Stdout.Close()
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helper(mode string, timeout time.Duration) clirun.Command {
	return clirun.Command{Path: os.Args[0], Env: append(os.Environ(), helperMode+"="+mode), Timeout: timeout}
}

func Test_Run_timeout_kills_the_process_tree(t *testing.T) {
	// Given a child that starts a grandchild at once and both sleep a minute.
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
	for processRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func Test_Run_keeps_output_when_a_descendant_holds_the_pipe_past_the_deadline(t *testing.T) {
	// Given a child that answers and exits at once while its own child keeps
	// stdout open. The deadline equals the two-second pipe wait, so it passes
	// while Run still waits for the pipe after any exit under two seconds.

	// When
	result, err := clirun.Run(context.Background(), helper("orphan", 2*time.Second))

	// Then
	if err != nil {
		t.Fatalf("err = %v, want the completed output", err)
	}
	var pid int
	if _, scanErr := fmt.Sscanf(string(result.Stdout), "done %d", &pid); scanErr != nil {
		t.Fatalf("stdout = %q: %v", result.Stdout, scanErr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for processRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("descendant %d still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func Test_Run_reports_nonzero_exit_as_a_result(t *testing.T) {
	// When
	result, err := clirun.Run(context.Background(), helper("exit", 10*time.Second))

	// Then
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if result.ExitCode != 3 || string(result.Stderr) != "Error: not logged in" {
		t.Fatalf("result = %+v", result)
	}
}

func Test_Run_parent_cancellation_is_not_a_timeout(t *testing.T) {
	// Given
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)

	// When
	_, err := clirun.Run(ctx, helper("sleep", time.Minute))

	// Then
	if !errors.Is(err, context.Canceled) || errors.Is(err, clirun.ErrTimeout) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func Test_Run_rejects_stdout_over_one_MiB(t *testing.T) {
	// When
	result, err := clirun.Run(context.Background(), helper("flood", 10*time.Second))

	// Then
	if !errors.Is(err, clirun.ErrOutputTooLarge) {
		t.Fatalf("err = %v, want ErrOutputTooLarge", err)
	}
	if len(result.Stdout) != 1<<20 {
		t.Fatalf("kept %d bytes, want 1 MiB", len(result.Stdout))
	}
}

func Test_Run_passes_exactly_the_filtered_environment(t *testing.T) {
	// Given
	env := clirun.Env([]string{"KEEP=1", "META_API_KEY=secret", "NO_COLOR=0"}, []string{"META_API_KEY"}, "NO_COLOR=1", helperMode+"=env")

	// When
	result, err := clirun.Run(context.Background(), clirun.Command{Path: os.Args[0], Env: env, Timeout: 10 * time.Second})

	// Then
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, entry := range strings.Split(string(result.Stdout), "\n") {
		got[entry] = true
	}
	if !got["KEEP=1"] || !got["NO_COLOR=1"] || got["NO_COLOR=0"] || got["META_API_KEY=secret"] {
		t.Fatalf("child env = %q", result.Stdout)
	}
}

func Test_Run_with_nil_env_inherits_everything_but_headroom_tokens(t *testing.T) {
	// Given
	t.Setenv(helperMode, "env")
	t.Setenv("USAGE_AUTH_TOKEN", "server-secret")
	t.Setenv("HEADROOM_AUTH_TOKEN", "cli-secret")
	t.Setenv("HEADROOM_AUTH_TOKEN_FILE", "/secret/token")
	t.Setenv("CLIRUN_KEEP", "1")

	// When
	result, err := clirun.Run(context.Background(), clirun.Command{Path: os.Args[0], Timeout: 10 * time.Second})

	// Then
	if err != nil {
		t.Fatal(err)
	}
	if out := string(result.Stdout); !strings.Contains(out, "CLIRUN_KEEP=1") || strings.Contains(out, "server-secret") ||
		strings.Contains(out, "cli-secret") || strings.Contains(out, "/secret/token") {
		t.Fatalf("child env = %q", result.Stdout)
	}
}

func Test_Run_reports_a_missing_executable_as_not_started(t *testing.T) {
	// When
	_, err := clirun.Run(context.Background(), clirun.Command{Path: filepath.Join(t.TempDir(), "missing"), Env: []string{}, Timeout: time.Second})

	// Then
	if !errors.Is(err, clirun.ErrStart) {
		t.Fatalf("err = %v, want ErrStart", err)
	}
}

func Test_Env_removes_headroom_tokens_and_overrides_keys(t *testing.T) {
	// When
	got := clirun.Env([]string{"A=1", "META_API_KEY=x", "USAGE_AUTH_TOKEN=server-secret", "HEADROOM_AUTH_TOKEN=cli-secret",
		"HEADROOM_AUTH_TOKEN_FILE=/secret/token", "B=2", "C=3"}, []string{"META_API_KEY"}, "B=override", "D=4")

	// Then
	want := []string{"A=1", "C=3", "B=override", "D=4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

func Test_Resolve_prefers_an_executable_candidate_then_PATH(t *testing.T) {
	// Given
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	runnable := filepath.Join(dir, "runnable")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runnable, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())

	// When
	found, err := clirun.Resolve([]string{"", filepath.Join(dir, "missing"), runnable}, "tool")
	_, missingErr := clirun.Resolve([]string{filepath.Join(dir, "missing")}, "tool")

	// Then
	if err != nil || found != runnable {
		t.Fatalf("Resolve = %q, %v", found, err)
	}
	if !errors.Is(missingErr, clirun.ErrNotFound) {
		t.Fatalf("missing err = %v", missingErr)
	}
	if runtime.GOOS != "windows" {
		if _, err := clirun.Resolve([]string{plain}, "tool"); !errors.Is(err, clirun.ErrNotFound) {
			t.Fatalf("non-executable candidate err = %v", err)
		}
	}
}
