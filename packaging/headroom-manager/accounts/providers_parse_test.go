package accounts

import (
	"path/filepath"
	"testing"
)

func Test_Providers_parse_flags_before_and_after_operands(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "tools")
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
		{[]string{"enable", "antigravity", "--install-cli"}, providerCommand{action: "enable", id: "antigravity", installCLI: true}},
		{[]string{"--no-install-cli", "enable", "antigravity"}, providerCommand{action: "enable", id: "antigravity", noInstallCLI: true}},
		{[]string{"install", "antigravity", "--yes"}, providerCommand{action: "install", id: "antigravity", yes: true}},
		{[]string{"install", "--progress-json", "antigravity", "--yes", "--expect-dir", absolute},
			providerCommand{action: "install", id: "antigravity", yes: true, progressJSON: true, expectDir: absolute}},
		{[]string{"uninstall", "antigravity"}, providerCommand{action: "uninstall", id: "antigravity"}},
		{[]string{"login", "antigravity"}, providerCommand{action: "login", id: "antigravity"}},
		{args: []string{"enable", "antigravity", "--install-cli", "--no-install-cli"}},
		{args: []string{"disable", "antigravity", "--install-cli"}},
		{args: []string{"install", "antigravity", "--no-install-cli"}},
		{args: []string{"enable", "antigravity", "--yes"}},
		{args: []string{"list", "--progress-json"}},
		{args: []string{"enable", "antigravity", "--expect-dir", absolute}},
		{args: []string{"install", "antigravity", "--progress-json"}},
		{args: []string{"install", "antigravity", "--yes", "--expect-dir", "relative/dir"}},
		{args: []string{"install", "antigravity", "--config", "explicit"}},
		{args: []string{"login", "antigravity", "--config", "explicit"}},
		{args: []string{"login", "antigravity", "--yes"}},
		{args: []string{"uninstall", "antigravity", "--accept-terms"}},
		{args: []string{"uninstall", "antigravity", "--yes"}},
		{args: []string{"install"}},
		{args: []string{"login", "antigravity", "extra"}},
		{args: []string{"install", ""}},
		{args: []string{"uninstall", ""}},
		{args: []string{"login", ""}},
		{args: []string{"enable", ""}},
		{args: []string{"disable", ""}},
		{args: []string{"enable", "--", "antigravity", "--install-cli"}},
		{args: []string{"--config", "/tmp/c", "--", "enable", "antigravity", "--yes"}},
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
