package providertool

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// switchPointer replaces active.json with one naming slot, the way the
// manager's private writer does. It reports whether the platform folder was
// then synced; an error means active.json was not replaced.
func (i Installer) switchPointer(ctx context.Context, l layout, slot string) (bool, error) {
	data, err := json.Marshal(providercli.Pointer{Schema: 1, Slot: slot})
	if err != nil {
		return false, writeFailed(err)
	}
	temporary := filepath.Join(l.dir, pointerTempPrefix+randomHex())
	if err = writeSynced(temporary, data); err != nil {
		_ = os.Remove(temporary)
		return false, err
	}
	if i.hooks.beforeSwitch != nil {
		err = i.hooks.beforeSwitch()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		if err = contract.ReplaceAtomic(temporary, filepath.Join(l.dir, providercli.PointerFile)); err != nil {
			err = writeFailed(err)
		}
	}
	if err != nil {
		_ = os.Remove(temporary)
		return false, err
	}
	if i.hooks.afterSwitch != nil {
		i.hooks.afterSwitch()
	}
	return i.syncDirectory(l.dir) == nil, nil
}

const pointerTempPrefix = ".active-"

// removeStale deletes staging folders and pointer temporaries a crashed run
// left behind. Failures are ignored; staging names are random.
func (l layout) removeStale() {
	if entries, err := os.ReadDir(l.versions); err == nil {
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), stagingPrefix) {
				removeTree(filepath.Join(l.versions, entry.Name()))
			}
		}
	}
	if entries, err := os.ReadDir(l.dir); err == nil {
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), pointerTempPrefix) {
				_ = os.Remove(filepath.Join(l.dir, entry.Name()))
			}
		}
	}
}

// prune removes every slot but keep, ignoring failures: a running agy.exe
// cannot be deleted on Windows.
func (l layout) prune(keep string) {
	entries, err := os.ReadDir(l.versions)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if providercli.ValidSlot(entry.Name()) && entry.Name() != keep {
			removeTree(filepath.Join(l.versions, entry.Name()))
		}
	}
}

// removeTree restores the owner's write bits on the folders below path, never
// following a link, and deletes it.
func removeTree(path string) error {
	if hostModes() {
		_ = filepath.WalkDir(path, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(name, 0o700)
			}
			return nil
		})
	}
	return os.RemoveAll(path)
}
