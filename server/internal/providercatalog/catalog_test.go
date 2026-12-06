package providercatalog_test

import (
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
)

func Test_Catalog_matches_config_defaults(t *testing.T) {
	defaults := config.Defaults().Providers
	for _, entry := range providercatalog.All() {
		p, ok := defaults[entry.ID]
		if !ok || p.Enabled != entry.DefaultEnabled {
			t.Errorf("provider %s default: catalog=%v config=%v present=%v", entry.ID, entry.DefaultEnabled, p.Enabled, ok)
		}
		delete(defaults, entry.ID)
	}
	if len(defaults) != 0 {
		t.Errorf("config defaults missing from catalog: %v", defaults)
	}
}
