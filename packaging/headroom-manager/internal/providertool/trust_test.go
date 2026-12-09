package providertool_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli/providerclitest"
)

// outsideSentinel makes <home>/outside holding one file, and returns the folder.
func outsideSentinel(t *testing.T, home string) string {
	t.Helper()
	outside := filepath.Join(home, "outside")
	mkdirs(t, outside)
	if err := os.WriteFile(filepath.Join(outside, "sentinel"), []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(outside, "sentinel"), 0o640); err != nil {
		t.Fatal(err)
	}
	return outside
}

func mkdirs(t *testing.T, folders ...string) {
	t.Helper()
	for _, folder := range folders {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// assertRefusedUnchanged runs Install and requires ErrUnsafeDirectory, no
// request, and the same listing of watched before and after.
func assertRefusedUnchanged(t *testing.T, e *env, watched string) error {
	t.Helper()
	before := snapshot(t, watched)
	_, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if !errors.Is(err, providertool.ErrUnsafeDirectory) || providertool.Code(err) != "unsafe_directory" {
		t.Fatalf("Install = %v, want ErrUnsafeDirectory", err)
	}
	if e.transport.total() != 0 {
		t.Fatalf("requests = %d, want none", e.transport.total())
	}
	if after := snapshot(t, watched); after != before {
		t.Fatalf("tree changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	return err
}

func TestLinkedFolderIsRefused(t *testing.T) {
	skipOnWindows(t)
	for _, linked := range []string{"root", "tools", "platform folder"} {
		t.Run(linked, func(t *testing.T) {
			e := newEnv(t, linuxAMD64)
			outside := outsideSentinel(t, e.home)
			dir := e.dir()
			tools := filepath.Join(e.root, "tools")
			link := map[string]string{"root": e.root, "tools": tools, "platform folder": dir}[linked]
			for _, folder := range []string{e.root, tools, filepath.Dir(dir)} {
				if folder == link {
					break
				}
				mkdirs(t, folder)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			assertRefusedUnchanged(t, e, outside)
			if _, err := os.Lstat(filepath.Join(outside, "tools")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("tools created outside: %v", err)
			}
		})
	}
}

func TestUnsafeLockIsRefusedBeforeVersionsExists(t *testing.T) {
	skipOnWindows(t)
	for _, kind := range []string{"symlink", "directory", "mode 0666"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, linuxAMD64)
			outside := outsideSentinel(t, e.home)
			dir := e.dir()
			mkdirs(t, e.root, filepath.Join(e.root, "tools"), filepath.Dir(dir), dir)
			lock := filepath.Join(dir, providercli.LockFile)
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(filepath.Join(outside, "sentinel"), lock)
			case "directory":
				err = os.Mkdir(lock, 0o700)
			case "mode 0666":
				if err = os.WriteFile(lock, nil, 0o600); err == nil {
					err = os.Chmod(lock, 0o666)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			assertRefusedUnchanged(t, e, e.home)
			if _, err = os.Lstat(filepath.Join(dir, providercli.VersionsDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("versions was created: %v", err)
			}
		})
	}
}

func TestWritableParentIsRefused(t *testing.T) {
	skipOnWindows(t)
	if os.Geteuid() == 0 {
		t.Skip("root owns every folder")
	}
	for _, mode := range []os.FileMode{0o777, 0o775} {
		t.Run(mode.String(), func(t *testing.T) {
			e := newEnvAt(t, linuxAMD64, filepath.Join("shared", "headroom"))
			shared := filepath.Dir(e.root)
			mkdirs(t, shared)
			providerclitest.WriteCopy(t, e.search, providerclitest.Copy{Version: "1.5.26"})
			if err := os.Chmod(shared, mode); err != nil {
				t.Fatal(err)
			}
			err := assertRefusedUnchanged(t, e, e.home)
			if !strings.Contains(err.Error(), shared) {
				t.Fatalf("error %q does not name %s", err, shared)
			}
			before := snapshot(t, e.home)
			if removed, err := e.installer(providertool.Hooks{}).Remove(context.Background()); removed || !errors.Is(err, providertool.ErrUnsafeDirectory) {
				t.Fatalf("Remove = %v %v", removed, err)
			}
			if after := snapshot(t, e.home); after != before {
				t.Fatalf("Remove changed the tree:\n%s\n%s", before, after)
			}
			if _, err := e.search.Locate(); !errors.Is(err, providercli.ErrNotFound) {
				t.Fatalf("Locate = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestToolsOpenToOthersIsRefused(t *testing.T) {
	skipOnWindows(t)
	e := newEnv(t, linuxAMD64)
	providerclitest.WriteCopy(t, e.search, providerclitest.Copy{Version: "1.5.26"})
	if err := os.Chmod(filepath.Join(e.root, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	assertRefusedUnchanged(t, e, e.home)
}
