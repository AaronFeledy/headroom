package accounts

import (
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
)

func Test_Providers_enable_antigravity_without_terms(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "without flag"},
		{name: "with unnecessary flag", args: []string{"--accept-terms"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _, path := fixture(t)
			o.Args = append([]string{"enable", "antigravity", "--config", path}, tc.args...)
			if err := RunProviders(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			entries, err := accountconfig.Providers(t.Context(), accountconfig.Target{Path: path, Env: o.Env})
			if err != nil {
				t.Fatal(err)
			}
			for _, provider := range entries {
				if provider.ID == "antigravity" && provider.Enabled {
					return
				}
			}
			t.Fatal("Antigravity was not enabled in the config")
		})
	}
}
