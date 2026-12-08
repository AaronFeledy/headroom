package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli/providerclitest"
)

const sampleUsage = `{"conversation_id":"","status":"SUCCESS","response":"...","duration_seconds":0,"num_turns":0,
 "command":{"name":"usage","data":{"groups":[
  {"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.63,"reset_time":"2026-10-24T01:11:19Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0.85,"reset_time":"2026-10-21T15:45:28Z"}]},
  {"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.886,"reset_time":"2026-10-25T11:50:43Z"},{"id":"3p-5h","window":"5h","disabled":true,"remaining_fraction":1}]}]}}}`

// fakeRunner records each command and answers without starting a process.
type fakeRunner struct {
	result   clirun.Result
	err      error
	commands []clirun.Command
	during   func(clirun.Command)
}

func (f *fakeRunner) run(_ context.Context, command clirun.Command) (clirun.Result, error) {
	f.commands = append(f.commands, command)
	if f.during != nil {
		f.during(command)
	}
	return f.result, f.err
}

// agyFixture is a temporary home with a hermetic agy search: the only fixed
// location is <home>/.local/bin/agy and PATH never matches.
type agyFixture struct {
	home, own string
	// copySearch is the provider's view of Headroom's copy, for WriteCopy.
	copySearch providercli.Search
}

var testPlatform, _ = providercli.PlatformFor("linux", "amd64", false, 4096)

func newAGYFixture(t *testing.T) agyFixture {
	t.Helper()
	home := providerclitest.TempHome(t)
	tool, _ := providercli.Lookup("antigravity")
	return agyFixture{
		home:       home,
		own:        filepath.Join(home, ".local", "bin", "agy"),
		copySearch: providercli.Search{Tool: tool, GOOS: "linux", Home: home, Env: noEnv, Platform: &testPlatform},
	}
}

func noEnv(string) string { return "" }

// installOwn writes a placeholder user agy that is never executed.
func (f agyFixture) installOwn(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.own, []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// writeCopy writes a synthetic Headroom copy; copies need Unix modes.
func (f agyFixture) writeCopy(t *testing.T, version string) providercli.Found {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("synthetic copies use Unix modes")
	}
	return providerclitest.WriteCopy(t, f.copySearch, providerclitest.Copy{Version: version, Payload: []byte("agy " + version)})
}

// provider builds a provider whose Search is filled from Environment except
// for the hermetic candidates, PATH lookup, and platform.
func (f agyFixture) provider(result clirun.Result, copySignIn string) (*Provider, *fakeRunner) {
	runner := &fakeRunner{result: result}
	provider := NewProvider(Options{
		Environment: winprofile.Environment{GOOS: "linux", Home: f.home, Env: noEnv},
		Search: providercli.Search{
			Candidates: []string{f.own},
			LookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
			Platform:   &testPlatform,
		},
		CopySignInCommand: copySignIn,
		Run:               runner.run,
	})
	return provider, runner
}

// newProvider builds a provider over a temporary home holding a placeholder
// agy binary (never executed) when installed is true.
func newProvider(t *testing.T, installed bool, result clirun.Result) (*Provider, *fakeRunner, string) {
	t.Helper()
	fixture := newAGYFixture(t)
	if installed {
		fixture.installOwn(t)
	}
	provider, runner := fixture.provider(result, "")
	return provider, runner, fixture.own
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

func envValue(env []string, key string) (string, bool) {
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && name == key {
			return value, true
		}
	}
	return "", false
}

func Test_Fetch_maps_groups_to_session_weekly_and_claude_gpt_meters(t *testing.T) {
	// Given
	t.Setenv("USAGE_AUTH_TOKEN", "fixture")
	provider, runner, binary := newProvider(t, true, clirun.Result{Stdout: []byte(sampleUsage)})

	// When
	data := fetch(t, provider)

	// Then
	if data.Error != nil {
		t.Fatalf("error = %q", *data.Error)
	}
	want := []struct {
		id, label string
		percent   float64
		reset     string
	}{
		{usage.BucketSession, "Gemini 5-Hour", 15, "2026-10-21T15:45:28Z"},
		{usage.BucketWeekly, "Gemini Weekly", 37, "2026-10-24T01:11:19Z"},
		{"weekly_claude_gpt", "Claude and GPT Weekly", 11.4, "2026-10-25T11:50:43Z"},
	}
	if len(data.Buckets) != len(want) {
		t.Fatalf("buckets = %#v", data.Buckets)
	}
	for i, w := range want {
		got := data.Buckets[i]
		if got.ID != w.id || got.Label != w.label || got.Measurement != usage.MeasurementPercent || got.ResetsAt == nil || got.ResetsAt.Format(time.RFC3339) != w.reset {
			t.Fatalf("bucket %d = %#v, want %+v", i, got, w)
		}
		if got.Utilization != w.percent {
			t.Fatalf("bucket %d utilization = %v, want %v", i, got.Utilization, w.percent)
		}
	}
	if data.Auth.State != "signed_in" || data.Auth.Source == nil || *data.Auth.Source != (usage.AuthSource{Kind: "cli", Name: "agy"}) || data.CredentialEpoch == nil {
		t.Fatalf("auth = %#v epoch %v", data.Auth, data.CredentialEpoch)
	}
	command := runner.commands[0]
	if command.Path != binary || !slices.Equal(command.Args, []string{"usage", "--json"}) || command.Timeout != 90*time.Second {
		t.Fatalf("command path = %q, args = %q, timeout = %v", command.Path, command.Args, command.Timeout)
	}
	if value, _ := envValue(command.Env, "AGY_CLI_DISABLE_AUTO_UPDATE"); value != "true" {
		t.Fatalf("AGY_CLI_DISABLE_AUTO_UPDATE = %q", value)
	}
	if value, _ := envValue(command.Env, "NO_COLOR"); value != "1" {
		t.Fatalf("NO_COLOR = %q", value)
	}
	if _, present := envValue(command.Env, "USAGE_AUTH_TOKEN"); present {
		t.Fatal("server bearer token reached the CLI")
	}
}

func Test_Fetch_slugs_unknown_groups_and_skips_unusable_buckets(t *testing.T) {
	// Given
	body := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Argon","buckets":[
		{"id":"Gemini-Argon WTU-weekly","window":"weekly","remaining_fraction":0.5,"reset_time":"1970-01-01T00:00:00Z"},
		{"id":"gemini-argon-wtu-5h","window":"5h","remaining_fraction":0.25,"reset_time":"not a time"},
		{"id":"gemini-daily","window":"daily","remaining_fraction":0.1},
		{"id":"gemini-weekly","window":"weekly"}]}]}}}`
	provider, _, _ := newProvider(t, true, clirun.Result{Stdout: []byte(body)})

	// When
	data := fetch(t, provider)

	// Then
	ids := []string{}
	for _, bucket := range data.Buckets {
		ids = append(ids, bucket.ID)
	}
	if !slices.Equal(ids, []string{"session_gemini_argon_wtu", "weekly_gemini_argon_wtu"}) {
		t.Fatalf("ids = %v", ids)
	}
	if data.Buckets[0].Utilization != 75 || data.Buckets[0].ResetsAt != nil || data.Buckets[0].Label != "Argon 5-Hour" {
		t.Fatalf("session = %#v", data.Buckets[0])
	}
	if data.Buckets[1].Utilization != 50 || data.Buckets[1].ResetsAt != nil {
		t.Fatalf("untouched weekly window = %#v", data.Buckets[1])
	}
}

func Test_Fetch_bounds_reported_group_names(t *testing.T) {
	// Given
	name := `Argon\u0007` + strings.Repeat("x", 100)
	body := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"` + name + `","buckets":[
		{"id":"argon-weekly","window":"weekly","remaining_fraction":0.5}]}]}}}`
	provider, _, _ := newProvider(t, true, clirun.Result{Stdout: []byte(body)})

	// When
	data := fetch(t, provider)

	// Then
	want := "Argon" + strings.Repeat("x", 55) + " Weekly"
	if len(data.Buckets) != 1 || data.Buckets[0].Label != want {
		t.Fatalf("buckets = %#v, want label %q", data.Buckets, want)
	}
}

func Test_Fetch_authentication_required_is_signed_out(t *testing.T) {
	for name, result := range map[string]clirun.Result{
		"envelope":         {ExitCode: 1, Stdout: []byte(`{"status":"ERROR","error":"Authentication required for fixture@example.test"}`)},
		"stderr":           {ExitCode: 1, Stderr: []byte("error: authentication required")},
		"sign in envelope": {ExitCode: 1, Stdout: []byte(`{"status":"ERROR","error":"Please sign in"}`)},
		"sign in stderr":   {ExitCode: 1, Stderr: []byte("Please sign in")},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			provider, _, _ := newProvider(t, true, result)

			// When
			data := fetch(t, provider)

			// Then
			if data.Auth.State != "signed_out" || data.Auth.SignInCommand == nil || *data.Auth.SignInCommand != "agy" || errorText(data) != notSignedInMessage {
				t.Fatalf("auth = %#v error %q", data.Auth, errorText(data))
			}
		})
	}
}

func Test_Fetch_other_failures_use_fixed_messages(t *testing.T) {
	for name, tt := range map[string]struct {
		result clirun.Result
		err    error
		want   string
	}{
		"old CLI": {result: clirun.Result{ExitCode: 2, Stderr: []byte(`unexpected argument "usage"`)}, want: "Update the Antigravity CLI to 1.5.22 or newer to read its limits."},
		"status":  {result: clirun.Result{Stdout: []byte(`{"status":"ERROR","error":"quota detail for fixture@example.test"}`)}, want: failedMessage},
		"exit":    {result: clirun.Result{ExitCode: 3, Stderr: []byte("fixture@example.test")}, want: failedMessage},
		"timeout": {err: clirun.ErrTimeout, want: timeoutMessage},
		"garbage": {result: clirun.Result{Stdout: []byte("fixture@example.test")}, want: changedMessage},
		"command": {result: clirun.Result{Stdout: []byte(`{"status":"SUCCESS","command":{"name":"chat"}}`)}, want: changedMessage},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			provider, runner, _ := newProvider(t, true, tt.result)
			runner.err = tt.err

			// When
			data := fetch(t, provider)

			// Then
			if errorText(data) != tt.want || data.FetchFailure == nil || data.FetchFailure.Kind != usage.FailureOther || !data.FetchFailure.Responded || data.Auth.State != "signed_in" || len(runner.commands) != 1 {
				t.Fatalf("error %q failure %#v state %s", errorText(data), data.FetchFailure, data.Auth.State)
			}
		})
	}
}

func Test_Fetch_missing_binary_is_signed_out_without_a_sign_in_command_and_runs_nothing(t *testing.T) {
	// Given
	provider, runner, _ := newProvider(t, false, clirun.Result{Stdout: []byte(sampleUsage)})

	// When
	data := fetch(t, provider)

	// Then
	if len(runner.commands) != 0 || data.Auth.State != "signed_out" || errorText(data) != notFoundMessage {
		t.Fatalf("commands %d state %s error %q", len(runner.commands), data.Auth.State, errorText(data))
	}
	if data.Auth.SignInCommand != nil || data.ReauthCommand != nil {
		t.Fatalf("sign-in command = %v, reauth = %v, want none without agy", data.Auth.SignInCommand, data.ReauthCommand)
	}
}

func Test_PollPolicy_covers_a_full_run(t *testing.T) {
	policy := NewProvider(Options{}).PollPolicy()
	if policy.MinSpacing != 5*time.Minute || policy.MaxSpacing != 30*time.Minute || policy.IdleSpacing != 15*time.Minute || policy.FetchTimeout <= runTimeout {
		t.Fatalf("policy = %+v", policy)
	}
}

func Test_Fetch_marks_only_started_runs_as_responded(t *testing.T) {
	for name, tt := range map[string]struct {
		result    clirun.Result
		err       error
		noBinary  bool
		wantStart bool
		// called is a runner call whose process never started.
		called bool
	}{
		"missing binary":     {noBinary: true},
		"timeout":            {err: clirun.ErrTimeout, wantStart: true},
		"output too large":   {err: clirun.ErrOutputTooLarge, wantStart: true},
		"nonzero exit":       {result: clirun.Result{ExitCode: 2}, wantStart: true},
		"auth required":      {result: clirun.Result{ExitCode: 1, Stderr: []byte("authentication required")}, wantStart: true},
		"unparseable output": {result: clirun.Result{Stdout: []byte("?")}, wantStart: true},
		"start failure":      {err: fmt.Errorf("%w: exec format error", clirun.ErrStart), called: true},
		"wait failure":       {err: errors.New("clirun: wait: broken pipe"), wantStart: true},
		"no usable buckets":  {result: clirun.Result{Stdout: []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`)}, wantStart: true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			provider, runner, _ := newProvider(t, !tt.noBinary, tt.result)
			runner.err = tt.err

			// When
			data := fetch(t, provider)

			// Then
			if started := len(runner.commands) == 1; started != (tt.wantStart || tt.called) {
				t.Fatalf("started = %v, want %v", started, tt.wantStart)
			}
			if data.FetchFailure == nil || data.FetchFailure.Responded != tt.wantStart {
				t.Fatalf("failure = %#v, want Responded %v", data.FetchFailure, tt.wantStart)
			}
		})
	}
}
