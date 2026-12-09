package accounts

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const (
	signInOnce     = "Sign in once: headroom providers login antigravity"
	agyMissingNext = "agy isn't installed. To install Headroom's copy: headroom providers install antigravity"
	downloadAsk    = "Download it now? [y/N]"
)

func consentSentence(dir string) string {
	return "Headroom can download Google's official Antigravity CLI (agy), about 320 MB, from storage.googleapis.com and keep a private copy in " +
		dir + ". Nothing else on this computer is changed, and agy is not added to your PATH."
}

// missingAgy makes the fixture report no agy anywhere, with a copy folder.
func missingAgy(t *testing.T, o *Options) (*fakeTools, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tools", "antigravity", "linux_amd64")
	tools := &fakeTools{t: t, status: providercli.Status{Command: "agy", State: "missing", Installable: true, Platform: "linux_amd64", Dir: dir},
		locateErr: providercli.ErrNotFound}
	o.Tools = tools
	return tools, dir
}

func antigravityEnabled(t *testing.T, o Options, path string) bool {
	t.Helper()
	entries, err := accountconfig.Providers(t.Context(), accountconfig.Target{Path: path, Env: o.Env})
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range entries {
		if provider.ID == "antigravity" {
			return provider.Enabled
		}
	}
	t.Fatal("no antigravity entry")
	return false
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return lines[len(lines)-1]
}

func Test_Providers_enable_offers_agy_only_on_a_terminal_or_when_asked(t *testing.T) {
	for _, tc := range []struct {
		name, input   string
		flags         []string
		interactive   bool
		wantInstall   bool
		wantQuestion  bool
		wantConsent   bool
		wantFinalLine string
	}{
		{name: "no terminal", wantFinalLine: agyMissingNext},
		{name: "terminal yes", input: "y\n", interactive: true, wantInstall: true, wantQuestion: true, wantConsent: true, wantFinalLine: signInOnce},
		{name: "terminal no", input: "n\n", interactive: true, wantQuestion: true, wantConsent: true, wantFinalLine: agyMissingNext},
		{name: "terminal empty answer", input: "\n", interactive: true, wantQuestion: true, wantConsent: true, wantFinalLine: agyMissingNext},
		{name: "install flag without terminal", flags: []string{"--install-cli"}, wantInstall: true, wantConsent: true, wantFinalLine: signInOnce},
		{name: "no-install flag on terminal", flags: []string{"--no-install-cli"}, input: "y\n", interactive: true, wantFinalLine: agyMissingNext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, out, path := fixture(t)
			tools, dir := missingAgy(t, &o)
			o.Interactive = func() bool { return tc.interactive }
			o.Stdin = strings.NewReader(tc.input)
			configAtInstall := "unset"
			tools.install = func(context.Context, func(providertool.Event)) (providertool.Result, error) {
				configAtInstall = contents(t, path)
				return providertool.Result{Outcome: providertool.OutcomeInstalled, Version: "1.5.26", Dir: dir, Durable: true}, nil
			}
			o.Args = append([]string{"enable", "antigravity", "--config", path}, tc.flags...)

			if err := RunProviders(t.Context(), o); err != nil {
				t.Fatal(err)
			}

			text := out.String()
			if (tools.installs == 1) != tc.wantInstall || tools.installs > 1 {
				t.Fatalf("installs = %d, want install %v", tools.installs, tc.wantInstall)
			}
			if tc.wantInstall && (configAtInstall != "" || !strings.Contains(text, "Installed agy 1.5.26 in "+dir+".\n")) {
				t.Fatalf("install saw config %q; output:\n%s", configAtInstall, text)
			}
			if strings.Contains(text, downloadAsk) != tc.wantQuestion || strings.Contains(text, consentSentence(dir)) != tc.wantConsent {
				t.Fatalf("question/consent wrong:\n%s", text)
			}
			if !antigravityEnabled(t, o, path) || !strings.Contains(text, "Turned Antigravity on.") || lastLine(text) != tc.wantFinalLine {
				t.Fatalf("enable output:\n%s", text)
			}
		})
	}
}

func Test_Providers_enable_asks_nothing_when_agy_is_present_or_unavailable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status providercli.Status
		note   string
	}{
		{name: "present", status: providercli.Status{Command: "agy", State: "present", Installable: true}},
		{name: "managed", status: providercli.Status{Command: "agy", State: "managed", Version: "1.5.26", Installable: true}},
		{name: "not installable", status: providercli.Status{Command: "agy", State: "missing"},
			note: "Google doesn't publish agy for this computer, so Headroom can't install it.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, out, path := fixture(t)
			o.Tools = &fakeTools{t: t, status: tc.status, locateErr: providercli.ErrNotFound}
			o.Interactive = func() bool { return true }
			o.Stdin = strings.NewReader("y\n")
			o.Args = []string{"enable", "antigravity", "--install-cli", "--config", path}

			if err := RunProviders(t.Context(), o); err != nil {
				t.Fatal(err)
			}

			text := out.String()
			if strings.Contains(text, downloadAsk) || !strings.HasPrefix(text, tc.note+"Turned Antigravity on.") || !antigravityEnabled(t, o, path) {
				t.Fatalf("output:\n%s", text)
			}
		})
	}
}

func Test_Providers_enable_keeps_the_provider_on_when_the_install_fails(t *testing.T) {
	o, out, path := fixture(t)
	tools, _ := missingAgy(t, &o)
	tools.install = func(context.Context, func(providertool.Event)) (providertool.Result, error) {
		return providertool.Result{}, providertool.ErrChecksum
	}
	o.Args = []string{"enable", "antigravity", "--install-cli", "--config", path}

	err := RunProviders(t.Context(), o)

	want := "Antigravity is on, but agy was not installed: " + providertool.ErrChecksum.Error() + ". Try again with: headroom providers install antigravity"
	if err == nil || err.Error() != want || !antigravityEnabled(t, o, path) || strings.Contains(out.String(), signInOnce) {
		t.Fatalf("got %v; output:\n%s", err, out)
	}
}

func Test_Providers_enable_locked_by_environment_installs_nothing(t *testing.T) {
	o, _, path := fixture(t)
	missingAgy(t, &o)
	o.Env = append(o.Env, "USAGE_PROVIDER_ANTIGRAVITY_ENABLED=false")
	o.Args = []string{"enable", "antigravity", "--install-cli", "--config", path}

	err := RunProviders(t.Context(), o)

	if !errors.Is(err, accountconfig.ErrLockedByEnvironment) || contents(t, path) != "" {
		t.Fatalf("got %v; config %q", err, contents(t, path))
	}
}
