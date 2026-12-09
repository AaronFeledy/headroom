package app

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// fakeCLIReporter answers with status; with release set it first blocks
// until release closes, signalling entered when it starts.
type fakeCLIReporter struct {
	status  providercli.Status
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (r *fakeCLIReporter) CLIStatus() providercli.Status {
	r.calls.Add(1)
	if r.entered != nil {
		r.entered <- struct{}{}
	}
	if r.release != nil {
		<-r.release
	}
	return r.status
}

func blockedReporter(t *testing.T) *fakeCLIReporter {
	t.Helper()
	reporter := &fakeCLIReporter{status: missingAGY, entered: make(chan struct{}, 4), release: make(chan struct{})}
	t.Cleanup(func() { close(reporter.release) })
	return reporter
}

var missingAGY = providercli.Status{Command: "agy", State: "missing", Platform: "linux_amd64", Dir: "/synthetic/tools/antigravity/linux_amd64", Installable: true}

func providerByID(t *testing.T, providers []api.Provider, id string) api.Provider {
	t.Helper()
	for _, provider := range providers {
		if provider.ID == id {
			return provider
		}
	}
	t.Fatalf("no %s entry in %+v", id, providers)
	return api.Provider{}
}

func cliJSON(t *testing.T, cli *api.ProviderCLI) string {
	t.Helper()
	data, err := json.Marshal(cli)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func Test_managedCopySignIn_reads_only_the_given_environment(t *testing.T) {
	t.Setenv("HEADROOM_INSTALL_ROOT", "/must-not-read-process-environment")
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{nil, ""},
		{[]string{"HEADROOM_INSTALL_ROOT="}, ""},
		{[]string{"HEADROOM_INSTALL_ROOT=/managed/install"}, "headroom providers login antigravity"},
	} {
		if got := managedCopySignIn(tc.env, "antigravity"); got != tc.want {
			t.Errorf("managedCopySignIn(%q) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

func Test_buildPoller_records_only_providers_that_report_a_CLI(t *testing.T) {
	// Given
	cfg := config.Defaults()

	// When
	built, err := buildPoller(cfg, discardLogger(), nil)

	// Then
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for id := range built.cli {
		ids = append(ids, id)
	}
	if !slices.Equal(ids, []string{"antigravity"}) {
		t.Fatalf("CLI reporters = %v, want only antigravity, registered while off", ids)
	}
}

func Test_ProviderControl_reports_CLI_in_directory_and_toggle_reply(t *testing.T) {
	const missing = `{"command":"agy","state":"missing","version":null,"installable":true,"platform":"linux_amd64","install_dir":"/synthetic/tools/antigravity/linux_amd64","install_command":`
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"unmanaged": {want: missing + `null}`},
		"managed":   {env: []string{"HEADROOM_INSTALL_ROOT=/managed/install"}, want: missing + `"headroom providers install antigravity"}`},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			control, _ := newControlFixture(t, providersOff, tc.env...)
			control.cli = newCLILookups(map[string]cliReporter{"antigravity": &fakeCLIReporter{status: missingAGY}})

			// When
			providers := control.Providers(t.Context())
			change, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "antigravity", Enabled: true})

			// Then
			if got := cliJSON(t, providerByID(t, providers, "antigravity").CLI); got != tc.want {
				t.Fatalf("directory cli = %s, want %s", got, tc.want)
			}
			for _, provider := range providers {
				if provider.ID != "antigravity" && provider.CLI != nil {
					t.Fatalf("%s without a reporter has cli %+v", provider.ID, provider.CLI)
				}
			}
			if err != nil || cliJSON(t, change.Provider.CLI) != tc.want {
				t.Fatalf("toggle reply = %+v, %v", change, err)
			}
		})
	}
}

func Test_ProviderControl_slow_CLI_lookup_is_null_and_the_toggle_still_commits(t *testing.T) {
	// Given
	control, _ := newControlFixture(t, providersOff)
	reporter := blockedReporter(t)
	control.cli = newCLILookups(map[string]cliReporter{"antigravity": reporter})
	// The same budget covers the real config lock and write, which take far
	// longer than a few milliseconds on slow, elevated Windows runners.
	control.timeout = time.Second

	// When
	providers := control.Providers(t.Context())
	change, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "antigravity", Enabled: true})

	// Then
	if entry := providerByID(t, providers, "antigravity"); entry.CLI != nil || len(providers) != 8 || providerByID(t, providers, "codex").Name != "Codex" {
		t.Fatalf("directory = %+v", providers)
	}
	if err != nil || !change.Changed || !change.Provider.Enabled || change.Provider.CLI != nil || !control.poller.Enabled("Antigravity") {
		t.Fatalf("toggle = %+v, %v, runtime %v", change, err, control.poller.Enabled("Antigravity"))
	}
	if calls := reporter.calls.Load(); calls != 1 {
		t.Fatalf("lookups started = %d while the first was still running, want 1", calls)
	}
}

func Test_ProviderControl_CLI_lookup_does_not_hold_the_provider_mutex(t *testing.T) {
	// Given
	control, _ := newControlFixture(t, providersOff)
	reporter := blockedReporter(t)
	control.cli = newCLILookups(map[string]cliReporter{"antigravity": reporter})
	first := make(chan api.ProviderChange, 1)
	go func() {
		change, _ := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "antigravity", Enabled: true})
		first <- change
	}()
	select {
	case <-reporter.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first toggle never reached its CLI lookup")
	}

	// When
	second, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "codex", Enabled: true})

	// Then
	if err != nil || !second.Changed || !control.poller.Enabled("Codex") {
		t.Fatalf("second toggle while a lookup ran = %+v, %v", second, err)
	}
	select {
	case change := <-first:
		t.Fatalf("first toggle returned before its lookup finished: %+v", change)
	default:
	}
}
