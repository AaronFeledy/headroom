package accounts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
)

const noAutoUpdate = "AGY_CLI_DISABLE_AUTO_UPDATE"

func (o Options) runToolSignIn(ctx context.Context, c providerCommand) error {
	tool, err := providerTool(c.id)
	if err != nil {
		return err
	}
	found, err := o.Tools.Locate(tool.ID)
	if err != nil {
		return fmt.Errorf("%s was not found. Install Headroom's copy with: headroom providers install %s", tool.Command, tool.ID)
	}
	env := toolLoginEnvironment(o.Env, found.Origin == "managed")
	if err := o.ToolLogin(ctx, found.Path, o.Stdin, o.Stdout, o.Stderr, env); err != nil {
		var exit interface{ ExitCode() int }
		if !errors.As(err, &exit) {
			return fmt.Errorf("%s could not be started: %w", tool.Command, err)
		}
		// The exit status says nothing about whether the user signed in.
		fmt.Fprintf(o.Stderr, "%s exited with status %d.\n", tool.Command, exit.ExitCode())
	}
	_, err = fmt.Fprintf(o.Stdout, "Headroom reads %s's limits at its next check.\n", providerLabel(c.id))
	return err
}

// toolLoginEnvironment is env without Headroom's own secrets. Headroom's copy
// also never updates itself, because its folder is read-only.
func toolLoginEnvironment(env []string, managed bool) []string {
	result := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "USAGE_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN_FILE":
			continue
		}
		if managed && (key == noAutoUpdate || runtime.GOOS == "windows" && strings.EqualFold(key, noAutoUpdate)) {
			continue
		}
		result = append(result, entry)
	}
	if managed {
		result = append(result, noAutoUpdate+"=true")
	}
	return result
}

// runToolLogin starts the program with no arguments on the caller's terminal.
// It is not tied to ctx: the program owns the terminal, Ctrl+C included.
func runToolLogin(_ context.Context, path string, stdin io.Reader, stdout, stderr io.Writer, env []string) error {
	cmd := exec.Command(path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.Env = env
	return cmd.Run()
}
