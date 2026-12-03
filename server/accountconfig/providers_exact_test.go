package accountconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
)

func Test_ProviderEdit_locked_validation_does_not_migrate_new_legacy_directory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("explicit config resolution skips migration on Windows")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "headroom")
	legacy := filepath.Join(root, "claude-usage-widget")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	before := []byte("providers:\n  cursor:\n    enabled: true\n")
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	target := Target{Path: path, ExactPath: true, Env: []string{"XDG_CONFIG_HOME=" + root}}
	counterpart := filepath.Join(legacy, "config.yaml")
	marker := filepath.Join(legacy, "legacy-only")
	edit, err := setProviderEnabled(t.Context(), target, ProviderRequest{ID: "cursor"}, func(ctx context.Context, path string, mode os.FileMode, mutator credstore.Mutator, applied func(bool, bool)) (bool, error) {
		// Install the counterpart only after preflight passed. Either check
		// inside the file lock would migrate the marker if it re-resolved.
		if err := os.Mkdir(legacy, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{counterpart, marker} {
			if err := os.WriteFile(file, before, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return credstore.UpdateFileOutcome(ctx, path, mode, mutator, applied)
	})
	if err != nil || !edit.Written || edit.Provider.Enabled {
		t.Fatalf("locked edit = %+v, %v", edit, err)
	}
	for _, file := range []string{counterpart, marker} {
		if data, err := os.ReadFile(file); err != nil || string(data) != string(before) {
			t.Fatalf("locked validation migrated a legacy file: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.Base(marker))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy marker appeared in the startup directory: %v", err)
	}
}
