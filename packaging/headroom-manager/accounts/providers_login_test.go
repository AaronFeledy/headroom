package accounts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const nextCheck = "Headroom reads Antigravity's limits at its next check.\n"

// syntheticSecrets are Headroom's own secrets plus two variables the child keeps.
var syntheticSecrets = []string{
	"USAGE_AUTH_TOKEN=synthetic-usage-token",
	"HEADROOM_AUTH_TOKEN=synthetic-cli-token",
	"headroom_auth_token_file=/synthetic/token-file",
	"HEADROOM_SYNTHETIC_UNRELATED=kept",
	"AGY_CLI_DISABLE_AUTO_UPDATE=false",
}

type toolLoginCall struct {
	path           string
	stdin          io.Reader
	stdout, stderr io.Writer
	env            []string
	calls          int
}

func loginFixture(t *testing.T, found providercli.Found, result error) (Options, *bytes.Buffer, *bytes.Buffer, *toolLoginCall) {
	t.Helper()
	o, out, _ := fixture(t)
	stderr := &bytes.Buffer{}
	o.Stderr = stderr
	o.Tools = &fakeTools{t: t, found: found}
	o.Env = append(o.Env, syntheticSecrets...)
	call := &toolLoginCall{}
	o.ToolLogin = func(_ context.Context, path string, stdin io.Reader, stdout, stderr io.Writer, env []string) error {
		call.calls++
		call.path, call.stdin, call.stdout, call.stderr, call.env = path, stdin, stdout, stderr, env
		return result
	}
	o.Args = []string{"login", "antigravity"}
	return o, out, stderr, call
}

func Test_Providers_login_runs_the_located_agy_without_Headroom_secrets(t *testing.T) {
	for _, tc := range []struct {
		name, origin, wantUpdate string
	}{
		{name: "Headroom's copy", origin: "managed", wantUpdate: "AGY_CLI_DISABLE_AUTO_UPDATE=true"},
		{name: "user's own", origin: "user", wantUpdate: "AGY_CLI_DISABLE_AUTO_UPDATE=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "synthetic-agy")
			o, out, stderr, call := loginFixture(t, providercli.Found{Path: path, Origin: tc.origin}, nil)

			if err := RunProviders(t.Context(), o); err != nil {
				t.Fatal(err)
			}

			if call.calls != 1 || call.path != path || call.stdin != o.Stdin || call.stdout != o.Stdout || call.stderr != o.Stderr {
				t.Fatalf("runner got path %q and other streams", call.path)
			}
			for _, entry := range call.env {
				if strings.Contains(entry, "synthetic-usage-token") || strings.Contains(entry, "synthetic-cli-token") || strings.Contains(entry, "/synthetic/token-file") {
					t.Fatalf("child environment kept a Headroom secret: %q", entry)
				}
			}
			var updates []string
			for _, entry := range call.env {
				if strings.HasPrefix(strings.ToUpper(entry), "AGY_CLI_DISABLE_AUTO_UPDATE=") {
					updates = append(updates, entry)
				}
			}
			if !slices.Contains(call.env, "HEADROOM_SYNTHETIC_UNRELATED=kept") || len(updates) != 1 || updates[0] != tc.wantUpdate {
				t.Fatalf("child environment: %q", call.env)
			}
			if out.String() != nextCheck || stderr.Len() != 0 {
				t.Fatalf("stdout %q stderr %q", out, stderr)
			}
		})
	}
}

func Test_Providers_login_without_agy_names_the_install_command(t *testing.T) {
	o, out, _, call := loginFixture(t, providercli.Found{}, nil)
	o.Tools = &fakeTools{t: t, locateErr: providercli.ErrNotFound}

	err := RunProviders(t.Context(), o)

	want := "agy was not found. Install Headroom's copy with: headroom providers install antigravity"
	if err == nil || err.Error() != want || call.calls != 0 || out.Len() != 0 {
		t.Fatalf("got %v, calls=%d, output %q", err, call.calls, out)
	}
}

type syntheticExit struct{ code int }

func (e syntheticExit) Error() string { return "synthetic exit" }
func (e syntheticExit) ExitCode() int { return e.code }

func Test_Providers_login_nonzero_exit_is_not_an_error(t *testing.T) {
	o, out, stderr, _ := loginFixture(t, providercli.Found{Path: "/synthetic/agy", Origin: "managed"}, syntheticExit{code: 130})

	if err := RunProviders(t.Context(), o); err != nil {
		t.Fatal(err)
	}

	if stderr.String() != "agy exited with status 130.\n" || out.String() != nextCheck {
		t.Fatalf("stdout %q stderr %q", out, stderr)
	}
}

func Test_Providers_login_start_failure_is_reported(t *testing.T) {
	o, out, _, _ := loginFixture(t, providercli.Found{Path: "/synthetic/agy", Origin: "managed"}, errors.New("synthetic start failure"))

	err := RunProviders(t.Context(), o)

	if err == nil || err.Error() != "agy could not be started: synthetic start failure" || out.Len() != 0 {
		t.Fatalf("got %v, output %q", err, out)
	}
}

func Test_Providers_login_default_runner_uses_the_callers_streams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic program is a POSIX shell script")
	}
	program := filepath.Join(t.TempDir(), "synthetic-tool")
	write(t, program, "#!/bin/sh\nprintf 'args=%s\\n' \"$#\"\n/bin/cat\nprintf 'update=%s\\n' \"$AGY_CLI_DISABLE_AUTO_UPDATE\"\nexit 7\n")
	if err := os.Chmod(program, 0o700); err != nil {
		t.Fatal(err)
	}
	o, out, stderr, _ := loginFixture(t, providercli.Found{Path: program, Origin: "managed"}, nil)
	o.ToolLogin = nil
	o.Stdin = strings.NewReader("typed by the user\n")

	if err := RunProviders(t.Context(), o); err != nil {
		t.Fatal(err)
	}

	if out.String() != "args=0\ntyped by the user\nupdate=true\n"+nextCheck || stderr.String() != "agy exited with status 7.\n" {
		t.Fatalf("stdout %q stderr %q", out, stderr)
	}
}
