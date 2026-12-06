package accounts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
)

func Test_Providers_parse_flags_before_and_after_operands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want providerCommand
	}{
		{[]string{"--config", "explicit", "list"}, providerCommand{action: "list", config: "explicit"}},
		{[]string{"enable", "--accept-terms", "muse", "--config", "explicit"}, providerCommand{action: "enable", id: "muse", config: "explicit", acceptTerms: true}},
		{[]string{"disable", "claude", "--config", "explicit"}, providerCommand{action: "disable", id: "claude", config: "explicit"}},
		{args: []string{"list", "--json"}},
		{args: []string{"list", "muse"}},
		{args: []string{"list", "--accept-terms=false"}},
		{args: []string{"disable", "muse", "--accept-terms"}},
		{args: []string{"enable"}},
		{args: []string{"set", "claude"}},
	} {
		got, err := parseProviders(tc.args)
		if tc.want.action == "" {
			if err == nil {
				t.Errorf("%v unexpectedly accepted: %+v", tc.args, got)
			}
		} else if err != nil || got != tc.want {
			t.Errorf("%v gave %+v, %v; want %+v", tc.args, got, err, tc.want)
		}
	}
}

func Test_Providers_list_uses_managed_file_and_effective_environment(t *testing.T) {
	o, out, path := fixture(t)
	o.Args = []string{"list"}
	const original = "providers: {codex: {enabled: true}}\n"
	write(t, path, original)
	service := &fakeService{record: contract.ManagedServiceRecord{Ready: true, ConfigPath: path,
		Environment: []string{"USAGE_PROVIDER_CODEX_ENABLED=false", "USAGE_PROVIDER_GROK_ENABLED=true"}}}
	o.Service = service
	if err := RunProviders(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 10 || lines[0] != "Config: "+path ||
		strings.Join(strings.Fields(lines[3]), " ") != "codex ChatGPT off set by USAGE_PROVIDER_CODEX_ENABLED" ||
		strings.Join(strings.Fields(lines[5]), " ") != "grok Grok on set by USAGE_PROVIDER_GROK_ENABLED" ||
		!strings.Contains(lines[9], "opt-in; needs --accept-terms") {
		t.Fatalf("list output:\n%s", out)
	}
	for _, provider := range []struct{ id, label, variable string }{
		{"grok", "Grok", "USAGE_PROVIDER_GROK_ENABLED"},
		{"codex", "ChatGPT", "USAGE_PROVIDER_CODEX_ENABLED"},
	} {
		for _, action := range []string{"enable", "disable"} {
			t.Run(action+"/"+provider.id, func(t *testing.T) {
				o.Args = []string{action, provider.id}
				err := RunProviders(t.Context(), o)
				want := fmt.Sprintf("%s is set by %s on the server; change it there.", provider.label, provider.variable)
				if !errors.Is(err, accountconfig.ErrLockedByEnvironment) || err.Error() != want {
					t.Fatalf("got %v; want %q", err, want)
				}
			})
		}
	}
	if service.restarts != 0 || contents(t, path) != original {
		t.Fatalf("locked command edited config or restarted: restarts=%d", service.restarts)
	}
}

func Test_Providers_enable_requires_terms_before_edit_or_restart(t *testing.T) {
	for _, id := range []string{"antigravity", "muse"} {
		t.Run(id, func(t *testing.T) {
			o, out, path := fixture(t)
			d := &fakeDesktop{result: DesktopRestarted}
			o.Desktop = d
			o.Args = []string{"enable", id, "--config", path}
			entries, err := accountconfig.Providers(t.Context(), accountconfig.Target{Path: path, Env: o.Env})
			if err != nil {
				t.Fatal(err)
			}
			err = RunProviders(t.Context(), o)
			if err == nil || err.Error() != "Re-run with --accept-terms to turn it on." || d.calls != 0 {
				t.Fatalf("without acceptance: %v, calls=%d", err, d.calls)
			}
			for _, p := range entries {
				if p.ID != id {
					continue
				}
				if !strings.Contains(out.String(), p.Terms.Text) {
					t.Fatal("missing terms text")
				}
				for _, link := range p.Terms.Links {
					if !strings.Contains(out.String(), link.URL) {
						t.Errorf("missing terms link %q", link.URL)
					}
				}
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("notice refusal created config: %v", err)
			}
			o.Args = append([]string{"--accept-terms"}, o.Args...)
			if err := RunProviders(t.Context(), o); err != nil || d.calls != 1 || !strings.Contains(contents(t, path), "enabled: true") {
				t.Fatalf("accepted enable: %v, calls=%d", err, d.calls)
			}
		})
	}
}

func Test_Providers_disable_always_prints_the_running_server_warning_once(t *testing.T) {
	for id, label := range map[string]string{"claude": "Claude", "codex": "ChatGPT"} {
		for _, mode := range []struct {
			name, notice string
			desktop      DesktopRestart
			service      bool
		}{
			{name: "service", notice: "Restarted headroom.service.", service: true},
			{name: "foreground", notice: "Stop the running headroom serve", service: true},
			{name: "other service config", notice: "so it was not restarted", service: true},
			{name: "desktop", notice: "Restarted the Headroom desktop's local server.", desktop: DesktopRestarted},
			{name: "busy", notice: "Restart the server that reads this config file", desktop: DesktopBusy},
			{name: "desktop other file", notice: "reads another config file", desktop: DesktopOtherConfig},
			{name: "unavailable", notice: "To load the change, quit and reopen Headroom", desktop: DesktopUnavailable},
			{name: "not owner", notice: "To load the change, quit and reopen Headroom", desktop: DesktopNotOwner},
			{name: "no desktop", notice: "To load the change, quit and reopen Headroom"},
			{name: "noop", notice: "Already off.", desktop: DesktopRestarted},
		} {
			t.Run(id+"/"+mode.name, func(t *testing.T) {
				o, out, path := fixture(t)
				o.Args = []string{"disable", id, "--config", path}
				d := &fakeDesktop{result: mode.desktop}
				if mode.desktop != 0 {
					o.Desktop = d
				}
				s := &fakeService{record: contract.ManagedServiceRecord{Ready: true, ConfigPath: path}}
				if mode.service {
					o.Service = s
					switch mode.name {
					case "service":
						s.record.Supervisor = "systemd-user"
						o.Args = []string{"disable", id}
					case "other service config":
						s.record.ConfigPath += ".other"
					}
				}
				if mode.name == "noop" {
					write(t, path, fmt.Sprintf("providers: {%s: {enabled: false}}\n", id))
				}
				if err := RunProviders(t.Context(), o); err != nil {
					t.Fatal(err)
				}
				warn := fmt.Sprintf("If an automatic reset is armed for %s on a running server, cancel it there first.", label)
				text := strings.TrimSpace(out.String())
				if !strings.Contains(text, mode.notice) || strings.Count(text, warn) != 1 || !strings.HasSuffix(text, warn) {
					t.Fatalf("outcome and final warning:\n%s", text)
				}
				if mode.desktop == DesktopBusy &&
					(!strings.Contains(text, "Quit and reopen Headroom once it is no longer busy, but only if the desktop app owns that server") ||
						strings.Contains(text, "run this command again") || !strings.Contains(contents(t, path), "enabled: false")) {
					t.Fatalf("busy desktop should guide the user to apply the saved change:\n%s", text)
				}
				wantDesktop, wantService := 0, 0
				if mode.desktop != 0 && mode.name != "noop" {
					wantDesktop = 1
				}
				if mode.name == "service" {
					wantService = 1
				}
				if d.calls != wantDesktop || s.restarts != wantService || s.rollbacks != 0 {
					t.Fatalf("desktop calls=%d service restarts=%d rollbacks=%d", d.calls, s.restarts, s.rollbacks)
				}
			})
		}
	}
}

func Test_Providers_disable_refuses_armed_and_unreadable_state(t *testing.T) {
	now := time.Now().UTC()
	armed := fmt.Sprintf(`{"version":1,"providers":{"claude":{"armed_at":%q,"window_ends_at":%q,"kinds":["weekly"],"account_fingerprint":%q}}}`,
		now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), strings.Repeat("a", 64))
	for _, tc := range []struct{ name, body, message string }{
		{"armed", armed, "An automatic reset is armed for Claude. Cancel it in the Headroom app first."},
		{"unreadable", "{", "Headroom couldn't read its automatic-reset state, so it can't confirm nothing is armed for Claude."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, out, path := fixture(t)
			defaultPath, err := accountconfig.ResolvePath(nil, o.Env)
			if err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(filepath.Dir(defaultPath), "reset-automation", "authorizations.json")
			write(t, state, tc.body)
			write(t, path, "{}\n")
			s := &fakeService{record: contract.ManagedServiceRecord{Ready: true, ConfigPath: path, Supervisor: "systemd-user"}}
			o.Service = s
			o.Args = []string{"disable", "claude"}
			if err := RunProviders(t.Context(), o); err == nil || err.Error() != tc.message ||
				out.Len() != 0 || s.restarts != 0 || contents(t, path) != "{}\n" || contents(t, state) != tc.body {
				t.Fatalf("guard err=%v output=%q restarted=%d", err, out, s.restarts)
			}
			if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("guard refusal took config lock: %v", err)
			}
		})
	}
}

func Test_Providers_other_changes_do_not_warn_about_an_automatic_authorization(t *testing.T) {
	for _, id := range []string{"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"} {
		o, out, path := fixture(t)
		action := "disable"
		if id == "claude" || id == "codex" {
			action = "enable"
			write(t, path, fmt.Sprintf("providers: {%s: {enabled: false}}\n", id))
		}
		o.Args = []string{action, id, "--config", path}
		if err := RunProviders(t.Context(), o); err != nil || strings.Contains(out.String(), "automatic reset is armed") {
			t.Fatalf("%s %s: %v, output=%q", action, id, err, out)
		}
	}
}

func Test_Providers_service_failure_restores_previous_config(t *testing.T) {
	o, out, path := fixture(t)
	const previous = "# kept on rollback\nproviders: {claude: {enabled: true}}\n"
	write(t, path, previous)
	s := &fakeService{record: contract.ManagedServiceRecord{Ready: true, ConfigPath: path, Supervisor: "systemd-user"}}
	s.restart = func(_ context.Context, rollback func() error) error {
		if contents(t, path) == previous {
			t.Fatal("restarted before persisting update")
		}
		if err := rollback(); err != nil {
			return err
		}
		return contract.ErrRestartRolledBack
	}
	o.Service, o.Args = s, []string{"disable", "claude"}
	err := RunProviders(t.Context(), o)
	if !errors.Is(err, contract.ErrRestartRolledBack) ||
		contents(t, path) != previous || s.restarts != 1 || s.rollbacks != 1 {
		t.Fatalf("rollback: %v restarts=%d rollbacks=%d", err, s.restarts, s.rollbacks)
	}
	const warning = "If an automatic reset is armed for Claude on a running server, cancel it there first."
	if !strings.HasSuffix(err.Error(), warning) || strings.Count(err.Error(), warning) != 1 || strings.Contains(out.String(), warning) {
		t.Fatalf("rollback warning: %v, output=%q", err, out)
	}
}

func Test_Providers_unconfirmed_durability_warns_and_restarts(t *testing.T) {
	o, out, path := fixture(t)
	d := &fakeDesktop{result: DesktopRestarted}
	o.Desktop = d
	target := accountconfig.Target{Path: path, Env: o.Env}
	edit, err := accountconfig.SetProviderEnabled(t.Context(), target, accountconfig.ProviderRequest{ID: "cursor"})
	if err != nil {
		t.Fatal(err)
	}
	edit.Durable = false
	if err := o.finishProviderChange(t.Context(), selection{target: target}, edit); err != nil || d.calls != 1 ||
		!strings.Contains(out.String(), "could not confirm it is safely on disk") {
		t.Fatalf("unconfirmed edit: %v calls=%d output=%q", err, d.calls, out)
	}
}
