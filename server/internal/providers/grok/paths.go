package grok

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

type credentialPathProbes struct {
	stat func(string) (os.FileInfo, error)
	wsl  func(context.Context) ([]byte, error)
}

func resolveCredentialsPath(ctx context.Context, override string) (string, error) {
	probes := credentialPathProbes{stat: os.Stat}
	if runtime.GOOS == "windows" {
		probes.wsl = func(ctx context.Context) ([]byte, error) {
			cmd := exec.CommandContext(ctx, "wsl.exe", "sh", "-lc", `printf '%s\n%s' "$WSL_DISTRO_NAME" "$HOME"`)
			cmd.Env = clirun.Env(os.Environ(), nil)
			clirun.HideWindow(cmd)
			return runWSLGrokPath(ctx, cmd)
		}
	}
	return discoverCredentialsPath(ctx, override, probes)
}

func discoverCredentialsPath(ctx context.Context, override string, probes credentialPathProbes) (path string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	defer func() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			path, err = "", ctxErr
		}
	}()
	if override != "" {
		return expandHome(override)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	primary := filepath.Join(home, ".grok", "auth.json")
	exists, err := probeCredentialsPath(ctx, primary, probes.stat)
	if err != nil {
		return "", err
	}
	if exists {
		return primary, nil
	}
	if probes.wsl != nil {
		fallback, err := resolveWindowsWSLGrokAuthPath(ctx, probes.wsl)
		if err != nil {
			return "", err
		}
		if fallback != "" {
			exists, err := probeCredentialsPath(ctx, fallback, probes.stat)
			if err != nil {
				return "", err
			}
			if exists {
				return fallback, nil
			}
		}
	}
	return primary, nil
}

func probeCredentialsPath(ctx context.Context, path string, stat func(string) (os.FileInfo, error)) (bool, error) {
	if ctx.Done() == nil {
		_, err := stat(path)
		return err == nil, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// A UNC stat may stall in the OS. Let that read-only probe finish on its
	// own so the runtime enable does not hold the provider mutex past expiry.
	found := make(chan bool, 1)
	go func() {
		_, err := stat(path)
		found <- err == nil
	}()
	select {
	case exists := <-found:
		return exists, ctx.Err()
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

func runWSLGrokPath(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if ctx.Done() != nil {
		// Bound pipe cleanup if a descendant inherits a pipe from wsl.exe.
		cmd.WaitDelay = 100 * time.Millisecond
	}
	err := cmd.Run()
	return stdout.Bytes(), err
}

func resolveWindowsWSLGrokAuthPath(ctx context.Context, run func(context.Context) ([]byte, error)) (string, error) {
	stdout, err := run(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", nil
	}
	lines := strings.Split(strings.ReplaceAll(string(stdout), "\r", ""), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) == "" || strings.TrimSpace(lines[1]) == "" {
		return "", nil
	}
	base := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(lines[1]), "/", `\`), `\`)
	if !strings.HasPrefix(base, `\`) {
		base = `\` + base
	}
	return filepath.Join(`\\wsl.localhost\`+strings.TrimSpace(lines[0])+base, ".grok", "auth.json"), nil
}
