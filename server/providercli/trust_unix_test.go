//go:build unix

package providercli_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestCheckAncestorsAcceptsTempHome(t *testing.T) {
	f := newFixture(t)
	f.writeCopy(t, "1.5.26")
	for _, name := range []string{f.home, f.root} {
		if err := providercli.CheckAncestors(name); err != nil {
			t.Fatalf("CheckAncestors(%s) = %v", name, err)
		}
	}
}

func TestAncestorRuleHidesCopy(t *testing.T) {
	cases := []struct {
		name     string
		mode     os.FileMode
		needUser bool
	}{
		{name: "world writable", mode: 0o777},
		{name: "group writable", mode: 0o775},
		{name: "sticky but not root's", mode: 0o777 | os.ModeSticky, needUser: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.needUser && os.Geteuid() == 0 {
				t.Skip("needs a non-root user")
			}
			f := newFixture(t)
			copy := f.writeCopy(t, "1.5.26")
			above := f.level(t, 1)
			chmod(t, above, tc.mode)

			expectInvisible(t, f.search)
			expectAncestorError(t, f.root, above)

			chmod(t, above, 0o755)
			expectFound(t, f.search, copy)
		})
	}
	t.Run("symlink", func(t *testing.T) {
		f := newFixture(t)
		copy := f.writeCopy(t, "1.5.26")
		share := f.level(t, 2)
		real := share + "-real"
		if err := os.Rename(share, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, share); err != nil {
			t.Fatal(err)
		}

		expectInvisible(t, f.search)
		expectAncestorError(t, f.root, share)

		if err := os.Remove(share); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(real, share); err != nil {
			t.Fatal(err)
		}
		expectFound(t, f.search, copy)
	})
}

func TestPrivateTreeRuleHidesCopy(t *testing.T) {
	cases := map[string]func(t *testing.T, f fixture, copy providercli.Found){
		"tools is a symlink": func(t *testing.T, f fixture, _ providercli.Found) {
			replaceWithSymlink(t, filepath.Join(f.root, "tools"))
		},
		"platform folder is a symlink": func(t *testing.T, f fixture, _ providercli.Found) {
			replaceWithSymlink(t, f.platformDir())
		},
		"versions is a symlink": func(t *testing.T, f fixture, _ providercli.Found) {
			replaceWithSymlink(t, filepath.Join(f.platformDir(), "versions"))
		},
		"slot is a symlink": func(t *testing.T, f fixture, copy providercli.Found) {
			replaceWithSymlink(t, filepath.Dir(copy.Path))
		},
		"tools is group writable": func(t *testing.T, f fixture, _ providercli.Found) {
			chmod(t, filepath.Join(f.root, "tools"), 0o770)
		},
		"platform folder is world writable": func(t *testing.T, f fixture, _ providercli.Found) {
			chmod(t, f.platformDir(), 0o702)
		},
		"slot is group writable": func(t *testing.T, _ fixture, copy providercli.Found) {
			chmod(t, filepath.Dir(copy.Path), 0o570)
		},
		"executable is world writable": func(t *testing.T, _ fixture, copy providercli.Found) {
			chmod(t, copy.Path, 0o502)
		},
		"executable has no execute bit": func(t *testing.T, _ fixture, copy providercli.Found) {
			chmod(t, copy.Path, 0o400)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			copy := f.writeCopy(t, "1.5.26")
			mutate(t, f, copy)
			expectInvisible(t, f.search)
		})
	}
}

func TestPrivateTreeToleratesReadBitsForOthers(t *testing.T) {
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	err := filepath.WalkDir(filepath.Join(f.root, "tools"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		added := os.FileMode(0o044)
		if entry.IsDir() || info.Mode()&0o100 != 0 {
			added = 0o055
		}
		return os.Chmod(name, info.Mode().Perm()|added)
	})
	if err != nil {
		t.Fatal(err)
	}

	expectFound(t, f.search, copy)
}

func chmod(t *testing.T, name string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

// replaceWithSymlink moves a directory aside and leaves a link to it, so only
// the link differs from a valid copy.
func replaceWithSymlink(t *testing.T, name string) {
	t.Helper()
	parent := filepath.Dir(name)
	info, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	chmod(t, parent, 0o700)
	// macOS renames a directory only when it is writable itself, as a sealed
	// 0500 slot is not.
	chmod(t, name, self.Mode().Perm()|0o200)
	moved := name + "-moved"
	if err := os.Rename(name, moved); err != nil {
		t.Fatal(err)
	}
	chmod(t, moved, self.Mode().Perm())
	if err := os.Symlink(moved, name); err != nil {
		t.Fatal(err)
	}
	chmod(t, parent, info.Mode().Perm())
}

func expectAncestorError(t *testing.T, root, offending string) {
	t.Helper()
	err := providercli.CheckAncestors(root)
	if err == nil || !strings.Contains(err.Error(), offending+":") {
		t.Fatalf("CheckAncestors(%s) = %v; want an error naming %s", root, err, offending)
	}
}
