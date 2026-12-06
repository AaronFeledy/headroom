package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_ProviderControl_Grok_construction_uses_exact_file_without_legacy_migration(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	root := filepath.Dir(control.target.Path)
	dir := filepath.Join(root, "headroom")
	legacy := filepath.Join(root, "claude-usage-widget")
	for _, path := range []string{dir, legacy} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	control.target.Path = filepath.Join(dir, "config.yaml")
	const credentials = "fixture-only.json"
	writeControlBytes(t, control.target.Path, strings.Replace(providersOff, "grok:\n    enabled: false", "grok:\n    enabled: false\n    credentials_path: "+credentials, 1))
	control.target.Args = []string{"--config", control.target.Path}
	counterpart := filepath.Join(legacy, "config.yaml")
	marker := filepath.Join(legacy, "legacy-only")
	writeControlBytes(t, counterpart, providersOff)
	writeControlBytes(t, marker, "not a config")
	control.buildGrok = func(_ context.Context, cfg config.ProviderConfig) (usage.Provider, error) {
		if data, err := os.ReadFile(marker); err != nil || string(data) != "not a config" {
			t.Errorf("construction resolved or relocated a legacy file: %v", err)
		}
		if cfg.CredentialsPath != credentials {
			t.Errorf("constructor did not read the credential option in the startup file")
		}
		return controlProvider{"Grok"}, nil
	}
	change, err := control.SetEnabled(t.Context(), api.ProviderRequest{ID: "grok", Enabled: true})
	if err != nil || !change.Changed || !control.poller.Enabled("Grok") {
		t.Fatalf("first enable = %+v, %v", change, err)
	}
	if data, err := os.ReadFile(counterpart); err != nil || string(data) != providersOff {
		t.Fatalf("construction or edit touched the legacy counterpart: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.Base(marker))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy marker appeared in the startup directory: %v", err)
	}
}
