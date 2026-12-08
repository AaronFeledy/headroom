package app

import (
	"path/filepath"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
)

func Test_Catalog_names_match_constructed_providers(t *testing.T) {
	dir := t.TempDir()
	for _, entry := range providercatalog.All() {
		p, err := buildProvider(entry.ID, config.ProviderConfig{CredentialsPath: filepath.Join(dir, "synthetic.json")}, dir, nil, nil)
		if err != nil {
			t.Fatalf("build %s: %v", entry.ID, err)
		}
		if p.Name() != entry.Name {
			t.Errorf("%s: built %q, catalog lists %q", entry.ID, p.Name(), entry.Name)
		}
	}
}
