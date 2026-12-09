package providercli_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli/providerclitest"
)

// fixture is a hermetic temp home: no fixed locations, nothing on PATH, and an
// explicit platform, so the host's agy never matters.
type fixture struct {
	home, root string
	search     providercli.Search
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	home := providerclitest.TempHome(t)
	env := map[string]string{}
	root := filepath.Join(home, ".local", "share", "headroom")
	switch runtime.GOOS {
	case "windows":
		env["LOCALAPPDATA"] = filepath.Join(home, "AppData", "Local")
		root = filepath.Join(home, "AppData", "Local", "Headroom")
	case "darwin":
		root = filepath.Join(home, "Library", "Application Support", "Headroom")
	}
	platform, ok := providercli.PlatformFor(runtime.GOOS, "amd64", false, 4096)
	if !ok {
		t.Skipf("no platform for %s", runtime.GOOS)
	}
	tool, _ := providercli.Lookup("antigravity")
	return fixture{home: home, root: root, search: providercli.Search{
		Tool:       tool,
		GOOS:       runtime.GOOS,
		GOARCH:     "amd64",
		Home:       home,
		Env:        func(key string) string { return env[key] },
		Candidates: []string{},
		LookPath:   func(string) (string, error) { return "", errors.New("not on PATH") },
		Platform:   &platform,
	}}
}

func (f fixture) platformDir() string {
	return filepath.Join(f.root, "tools", "antigravity", f.search.Platform.Key)
}

func (f fixture) writeCopy(t *testing.T, version string) providercli.Found {
	t.Helper()
	return providerclitest.WriteCopy(t, f.search, providerclitest.Copy{Version: version, Payload: []byte("synthetic agy " + version)})
}

func (f fixture) writePointer(t *testing.T, content []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.platformDir(), "active.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func pointerJSON(t *testing.T, slot string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"schema": 1, "slot": slot})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// unsealed runs change with the slot holding path writable, then seals the
// slot again with the installer's modes.
func unsealed(t *testing.T, slotDir string, change func()) {
	t.Helper()
	if err := os.Chmod(slotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(slotDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.Chmod(filepath.Join(slotDir, entry.Name()), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	change()
	for _, entry := range entries {
		mode := os.FileMode(0o400)
		if entry.Name() != ".install-complete.json" {
			mode = 0o500
		}
		if err := os.Chmod(filepath.Join(slotDir, entry.Name()), mode); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(slotDir, 0o500); err != nil {
		t.Fatal(err)
	}
}

func removeSlot(t *testing.T, slotDir string) {
	t.Helper()
	if err := os.Chmod(slotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(slotDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.Chmod(filepath.Join(slotDir, entry.Name()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(slotDir); err != nil {
		t.Fatal(err)
	}
}

// removeFromSlot deletes one file from a sealed slot, leaving the slot in place.
func removeFromSlot(t *testing.T, slotDir, name string) {
	t.Helper()
	unsealed(t, slotDir, func() {
		if err := os.Remove(filepath.Join(slotDir, name)); err != nil {
			t.Fatal(err)
		}
	})
}

func rewriteRecord(t *testing.T, slotDir string, edit func(map[string]any)) {
	t.Helper()
	name := filepath.Join(slotDir, ".install-complete.json")
	unsealed(t, slotDir, func() {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		edit(record)
		data, err = json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	})
}

func expectInvisible(t *testing.T, search providercli.Search) {
	t.Helper()
	if found, err := search.Locate(); !errors.Is(err, providercli.ErrNotFound) {
		t.Fatalf("Locate() = %+v, %v; want ErrNotFound", found, err)
	}
	if state := search.Status().State; state != "missing" {
		t.Fatalf("Status().State = %q, want missing", state)
	}
}

// level is the folder n steps below home on the way to the data root:
// .local then .local/share on Linux, Library then Library/Application Support
// on macOS.
func (f fixture) level(t *testing.T, n int) string {
	t.Helper()
	relative, err := filepath.Rel(f.home, f.root)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(relative, string(filepath.Separator))
	return filepath.Join(append([]string{f.home}, parts[:n]...)...)
}

func expectFound(t *testing.T, search providercli.Search, want providercli.Found) {
	t.Helper()
	got, err := search.Locate()
	if err != nil || got != want {
		t.Fatalf("Locate() = %+v, %v; want %+v", got, err, want)
	}
}
