package antigravity

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

func Test_Fetch_browser_shims_exist_only_during_the_run(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows runs agy without browser shims")
	}
	// Given
	provider, runner, _ := newProvider(t, true, clirun.Result{Stdout: []byte(sampleUsage)})
	var shimDir string
	runner.during = func(command clirun.Command) {
		path, _ := envValue(command.Env, "PATH")
		shimDir = strings.Split(path, string(os.PathListSeparator))[0]
		for _, name := range []string{"open", "xdg-open"} {
			info, err := os.Stat(filepath.Join(shimDir, name))
			if err != nil || info.Mode()&0o100 == 0 {
				t.Errorf("shim %s missing or not executable: %v", name, err)
			}
		}
		if browser, _ := envValue(command.Env, "BROWSER"); browser != filepath.Join(shimDir, "xdg-open") {
			t.Errorf("BROWSER = %q", browser)
		}
	}

	// When
	fetch(t, provider)

	// Then
	if shimDir == "" {
		t.Fatal("run saw no PATH")
	}
	if _, err := os.Stat(shimDir); !os.IsNotExist(err) {
		t.Fatalf("shim directory %s left behind: %v", shimDir, err)
	}
}

func Test_Fetch_empty_PATH_does_not_add_the_working_directory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows runs agy without browser shims")
	}
	// Given
	provider, runner, _ := newProvider(t, true, clirun.Result{Stdout: []byte(sampleUsage)})
	t.Setenv("PATH", "")
	var path string
	runner.during = func(command clirun.Command) { path, _ = envValue(command.Env, "PATH") }

	// When
	fetch(t, provider)

	// Then
	if path == "" || strings.Contains(path, string(os.PathListSeparator)) {
		t.Fatalf("PATH = %q, want only the shim directory", path)
	}
}
