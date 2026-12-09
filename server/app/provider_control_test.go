package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const providersOff = `providers:
  claude:
    enabled: false
  codex:
    enabled: false
  cursor:
    enabled: false
  grok:
    enabled: false
  opencodego:
    enabled: false
  musecode:
    enabled: false
  antigravity:
    enabled: false
  muse:
    enabled: false
    browser_credentials: false
`

type controlProvider struct{ name string }

func (p controlProvider) Name() string { return p.name }
func (p controlProvider) Fetch(context.Context) (usage.UsageData, error) {
	return usage.UsageData{ProviderName: p.name, Auth: usage.NewAuth(p.name, "signed_in", nil)}, nil
}

func newControlFixture(t *testing.T, content string, overrides ...string) (*providerControl, config.Config) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	env := append([]string{"HOME=" + root, "APPDATA=" + root, "XDG_CONFIG_HOME=" + root}, overrides...)
	writeControlBytes(t, path, content)
	target := accountconfig.Target{Path: path, Args: []string{"--config", path}, Env: env, ExactPath: true}
	cfg, err := config.Load(t.Context(), config.LoadOptions{Args: target.Args, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	p := poller.New(poller.Options{})
	for _, entry := range providercatalog.All() {
		if entry.ID != "grok" {
			if err := p.Register(controlProvider{entry.Name}, cfg.Providers[entry.ID].Enabled); err != nil {
				t.Fatal(err)
			}
		}
	}
	automation := resetauto.New(resetauto.Options{Dir: cfg.ResetAutomationDir, Lifetime: t.Context()})
	control := newProviderControl(cfg, builtPoller{poller: p}, target, api.Options{Automation: automation})
	return control, cfg
}

func requestMuse(t *testing.T) api.ProviderRequest {
	t.Helper()
	entry, _ := providercatalog.Lookup("muse")
	return api.ProviderRequest{ID: "muse", Enabled: true, TermsID: entry.Terms.ID}
}

func Test_ProviderControl_enable_requires_current_terms_and_writes_used_config(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	request := requestMuse(t)
	for _, terms := range []string{"", "old-notice"} {
		var refusal *accountconfig.TermsRequiredError
		if _, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "muse", Enabled: true, TermsID: terms}); !errors.As(err, &refusal) {
			t.Fatalf("enable without current terms = %v", err)
		}
		assertControlUnchanged(t, control, "Muse", false, providersOff)
	}
	result, err := control.SetEnabled(t.Context(), request)
	if err != nil || !result.Changed || !result.Provider.Enabled || result.ConfigSaved != "confirmed" {
		t.Fatalf("enable = %+v, %v", result, err)
	}
	data, err := config.Load(t.Context(), config.LoadOptions{Args: control.target.Args, Env: control.target.Env})
	if err != nil || !data.Providers["muse"].Enabled || !control.poller.Enabled("Muse") || data.Providers["muse"].BrowserCredentials {
		t.Fatalf("config/runtime enable was not applied: %v", err)
	}
	if entries := control.poller.PollAll(t.Context()); len(entries) != 1 || entries[0].Data.ProviderName != "Muse" {
		t.Fatalf("enabled readings = %+v", entries)
	}
}

func Test_ProviderControl_runtime_only_terms_and_fingerprint_are_not_waived(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	on := strings.Replace(providersOff, "muse:\n    enabled: false", "muse:\n    enabled: true", 1)
	writeControlBytes(t, control.target.Path, on)
	request := requestMuse(t)
	var terms *accountconfig.TermsRequiredError
	if _, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "muse", Enabled: true}); !errors.As(err, &terms) {
		t.Fatalf("runtime-only enable without terms = %v", err)
	}
	assertControlUnchanged(t, control, "Muse", false, on)

	drift := strings.Replace(on, "browser_credentials: false", "browser_credentials: true", 1)
	writeControlBytes(t, control.target.Path, drift)
	if _, err := control.SetEnabled(t.Context(), request); !errors.Is(err, accountconfig.ErrRestartRequired) {
		t.Fatalf("enable after construction config change = %v", err)
	}
	assertControlUnchanged(t, control, "Muse", false, drift)

	writeControlBytes(t, control.target.Path, on)
	change, err := control.SetEnabled(t.Context(), request)
	if err != nil || !change.Changed || change.ConfigSaved != "unchanged" {
		t.Fatalf("runtime-only enable = %+v, %v", change, err)
	}
	assertControlUnchanged(t, control, "Muse", true, on)
}

func Test_ProviderControl_runtime_only_enable_rechecks_under_the_file_lock(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	on := strings.Replace(providersOff, "muse:\n    enabled: false", "muse:\n    enabled: true", 1)
	writeControlBytes(t, control.target.Path, on)
	lock := holdControlConfig(t, control, t.Context())
	editStarted := make(chan struct{})
	control.edit = func(ctx context.Context, target accountconfig.Target, request accountconfig.ProviderRequest) (accountconfig.ProviderEdit, error) {
		close(editStarted)
		return accountconfig.SetProviderEnabled(ctx, target, request)
	}
	request := requestMuse(t)
	finished := make(chan error, 1)
	go func() {
		_, err := control.SetEnabled(t.Context(), request)
		finished <- err
	}()
	awaitControl(t, editStarted)
	drift := strings.Replace(on, "browser_credentials: false", "browser_credentials: true", 1)
	writeControlBytes(t, control.target.Path, drift)
	closeControlLock(t, lock)
	if err := awaitControl(t, finished); !errors.Is(err, accountconfig.ErrRestartRequired) {
		t.Fatalf("enable after competing config edit = %v", err)
	}
	assertControlUnchanged(t, control, "Muse", false, drift)
}

func Test_ProviderControl_environment_lock_is_reported_and_refuses_edits(t *testing.T) {
	control, _ := newControlFixture(t, providersOff, "USAGE_PROVIDER_MUSE_ENABLED=false")
	if _, err := control.SetEnabled(t.Context(), requestMuse(t)); !errors.Is(err, accountconfig.ErrLockedByEnvironment) {
		t.Fatalf("env-locked enable = %v", err)
	}
	providers := control.Providers(t.Context())
	if len(providers) != 8 || providers[7].ID != "muse" || providers[7].LockedBy == nil || *providers[7].LockedBy != "environment" {
		t.Fatalf("directory did not advertise the environment lock: %+v", providers)
	}
	assertControlUnchanged(t, control, "Muse", false, providersOff)
}

func Test_ProviderControl_remembers_only_an_unwritable_config_until_a_write_succeeds(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	// A directory in place of the lock is unwritable even for a privileged user.
	lockPath := control.target.Path + ".lock"
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := control.SetEnabled(t.Context(), requestMuse(t)); !errors.Is(err, accountconfig.ErrConfigUnwritable) {
		t.Fatalf("enable with unwritable lock = %v", err)
	}
	assertControlUnchanged(t, control, "Muse", false, providersOff)
	provider := control.Providers(t.Context())[7]
	if provider.LockedBy == nil || *provider.LockedBy != "config_unwritable" {
		t.Fatalf("failure not remembered: %+v", provider)
	}
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	change, err := control.SetEnabled(t.Context(), requestMuse(t))
	if err != nil || change.Provider.LockedBy != nil || !change.Changed {
		t.Fatalf("retry = %+v, %v", change, err)
	}
}

func Test_ProviderControl_unconfirmed_durability_keeps_the_runtime_flip(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	control.edit = func(ctx context.Context, target accountconfig.Target, request accountconfig.ProviderRequest) (accountconfig.ProviderEdit, error) {
		result, err := accountconfig.SetProviderEnabled(ctx, target, request)
		result.Durable = false
		return result, err
	}
	result, err := control.SetEnabled(t.Context(), requestMuse(t))
	if err != nil || result.ConfigSaved != "unconfirmed" || !control.poller.Enabled("Muse") {
		t.Fatalf("visible write = %+v, %v, runtime=%v", result, err, control.poller.Enabled("Muse"))
	}
}

func Test_ProviderControl_Grok_build_failure_writes_nothing_and_success_registers_once(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	builds := 0
	control.buildGrok = func(ctx context.Context, _ config.ProviderConfig) (usage.Provider, error) {
		builds++
		if builds == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return controlProvider{"Grok"}, nil
	}
	control.timeout = 30 * time.Millisecond
	_, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "grok", Enabled: true})
	if !errors.Is(err, api.ErrProviderUnavailable) {
		t.Fatalf("Grok construction timeout = %v", err)
	}
	assertControlUnchanged(t, control, "Grok", false, providersOff)
	control.timeout = time.Second
	for _, enabled := range []bool{true, false, true} {
		change, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "grok", Enabled: enabled})
		if err != nil || !change.Changed || control.poller.Enabled("Grok") != enabled {
			t.Fatalf("Grok enable=%v -> %+v, %v", enabled, change, err)
		}
	}
	if builds != 2 {
		t.Fatalf("Grok was constructed %d times across failure, first enable and two flips", builds)
	}
}

func writeControlBytes(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertControlUnchanged(t *testing.T, control *providerControl, name string, enabled bool, contents string) {
	t.Helper()
	data, err := os.ReadFile(control.target.Path)
	if err != nil || string(data) != contents || control.poller.Enabled(name) != enabled {
		t.Fatalf("config or runtime changed unexpectedly for %s: contents match=%v, enabled=%v, read error=%v",
			name, string(data) == contents, control.poller.Enabled(name), err)
	}
}

func closeControlLock(t *testing.T, lock io.Closer) {
	t.Helper()
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}

func awaitControl[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("provider control operation did not complete")
		var zero T
		return zero
	}
}
