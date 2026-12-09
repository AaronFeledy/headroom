package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// Headroom's tool copies live under the same root as its installation, so a
// server and the manager agree wherever their environments do.
func TestToolsRootMatchesDefaultInstallRoot(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "LOCALAPPDATA"
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		unix bool
	}{
		{name: "home only"},
		{name: "absolute XDG_DATA_HOME", env: map[string]string{"XDG_DATA_HOME": filepath.Join(base, "data")}, unix: true},
		{name: "absolute HEADROOM_INSTALL_ROOT", env: map[string]string{"HEADROOM_INSTALL_ROOT": filepath.Join(base, "root")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unix && runtime.GOOS == "windows" {
				t.Skip("XDG_DATA_HOME is a Unix setting")
			}
			for _, name := range []string{"HEADROOM_INSTALL_ROOT", "XDG_DATA_HOME", "HOME", "LOCALAPPDATA"} {
				t.Setenv(name, "")
			}
			t.Setenv(homeVariable, home)
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			got, err := providercli.DataRoot(runtime.GOOS, os.Getenv("HOME"), os.Getenv)

			if err != nil || got != defaultInstallRoot() {
				t.Fatalf("DataRoot = %q, %v; defaultInstallRoot = %q", got, err, defaultInstallRoot())
			}
		})
	}
}
