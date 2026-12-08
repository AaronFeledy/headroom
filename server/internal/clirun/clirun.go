// Package clirun runs a provider's own command-line tool as a bounded,
// non-interactive child process.
//
// Arguments are fixed by the caller and never come from configuration or a
// client. Stdin is the null device and no terminal is attached. A run is
// bounded by its timeout, and a timeout or cancellation kills the whole process
// tree: a process group on Unix, a job object on Windows, where the child
// stays suspended until it has joined the job and starts without a console
// window. Stdout is capped at 1 MiB and stderr at 64 KiB. Stderr can contain
// account details, so callers match known phrases and never log or return it.
// A child never receives the server's or the headroom CLI's bearer token.
package clirun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	maxStdout = 1 << 20
	maxStderr = 64 << 10
	// waitDelay bounds how long a run waits for descendants still holding the
	// output pipes after the child exits or is killed.
	waitDelay = 2 * time.Second
)

var (
	ErrNotFound       = errors.New("clirun: executable not found")
	ErrStart          = errors.New("clirun: could not start")
	ErrTimeout        = errors.New("clirun: timed out")
	ErrOutputTooLarge = errors.New("clirun: output too large")
)

// Command is one fixed invocation. Env is the child's complete environment;
// nil means the server's own. Timeout must be positive.
type Command struct {
	Path    string
	Args    []string
	Env     []string
	Timeout time.Duration
}

// Result holds a completed run. A nonzero exit is a result, not an error.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Runner runs a Command. Providers take one so tests can substitute a fake.
type Runner func(context.Context, Command) (Result, error)

// Run starts the command and waits for it within its timeout.
func Run(parent context.Context, command Command) (Result, error) {
	ctx, cancel := context.WithTimeout(parent, command.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command.Path, command.Args...)
	env := command.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = Env(env, nil)
	stdout := &cappedBuffer{limit: maxStdout}
	stderr := &cappedBuffer{limit: maxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay
	tree := newProcessTree(cmd)
	// os/exec calls Cancel only when the context ends before the child exits,
	// so a child that already answered is never reported as timed out, even if
	// a descendant holds its output pipe past the deadline.
	var stopped atomic.Bool
	stopTree := cmd.Cancel
	cmd.Cancel = func() error {
		stopped.Store(true)
		return stopTree()
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrStart, err)
	}
	if err := tree.started(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		tree.close()
		return Result{}, fmt.Errorf("%w: %w", ErrStart, err)
	}
	waitErr := cmd.Wait()
	tree.close()
	result := Result{Stdout: stdout.buf.Bytes(), Stderr: stderr.buf.Bytes(), ExitCode: cmd.ProcessState.ExitCode()}
	if stopped.Load() {
		if err := parent.Err(); err != nil {
			return result, fmt.Errorf("clirun: %w", err)
		}
		return result, ErrTimeout
	}
	if stdout.overflow {
		return result, ErrOutputTooLarge
	}
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return result, fmt.Errorf("clirun: wait: %w", waitErr)
	}
	return result, nil
}

// Resolve returns the first candidate that is an executable regular file, then
// falls back to name on PATH.
func Resolve(candidates []string, name string) (string, error) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0) {
			return candidate, nil
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", ErrNotFound
	}
	return path, nil
}

// headroomSecrets are the server's bearer token and the headroom CLI's, which
// no provider CLI needs.
var headroomSecrets = []string{"USAGE_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN_FILE"}

// Env returns base without Headroom's bearer tokens, the removed keys, or the
// keys being set, followed by set ("KEY=value" entries). Keys compare
// case-insensitively on Windows.
func Env(base []string, remove []string, set ...string) []string {
	drop := make(map[string]struct{}, len(remove)+len(set)+len(headroomSecrets))
	for _, key := range headroomSecrets {
		drop[envKey(key)] = struct{}{}
	}
	for _, key := range remove {
		drop[envKey(key)] = struct{}{}
	}
	for _, entry := range set {
		key, _, _ := strings.Cut(entry, "=")
		drop[envKey(key)] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(set))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, ok := drop[envKey(key)]; ok {
			continue
		}
		out = append(out, entry)
	}
	return append(out, set...)
}

func envKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

// Printable keeps CLI-reported text short and printable before a client sees
// it: control and format characters are dropped and at most limit runes kept.
func Printable(text string, limit int) string {
	out := make([]rune, 0, min(len(text), limit))
	for _, r := range text {
		if len(out) == limit {
			break
		}
		if unicode.IsPrint(r) {
			out = append(out, r)
		}
	}
	return string(out)
}

// cappedBuffer keeps the first limit bytes and drains the rest, so a noisy
// child never blocks on a full pipe.
type cappedBuffer struct {
	limit    int
	buf      bytes.Buffer
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := c.limit - c.buf.Len()
	if len(p) > room {
		c.overflow = true
		c.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}
