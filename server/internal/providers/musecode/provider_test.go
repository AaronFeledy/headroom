package musecode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const sampleUsage = `{"schemaVersion":1,"allowance":{"asOfMs":1793037245064,"source":"mint","tier":"Muse Code Power Usage","weekly":{"resetsAtMs":1793577600000,"usedPercent":5},"window":{"resetsAtMs":1793053104000,"usedPercent":15}},"reason":null,"hint":null,"future":{"x":1}}`

const oauthAuth = `{"schema_version":2,"providers":{"meta":{"mechanism":"oauth","storage":"file","user_email":"fixture@example.test","access_token":"never-read"}}}`

// fakeRunner records each command and answers without starting a process.
type fakeRunner struct {
	result   clirun.Result
	err      error
	commands []clirun.Command
}

func (f *fakeRunner) run(_ context.Context, command clirun.Command) (clirun.Result, error) {
	f.commands = append(f.commands, command)
	return f.result, f.err
}

type fixture struct {
	home     string
	authPath string
	runner   *fakeRunner
	provider *Provider
}

// newFixture builds a provider over a temporary home holding a placeholder
// muse binary (never executed) and, when auth is nonempty, an auth file.
func newFixture(t *testing.T, auth string, result clirun.Result) *fixture {
	t.Helper()
	home := t.TempDir()
	authPath := filepath.Join(home, ".config", "muse", "auth.json")
	if auth != "" {
		writeFile(t, authPath, auth, 0o600)
	}
	writeFile(t, filepath.Join(home, ".local", "bin", "muse"), "#!/bin/sh\nexit 99\n", 0o700)
	runner := &fakeRunner{result: result}
	provider := NewProvider(Options{
		Environment: winprofile.Environment{GOOS: "linux", Home: home, Env: func(string) string { return "" }},
		Run:         runner.run,
	})
	return &fixture{home: home, authPath: authPath, runner: runner, provider: provider}
}

func writeFile(t *testing.T, path string, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func fetch(t *testing.T, provider *Provider) usage.UsageData {
	t.Helper()
	data, err := provider.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error = %v", err)
	}
	return data
}

func errorText(data usage.UsageData) string {
	if data.Error == nil {
		return ""
	}
	return *data.Error
}

func Test_Fetch_maps_oauth_usage_to_session_and_weekly_meters(t *testing.T) {
	// Given
	f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(sampleUsage)})

	// When
	data := fetch(t, f.provider)

	// Then
	if data.Error != nil {
		t.Fatalf("error = %q", *data.Error)
	}
	want := []struct {
		id, label string
		percent   float64
		reset     time.Time
	}{
		{usage.BucketSession, "5-Hour", 15, time.UnixMilli(1793053104000).UTC()},
		{usage.BucketWeekly, "Weekly", 5, time.UnixMilli(1793577600000).UTC()},
	}
	if len(data.Buckets) != len(want) {
		t.Fatalf("buckets = %#v", data.Buckets)
	}
	for i, w := range want {
		got := data.Buckets[i]
		if got.ID != w.id || got.Label != w.label || got.Utilization != w.percent || got.Measurement != usage.MeasurementPercent || got.ResetsAt == nil || !got.ResetsAt.Equal(w.reset) || got.StartsAt != nil {
			t.Fatalf("bucket %d = %#v, want %+v", i, got, w)
		}
	}
	if data.Subtitle == nil || *data.Subtitle != "Muse Code Power Usage" {
		t.Fatalf("subtitle = %v", data.Subtitle)
	}
	if data.Auth.State != "signed_in" || data.Auth.Source == nil || *data.Auth.Source != (usage.AuthSource{Kind: "cli", Name: "muse"}) || data.Auth.SignInCommand != nil {
		t.Fatalf("auth = %#v", data.Auth)
	}
	if data.CredentialEpoch == nil {
		t.Fatal("credential epoch missing")
	}
	command := f.runner.commands[0]
	if command.Path != filepath.Join(f.home, ".local", "bin", "muse") || !slices.Equal(command.Args, []string{"usage", "--json"}) || command.Timeout != 30*time.Second {
		t.Fatalf("command = %#v", command)
	}
}

func Test_Fetch_clamps_percent_and_omits_an_idle_session_window(t *testing.T) {
	// Given
	f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(`{"schemaVersion":1,"allowance":{"weekly":{"resetsAtMs":1793577600000,"usedPercent":140}}}`)})

	// When
	data := fetch(t, f.provider)

	// Then
	if len(data.Buckets) != 1 || data.Buckets[0].ID != usage.BucketWeekly || data.Buckets[0].Utilization != 100 {
		t.Fatalf("buckets = %#v, want weekly only at 100", data.Buckets)
	}
}

func Test_Fetch_maps_null_allowance_reasons(t *testing.T) {
	for _, tt := range []struct {
		reason string
		want   string
	}{
		{"api_key", apiKeyMessage},
		{"no_allowance", noAllowanceMessage},
		{"server_sent_no_usage", failedMessage},
		{strings.Repeat("unrecognized ", 50), failedMessage},
	} {
		t.Run(tt.reason[:min(len(tt.reason), 20)], func(t *testing.T) {
			// Given
			f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(`{"schemaVersion":1,"allowance":null,"reason":"` + tt.reason + `"}`)})

			// When
			data := fetch(t, f.provider)

			// Then
			if errorText(data) != tt.want || len(data.Buckets) != 0 || data.Auth.State != "signed_in" {
				t.Fatalf("data = error %q buckets %d state %s", errorText(data), len(data.Buckets), data.Auth.State)
			}
			if data.FetchFailure == nil || data.FetchFailure.Kind != usage.FailureOther || data.CredentialEpoch == nil {
				t.Fatalf("failure = %#v epoch %v", data.FetchFailure, data.CredentialEpoch)
			}
		})
	}
}

func Test_Fetch_api_key_sign_in_runs_nothing(t *testing.T) {
	// Given
	f := newFixture(t, `{"providers":{"meta":{"mechanism":"api_key","storage":"file"}}}`, clirun.Result{Stdout: []byte(sampleUsage)})

	// When
	data := fetch(t, f.provider)

	// Then
	if len(f.runner.commands) != 0 {
		t.Fatalf("ran %d commands", len(f.runner.commands))
	}
	if errorText(data) != apiKeyMessage || data.Auth.State != "signed_in" {
		t.Fatalf("error %q state %s", errorText(data), data.Auth.State)
	}
}

func Test_Fetch_without_an_oauth_sign_in_is_signed_out_and_runs_nothing(t *testing.T) {
	for name, auth := range map[string]string{
		"missing file":    "",
		"other mechanism": `{"providers":{"meta":{"mechanism":"device"}}}`,
		"no meta":         `{"providers":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			f := newFixture(t, auth, clirun.Result{Stdout: []byte(sampleUsage)})

			// When
			data := fetch(t, f.provider)

			// Then
			if len(f.runner.commands) != 0 {
				t.Fatalf("ran %d commands", len(f.runner.commands))
			}
			if data.Auth.State != "signed_out" || data.Auth.SignInCommand == nil || *data.Auth.SignInCommand != "muse" || data.Error == nil {
				t.Fatalf("auth = %#v error %q", data.Auth, errorText(data))
			}
		})
	}
}

func Test_Fetch_not_logged_in_stderr_is_signed_out(t *testing.T) {
	// Given
	f := newFixture(t, oauthAuth, clirun.Result{ExitCode: 1, Stderr: []byte("Error: Not logged in as fixture@example.test")})

	// When
	data := fetch(t, f.provider)

	// Then
	if data.Auth.State != "signed_out" || errorText(data) != notSignedInMessage {
		t.Fatalf("state %s error %q", data.Auth.State, errorText(data))
	}
	if strings.Contains(errorText(data), "fixture@") {
		t.Fatal("stderr leaked into the error")
	}
}

func Test_Fetch_other_failures_never_echo_output(t *testing.T) {
	for name, tt := range map[string]struct {
		result clirun.Result
		err    error
		want   string
	}{
		"exit":    {result: clirun.Result{ExitCode: 2, Stderr: []byte("secret-ish detail")}, want: failedMessage},
		"timeout": {err: clirun.ErrTimeout, want: timeoutMessage},
		"garbage": {result: clirun.Result{Stdout: []byte("secret-ish detail")}, want: changedMessage},
		"schema":  {result: clirun.Result{Stdout: []byte(`{"schemaVersion":2,"allowance":{"weekly":{"usedPercent":1}}}`)}, want: changedMessage},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			f := newFixture(t, oauthAuth, tt.result)
			f.runner.err = tt.err

			// When
			data := fetch(t, f.provider)

			// Then
			if errorText(data) != tt.want || data.FetchFailure == nil || data.FetchFailure.Kind != usage.FailureOther || data.Auth.State != "signed_in" {
				t.Fatalf("error %q failure %#v state %s", errorText(data), data.FetchFailure, data.Auth.State)
			}
		})
	}
}

func Test_Fetch_missing_binary_keeps_the_sign_in_and_runs_nothing(t *testing.T) {
	// Given
	f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(sampleUsage)})
	if err := os.Remove(filepath.Join(f.home, ".local", "bin", "muse")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())

	// When
	data := fetch(t, f.provider)

	// Then
	if len(f.runner.commands) != 0 || errorText(data) != notFoundMessage || data.Auth.State != "signed_in" {
		t.Fatalf("commands %d error %q state %s", len(f.runner.commands), errorText(data), data.Auth.State)
	}
}

func Test_Fetch_child_environment_drops_META_API_KEY_and_adds_overrides(t *testing.T) {
	// Given
	t.Setenv("META_API_KEY", "fixture-key")
	t.Setenv("MUSE_LOGIN", "1")
	f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(sampleUsage)})
	custom := filepath.Join(t.TempDir(), "custom-auth.json")
	writeFile(t, custom, oauthAuth, 0o600)
	f.provider.configured = custom

	// When
	fetch(t, f.provider)

	// Then
	env := f.runner.commands[0].Env
	for _, entry := range env {
		if strings.HasPrefix(entry, "META_API_KEY=") || entry == "MUSE_LOGIN=1" {
			t.Fatalf("child env carried %q", entry)
		}
	}
	for _, want := range []string{"MUSE_NO_AUTO_UPDATE=1", "MUSE_LOGIN=0", "MUSE_LAUNCHER_INSTALL=0", "NO_COLOR=1", "MUSE_AUTH_PATH=" + custom} {
		if !slices.Contains(env, want) {
			t.Fatalf("child env lacks %s", want)
		}
	}
}

func Test_Fetch_credential_epoch_follows_the_recorded_account(t *testing.T) {
	// Given
	f := newFixture(t, oauthAuth, clirun.Result{Stdout: []byte(sampleUsage)})
	first := fetch(t, f.provider).CredentialEpoch
	again := fetch(t, f.provider).CredentialEpoch

	// When
	writeFile(t, f.authPath, strings.Replace(oauthAuth, "fixture@", "other@", 1), 0o600)
	switched := fetch(t, f.provider).CredentialEpoch

	// Then
	if first == nil || again == nil || *first != *again {
		t.Fatalf("epoch changed without a new sign-in")
	}
	if switched == nil || *switched == *first {
		t.Fatal("epoch kept after the account changed")
	}
}

func Test_authPath_order(t *testing.T) {
	env := map[string]string{}
	provider := NewProvider(Options{Environment: winprofile.Environment{GOOS: "linux", Home: "/home/u", Env: func(key string) string { return env[key] }}})
	if got := provider.authPath(); got != filepath.Join("/home/u", ".config", "muse", "auth.json") {
		t.Fatalf("default = %q", got)
	}
	env["XDG_CONFIG_HOME"] = "/xdg"
	if got := provider.authPath(); got != filepath.Join("/xdg", "muse", "auth.json") {
		t.Fatalf("xdg = %q", got)
	}
	env["MUSE_AUTH_PATH"] = "/env/auth.json"
	if got := provider.authPath(); got != "/env/auth.json" {
		t.Fatalf("env = %q", got)
	}
	provider.configured = "~/configured.json"
	if got := provider.authPath(); got != filepath.Join("/home/u", "configured.json") {
		t.Fatalf("configured = %q", got)
	}
}

func Test_Fetch_marks_only_started_runs_as_responded(t *testing.T) {
	for name, tt := range map[string]struct {
		auth      string
		result    clirun.Result
		err       error
		noBinary  bool
		wantStart bool
		// called is a runner call whose process never started.
		called bool
	}{
		"missing auth file":  {},
		"unreadable auth":    {auth: "{"},
		"api key":            {auth: `{"providers":{"meta":{"mechanism":"api_key"}}}`},
		"missing binary":     {auth: oauthAuth, noBinary: true},
		"timeout":            {auth: oauthAuth, err: clirun.ErrTimeout, wantStart: true},
		"output too large":   {auth: oauthAuth, err: clirun.ErrOutputTooLarge, wantStart: true},
		"nonzero exit":       {auth: oauthAuth, result: clirun.Result{ExitCode: 2}, wantStart: true},
		"not logged in":      {auth: oauthAuth, result: clirun.Result{ExitCode: 1, Stderr: []byte("not logged in")}, wantStart: true},
		"unparseable output": {auth: oauthAuth, result: clirun.Result{Stdout: []byte("?")}, wantStart: true},
		"start failure":      {auth: oauthAuth, err: fmt.Errorf("%w: exec format error", clirun.ErrStart), called: true},
		"wait failure":       {auth: oauthAuth, err: errors.New("clirun: wait: broken pipe"), wantStart: true},
		"empty reason":       {auth: oauthAuth, result: clirun.Result{Stdout: []byte(`{"schemaVersion":1,"allowance":null,"reason":""}`)}, wantStart: true},
		"null allowance":     {auth: oauthAuth, result: clirun.Result{Stdout: []byte(`{"schemaVersion":1,"allowance":null,"reason":"no_allowance"}`)}, wantStart: true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			f := newFixture(t, tt.auth, tt.result)
			f.runner.err = tt.err
			if tt.noBinary {
				t.Setenv("PATH", t.TempDir())
				if err := os.Remove(filepath.Join(f.home, ".local", "bin", "muse")); err != nil {
					t.Fatal(err)
				}
			}

			// When
			data := fetch(t, f.provider)

			// Then
			if started := len(f.runner.commands) == 1; started != (tt.wantStart || tt.called) {
				t.Fatalf("started = %v, want %v", started, tt.wantStart)
			}
			if data.FetchFailure == nil || data.FetchFailure.Responded != tt.wantStart {
				t.Fatalf("failure = %#v, want Responded %v", data.FetchFailure, tt.wantStart)
			}
		})
	}
}
