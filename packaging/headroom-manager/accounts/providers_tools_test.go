package accounts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func Test_Providers_install_prints_the_outcome_then_the_sign_in_step(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  providertool.Result
		summary string
		own     bool
	}{
		{name: "installed", result: providertool.Result{Outcome: "installed", Version: "1.5.26", Durable: true},
			summary: "Installed agy 1.5.26 in %s."},
		{name: "repaired", result: providertool.Result{Outcome: "installed", Version: "1.5.26", Previous: "1.5.26", Durable: true},
			summary: "Installed agy 1.5.26 in %s."},
		{name: "updated", result: providertool.Result{Outcome: "updated", Version: "1.5.26", Previous: "1.5.22", Durable: true},
			summary: "Updated Headroom's copy of agy from 1.5.22 to 1.5.26."},
		{name: "current", result: providertool.Result{Outcome: "current", Version: "1.5.26", Durable: true},
			summary: "Headroom's copy of agy is already the latest release (1.5.26)."},
		{name: "own agy wins", result: providertool.Result{Outcome: "installed", Version: "1.5.26", Durable: true},
			summary: "Installed agy 1.5.26 in %s.", own: true},
		{name: "not durable", result: providertool.Result{Outcome: "updated", Version: "1.5.26", Previous: "1.5.22"},
			summary: "Updated Headroom's copy of agy from 1.5.22 to 1.5.26."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, out, _ := fixture(t)
			stderr := &bytes.Buffer{}
			o.Stderr = stderr
			tools, dir := missingAgy(t, &o)
			tc.result.Dir = dir
			tools.install = func(context.Context, func(providertool.Event)) (providertool.Result, error) {
				if tc.own {
					tools.found, tools.locateErr = providercli.Found{Path: "/synthetic/bin/agy", Origin: "user"}, nil
				}
				return tc.result, nil
			}
			o.Args = []string{"install", "antigravity", "--yes"}

			if err := RunProviders(t.Context(), o); err != nil {
				t.Fatal(err)
			}

			want := []string{consentSentence(dir), strings.ReplaceAll(tc.summary, "%s", dir), signInOnce}
			if tc.own {
				want = append(want, "Headroom uses your own agy at /synthetic/bin/agy first.")
			}
			if got := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("stdout:\n%s\nwant:\n%s", out, strings.Join(want, "\n"))
			}
			wantErr := ""
			if !tc.result.Durable {
				wantErr = "Warning: installed agy, but could not confirm it is safely on disk.\n"
			}
			if stderr.String() != wantErr {
				t.Fatalf("stderr = %q, want %q", stderr, wantErr)
			}
		})
	}
}

func Test_Providers_install_without_yes_needs_a_terminal(t *testing.T) {
	o, out, _ := fixture(t)
	_, dir := missingAgy(t, &o)
	o.Args = []string{"install", "antigravity"}

	err := RunProviders(t.Context(), o)

	if err == nil || err.Error() != "Re-run with --yes to download it." || out.String() != consentSentence(dir)+"\n" {
		t.Fatalf("got %v; output %q", err, out)
	}
}

func Test_Providers_install_asks_on_a_terminal(t *testing.T) {
	for _, answer := range []string{"y\n", "n\n"} {
		o, out, _ := fixture(t)
		tools, dir := missingAgy(t, &o)
		tools.install = func(context.Context, func(providertool.Event)) (providertool.Result, error) {
			return providertool.Result{Outcome: "installed", Version: "1.5.26", Dir: dir, Durable: true}, nil
		}
		o.Interactive = func() bool { return true }
		o.Stdin = strings.NewReader(answer)
		o.Args = []string{"install", "antigravity"}

		if err := RunProviders(t.Context(), o); err != nil {
			t.Fatal(err)
		}

		yes := answer == "y\n"
		if (tools.installs == 1) != yes || !strings.HasPrefix(out.String(), consentSentence(dir)+"\n"+downloadAsk) ||
			strings.Contains(out.String(), signInOnce) != yes {
			t.Fatalf("answer %q: installs=%d output:\n%s", answer, tools.installs, out)
		}
	}
}

func Test_Providers_install_shows_progress_on_a_terminal(t *testing.T) {
	o, out, _ := fixture(t)
	tools, dir := missingAgy(t, &o)
	tools.install = func(_ context.Context, progress func(providertool.Event)) (providertool.Result, error) {
		progress(providertool.Event{Phase: "checking", Total: -1})
		progress(providertool.Event{Phase: "downloading", Version: "1.5.26", Done: 50 << 20, Total: 127 << 20})
		return providertool.Result{Outcome: "installed", Version: "1.5.26", Dir: dir, Durable: true}, nil
	}
	o.Interactive = func() bool { return true }
	o.Args = []string{"install", "antigravity", "--yes"}

	if err := RunProviders(t.Context(), o); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "\rDownloading agy 1.5.26... 50 of 127 MB\nInstalled agy 1.5.26 in "+dir+".\n") {
		t.Fatalf("output %q", out)
	}
}

func Test_Providers_install_refuses_another_folder(t *testing.T) {
	o, out, _ := fixture(t)
	_, dir := missingAgy(t, &o)
	o.Args = []string{"install", "antigravity", "--yes", "--expect-dir", dir + "-elsewhere"}

	err := RunProviders(t.Context(), o)

	if err == nil || out.Len() != 0 {
		t.Fatalf("got %v; output %q", err, out)
	}
}

func Test_Providers_uninstall_reports_what_it_removed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		removed bool
		err     error
		stdout  string
		wantErr string
	}{
		{name: "removed", removed: true, stdout: "Removed Headroom's copy of agy from %s.\n"},
		{name: "nothing", stdout: "Headroom has no copy of agy.\n"},
		{name: "busy", err: providertool.ErrBusy, wantErr: "An agy installation is running. Try again when it finishes."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, out, _ := fixture(t)
			tools, dir := missingAgy(t, &o)
			tools.remove = func(context.Context) (bool, error) { return tc.removed, tc.err }
			o.Args = []string{"uninstall", "antigravity"}

			err := RunProviders(t.Context(), o)

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotErr != tc.wantErr || out.String() != strings.ReplaceAll(tc.stdout, "%s", dir) {
				t.Fatalf("got %v; output %q", err, out)
			}
		})
	}
}

func Test_Providers_tool_commands_refuse_a_provider_without_a_CLI(t *testing.T) {
	for _, args := range [][]string{{"install", "claude", "--yes"}, {"uninstall", "claude"}, {"login", "claude"}} {
		o, out, _ := fixture(t)
		o.Args = args
		if err := RunProviders(t.Context(), o); err == nil || err.Error() != "Headroom doesn't manage a CLI for Claude." || out.Len() != 0 {
			t.Fatalf("%v: got %v; output %q", args, err, out)
		}
	}
}

func Test_Providers_tool_commands_ignore_an_unverifiable_receipt(t *testing.T) {
	receipt := &fakeService{err: errors.New("synthetic receipt damage")}
	o, _, _ := fixture(t)
	o.Service, o.Args = receipt, []string{"list"}
	if err := RunProviders(t.Context(), o); err == nil || !strings.Contains(err.Error(), "cannot verify the managed server") {
		t.Fatalf("control: list with a damaged receipt gave %v", err)
	}
	for _, args := range [][]string{{"install", "antigravity", "--yes"}, {"uninstall", "antigravity"}, {"login", "antigravity"}} {
		o, _, _ := fixture(t)
		tools, dir := missingAgy(t, &o)
		tools.found, tools.locateErr = providercli.Found{Path: "/synthetic/copy/agy", Origin: "managed"}, nil
		tools.install = func(context.Context, func(providertool.Event)) (providertool.Result, error) {
			return providertool.Result{Outcome: "installed", Version: "1.5.26", Dir: dir, Durable: true}, nil
		}
		tools.remove = func(context.Context) (bool, error) { return true, nil }
		o.ToolLogin = func(context.Context, string, io.Reader, io.Writer, io.Writer, []string) error { return nil }
		o.Service, o.Args = receipt, args
		if err := RunProviders(t.Context(), o); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}
