package antigravity

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const signedOutReply = `{"status":"ERROR","error":"Authentication required"}`

func Test_Fetch_runs_Headroom_copy_when_no_own_agy_exists(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	copy := fixture.writeCopy(t, "1.5.26")
	provider, runner := fixture.provider(clirun.Result{Stdout: []byte(sampleUsage)}, "")

	// When
	data := fetch(t, provider)

	// Then
	if data.Error != nil || len(runner.commands) != 2 {
		t.Fatalf("error %q, runs %d", errorText(data), len(runner.commands))
	}
	command := runner.commands[0]
	if command.Path != copy.Path || !slices.Equal(command.Args, []string{"usage", "--json"}) {
		t.Fatalf("ran %q %q, want the copy %q with usage --json", command.Path, command.Args, copy.Path)
	}
	creditsCmd := runner.commands[1]
	if creditsCmd.Path != copy.Path || !slices.Equal(creditsCmd.Args, []string{"-p", "/credits", "--output-format", "json"}) {
		t.Fatalf("ran credits %q %q, want the copy %q with -p /credits --output-format json", creditsCmd.Path, creditsCmd.Args, copy.Path)
	}
	if value, _ := envValue(command.Env, "AGY_CLI_DISABLE_AUTO_UPDATE"); value != "true" {
		t.Fatalf("AGY_CLI_DISABLE_AUTO_UPDATE = %q", value)
	}
}

func Test_Fetch_prefers_own_agy_over_Headroom_copy_and_keeps_its_sign_in(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	fixture.writeCopy(t, "1.5.26")
	fixture.installOwn(t)
	provider, runner := fixture.provider(clirun.Result{ExitCode: 1, Stdout: []byte(signedOutReply)}, "headroom providers login antigravity")

	// When
	data := fetch(t, provider)

	// Then
	if len(runner.commands) != 1 || runner.commands[0].Path != fixture.own {
		t.Fatalf("runs %+v, want the own agy %q", runner.commands, fixture.own)
	}
	if data.Auth.SignInCommand == nil || *data.Auth.SignInCommand != "agy" || errorText(data) != "Not signed in to Antigravity. Run agy to sign in." {
		t.Fatalf("auth %#v error %q", data.Auth, errorText(data))
	}
}

func Test_Fetch_signed_out_copy_reports_the_copy_sign_in_command(t *testing.T) {
	for name, tt := range map[string]struct {
		copySignIn string
		want       func(copy providercli.Found) string
	}{
		"managed install": {
			copySignIn: "headroom providers login antigravity",
			want:       func(providercli.Found) string { return "headroom providers login antigravity" },
		},
		"unmanaged": {
			want: func(copy providercli.Found) string { return providercli.SignInCommand("linux", copy.Path) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			fixture := newAGYFixture(t)
			copy := fixture.writeCopy(t, "1.5.26")
			provider, _ := fixture.provider(clirun.Result{ExitCode: 1, Stdout: []byte(signedOutReply)}, tt.copySignIn)
			want := tt.want(copy)

			// When
			data := fetch(t, provider)

			// Then
			if data.Auth.State != "signed_out" || data.Auth.SignInCommand == nil || *data.Auth.SignInCommand != want {
				t.Fatalf("auth = %#v, want command %q", data.Auth, want)
			}
			if data.ReauthCommand == nil || *data.ReauthCommand != want {
				t.Fatalf("reauth = %v, want %q", data.ReauthCommand, want)
			}
			if errorText(data) != "Not signed in to Antigravity. Run: "+want {
				t.Fatalf("error = %q", errorText(data))
			}
		})
	}
}

func Test_Fetch_old_copy_names_the_install_command(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	fixture.writeCopy(t, "1.5.20")
	provider, _ := fixture.provider(clirun.Result{ExitCode: 2, Stderr: []byte(`unexpected argument "usage"`)}, "")

	// When
	data := fetch(t, provider)

	// Then
	if errorText(data) != "Headroom's copy of agy is too old. Run: headroom providers install antigravity" {
		t.Fatalf("error = %q", errorText(data))
	}
}

func Test_Fetch_copy_epoch_survives_an_update_and_differs_from_own_agy(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	fixture.writeCopy(t, "1.5.25")
	provider, _ := fixture.provider(clirun.Result{Stdout: []byte(sampleUsage)}, "")
	before := fetch(t, provider).CredentialEpoch
	fixture.writeCopy(t, "1.5.26")
	after := fetch(t, provider).CredentialEpoch
	fixture.installOwn(t)

	// When
	own := fetch(t, provider).CredentialEpoch

	// Then
	if before == nil || after == nil || own == nil || *before != *after {
		t.Fatalf("copy epochs %v and %v differ across an update", before, after)
	}
	if *own == *after {
		t.Fatal("own agy shares the copy's epoch")
	}
}

func Test_Fetch_removed_copy_is_missing_and_runs_nothing(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	copy := fixture.writeCopy(t, "1.5.26")
	provider, runner := fixture.provider(clirun.Result{Stdout: []byte(sampleUsage)}, "headroom providers login antigravity")
	fetch(t, provider)
	beforeRemove := len(runner.commands)
	if err := os.Remove(filepath.Join(copy.Dir, providercli.PointerFile)); err != nil {
		t.Fatal(err)
	}

	// When
	data := fetch(t, provider)

	// Then
	if len(runner.commands) != beforeRemove || errorText(data) != notFoundMessage || data.Auth.SignInCommand != nil || data.ReauthCommand != nil {
		t.Fatalf("runs %d (was %d) error %q sign-in %v", len(runner.commands), beforeRemove, errorText(data), data.Auth.SignInCommand)
	}
}

func Test_Fetch_ignores_copy_under_a_world_writable_parent(t *testing.T) {
	// Given
	fixture := newAGYFixture(t)
	fixture.writeCopy(t, "1.5.26")
	if err := os.Chmod(filepath.Join(fixture.home, ".local"), 0o777); err != nil {
		t.Fatal(err)
	}
	provider, runner := fixture.provider(clirun.Result{Stdout: []byte(sampleUsage)}, "")

	// When
	data := fetch(t, provider)

	// Then
	if len(runner.commands) != 0 || errorText(data) != notFoundMessage {
		t.Fatalf("runs %d error %q", len(runner.commands), errorText(data))
	}
}

func Test_CLIStatus_reports_missing_managed_and_present(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic copies use Unix modes")
	}
	// Given
	fixture := newAGYFixture(t)
	provider, _ := fixture.provider(clirun.Result{}, "")
	dir, err := fixture.copySearch.Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := providercli.Status{Command: "agy", Platform: "linux_amd64", Dir: dir, Installable: true}
	missing, managed, present := base, base, base
	missing.State = "missing"
	managed.State, managed.Version = "managed", "1.5.26"
	present.State = "present"

	// When
	states := []providercli.Status{provider.CLIStatus()}
	fixture.writeCopy(t, "1.5.26")
	states = append(states, provider.CLIStatus())
	fixture.installOwn(t)
	states = append(states, provider.CLIStatus())

	// Then
	if want := []providercli.Status{missing, managed, present}; !slices.Equal(states, want) {
		t.Fatalf("statuses = %+v, want %+v", states, want)
	}
}
