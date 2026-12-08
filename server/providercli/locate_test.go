package providercli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestLocateFindsWrittenCopy(t *testing.T) {
	f := newFixture(t)
	f.writeCopy(t, "1.5.26")

	got, err := f.search.Locate()
	if err != nil {
		t.Fatalf("Locate() error = %v", err)
	}
	slotDir := filepath.Dir(got.Path)
	if got.Origin != "managed" || got.Version != "1.5.26" || got.Dir != f.platformDir() {
		t.Fatalf("Locate() = %+v; want managed 1.5.26 in %s", got, f.platformDir())
	}
	if filepath.Base(got.Path) != f.search.Platform.Executable || filepath.Dir(slotDir) != filepath.Join(f.platformDir(), "versions") || !providercli.ValidSlot(filepath.Base(slotDir)) {
		t.Fatalf("Locate().Path = %s; want versions/<slot>/%s under %s", got.Path, f.search.Platform.Executable, f.platformDir())
	}
}

func TestLocatePrefersUsersOwnBinary(t *testing.T) {
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	own := filepath.Join(f.home, "own", "agy")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("own"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("fixed location", func(t *testing.T) {
		search := f.search
		search.Candidates = []string{own}
		expectFound(t, search, providercli.Found{Path: own, Origin: "user"})
	})
	t.Run("PATH", func(t *testing.T) {
		search := f.search
		search.LookPath = func(name string) (string, error) {
			if name != "agy" {
				return "", errors.New("unexpected name " + name)
			}
			return own, nil
		}
		expectFound(t, search, providercli.Found{Path: own, Origin: "user"})
	})
	t.Run("PATH entry inside the copy", func(t *testing.T) {
		search := f.search
		search.LookPath = func(string) (string, error) { return copy.Path, nil }
		expectFound(t, search, copy)
	})
	t.Run("symlink into the copy", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need a privilege on Windows")
		}
		link := filepath.Join(f.home, ".local", "bin", "agy")
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(copy.Path, link); err != nil {
			t.Fatal(err)
		}
		search := f.search
		search.Candidates = []string{link}
		expectFound(t, search, copy)
	})
	t.Run("hard link to the copy", func(t *testing.T) {
		link := filepath.Join(f.home, "linked", filepath.Base(copy.Path))
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(copy.Path, link); err != nil {
			t.Fatal(err)
		}
		search := f.search
		search.Candidates = []string{link}
		expectFound(t, search, copy)
	})
}

// Only real folders and regular files in Headroom's folder are compared, so a
// link planted there never makes the user's own agy look like the copy.
func TestLocateLinkPlantedInCopyDoesNotClaimUsersBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	own := filepath.Join(f.home, "own", "agy")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("own"), 0o700); err != nil {
		t.Fatal(err)
	}
	versions := filepath.Dir(filepath.Dir(copy.Path))
	planted := filepath.Join(versions, strings.Repeat("b", 32)+"-0123abcd")
	if err := os.Mkdir(planted, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, filepath.Join(planted, filepath.Base(copy.Path))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(own), filepath.Join(versions, strings.Repeat("c", 32)+"-0123abcd")); err != nil {
		t.Fatal(err)
	}
	search := f.search
	search.Candidates = []string{own}
	expectFound(t, search, providercli.Found{Path: own, Origin: "user"})
}

// A root spelled through a link still owns the copy a PATH hit names by its
// real path; the hit is not the user's own, and the linked root is refused.
func TestLocateCopyReachedByAnotherSpellingIsNotTheUsers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	first := f.level(t, 1)
	alias := first + "-alias"
	if err := os.Symlink(first, alias); err != nil {
		t.Fatal(err)
	}
	below, err := filepath.Rel(first, f.root)
	if err != nil {
		t.Fatal(err)
	}
	search := f.search
	search.Env = func(key string) string {
		if key == "HEADROOM_INSTALL_ROOT" {
			return filepath.Join(alias, below)
		}
		return ""
	}
	search.LookPath = func(string) (string, error) { return copy.Path, nil }
	if got, err := search.Locate(); !errors.Is(err, providercli.ErrNotFound) {
		t.Fatalf("Locate() = %+v, %v; want ErrNotFound", got, err)
	}
	if state := search.Status().State; state != "missing" {
		t.Fatalf("Status().State = %q, want missing", state)
	}
}

func TestLocateReaderRefusesInvalidCopy(t *testing.T) {
	oversized := func(t *testing.T, valid []byte) []byte {
		return append(append([]byte{}, valid[:len(valid)-1]...), append(bytes.Repeat([]byte(" "), 8<<10), '}')...)
	}
	cases := map[string]func(t *testing.T, f fixture, copy providercli.Found){
		"pointer names an invalid slot": func(t *testing.T, f fixture, copy providercli.Found) {
			slotDir := filepath.Dir(copy.Path)
			renamed := filepath.Join(filepath.Dir(slotDir), "not-a-slot")
			if err := os.Chmod(slotDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(slotDir, renamed); err != nil {
				t.Fatal(err)
			}
			f.writePointer(t, pointerJSON(t, "not-a-slot"))
		},
		"record release_id is not the slot's prefix": func(t *testing.T, f fixture, copy providercli.Found) {
			rewriteRecord(t, filepath.Dir(copy.Path), func(record map[string]any) {
				record["release_id"] = strings.Repeat("0", 32)
			})
		},
		"record names another executable": func(t *testing.T, f fixture, copy providercli.Found) {
			rewriteRecord(t, filepath.Dir(copy.Path), func(record map[string]any) {
				record["executable"].(map[string]any)["name"] = "other-agy"
			})
		},
		"pointer over 8 KiB": func(t *testing.T, f fixture, copy providercli.Found) {
			f.writePointer(t, oversized(t, pointerJSON(t, filepath.Base(filepath.Dir(copy.Path)))))
		},
		"record over 8 KiB": func(t *testing.T, f fixture, copy providercli.Found) {
			name := filepath.Join(filepath.Dir(copy.Path), ".install-complete.json")
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			unsealed(t, filepath.Dir(copy.Path), func() {
				if err := os.WriteFile(name, oversized(t, data), 0o600); err != nil {
					t.Fatal(err)
				}
			})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			copy := f.writeCopy(t, "1.5.26")
			expectFound(t, f.search, copy)
			mutate(t, f, copy)
			expectInvisible(t, f.search)
		})
	}
}

func TestLocateKeepsResizedCopyWithUnknownVersion(t *testing.T) {
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	unsealed(t, filepath.Dir(copy.Path), func() {
		file, err := os.OpenFile(copy.Path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.Write([]byte("updated by agy")); err != nil {
			t.Fatal(err)
		}
	})

	copy.Version = ""
	expectFound(t, f.search, copy)
}

func TestLocateRereadsPointerWhenSlotIsPruned(t *testing.T) {
	cases := map[string]func(t *testing.T, slotDir string, executable string){
		"slot removed": func(t *testing.T, slotDir, _ string) {
			removeSlot(t, slotDir)
		},
		"record removed": func(t *testing.T, slotDir, _ string) {
			removeFromSlot(t, slotDir, ".install-complete.json")
		},
		"executable removed": func(t *testing.T, slotDir, executable string) {
			removeFromSlot(t, slotDir, filepath.Base(executable))
		},
	}
	for name, prune := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			first := f.writeCopy(t, "1.5.25")
			second := f.writeCopy(t, "1.5.26")
			firstSlot := filepath.Dir(first.Path)
			secondPointer := pointerJSON(t, filepath.Base(filepath.Dir(second.Path)))
			f.writePointer(t, pointerJSON(t, filepath.Base(firstSlot)))
			pruned := false
			providercli.SetAfterPointerRead(t, func() {
				if pruned {
					return
				}
				pruned = true
				f.writePointer(t, secondPointer)
				prune(t, firstSlot, first.Path)
			})

			expectFound(t, f.search, second)
		})
	}
}

func TestLocateMissingSlotIsNotFound(t *testing.T) {
	f := newFixture(t)
	f.writeCopy(t, "1.5.26")
	f.writePointer(t, pointerJSON(t, strings.Repeat("a", 32)+"-0123abcd"))

	expectInvisible(t, f.search)
}

func TestLocateSlotWithoutRecordIsNotFound(t *testing.T) {
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	removeFromSlot(t, filepath.Dir(copy.Path), ".install-complete.json")

	expectInvisible(t, f.search)
}

func TestStatus(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		f := newFixture(t)
		want := providercli.Status{Command: "agy", State: "missing", Platform: f.search.Platform.Key, Dir: f.platformDir(), Installable: true}
		if got := f.search.Status(); got != want {
			t.Fatalf("Status() = %+v, want %+v", got, want)
		}
	})
	t.Run("managed", func(t *testing.T) {
		f := newFixture(t)
		f.writeCopy(t, "1.5.26")
		want := providercli.Status{Command: "agy", State: "managed", Version: "1.5.26", Platform: f.search.Platform.Key, Dir: f.platformDir(), Installable: true}
		if got := f.search.Status(); got != want {
			t.Fatalf("Status() = %+v, want %+v", got, want)
		}
	})
	t.Run("present", func(t *testing.T) {
		f := newFixture(t)
		f.writeCopy(t, "1.5.26")
		search := f.search
		search.LookPath = func(string) (string, error) { return filepath.Join(f.home, "bin", "agy"), nil }
		want := providercli.Status{Command: "agy", State: "present", Platform: f.search.Platform.Key, Dir: f.platformDir(), Installable: true}
		if got := search.Status(); got != want {
			t.Fatalf("Status() = %+v, want %+v", got, want)
		}
	})
	t.Run("unsupported platform", func(t *testing.T) {
		f := newFixture(t)
		search := f.search
		search.Platform = &providercli.Platform{}
		want := providercli.Status{Command: "agy", State: "missing"}
		if got := search.Status(); got != want {
			t.Fatalf("Status() = %+v, want %+v", got, want)
		}
		if _, err := search.Dir(); !errors.Is(err, providercli.ErrUnsupportedPlatform) {
			t.Fatalf("Dir() error = %v, want ErrUnsupportedPlatform", err)
		}
	})
}
