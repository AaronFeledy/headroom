package providertool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// removeRetry bounds waiting for a running agy.exe to exit on Windows.
const removeRetry = 10 * time.Second

// Remove deletes Headroom's copy: active.json first, then every slot and
// staging folder. The folders and install.lock stay. It reports false when
// there was no copy, and creates nothing when the platform folder is absent.
// An error after active.json is gone still reports true: the copy is no longer
// used, but some of its files remain. When the platform folder cannot be synced
// after active.json is deleted, the slots are kept, because a crash could bring
// the pointer back.
func (i Installer) Remove(ctx context.Context) (bool, error) {
	l, err := i.layout()
	if err != nil {
		return false, err
	}
	found, err := l.preflight()
	if err != nil {
		return false, err
	}
	if found.firstMissing <= platformFolder {
		return false, nil
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	lock, err := l.acquire(found)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if i.hooks.removeLocked != nil {
		i.hooks.removeLocked()
	}
	removed := false
	pointer := filepath.Join(l.dir, providercli.PointerFile)
	if _, err = os.Lstat(pointer); err == nil {
		if err = retryRemoval(ctx, func() error { return os.Remove(pointer) }); err != nil {
			return false, writeFailed(err)
		}
		if err = i.syncDirectory(l.dir); err != nil {
			return true, fmt.Errorf("%w: the copy is no longer used, but its removal could not be confirmed on disk, so its files remain in %s", ErrWrite, l.versions)
		}
		removed = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, writeFailed(err)
	}
	entries, err := os.ReadDir(l.versions)
	if errors.Is(err, fs.ErrNotExist) {
		return removed, nil
	}
	if err != nil {
		return removed, writeFailed(err)
	}
	var failed []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		name := entry.Name()
		slot := providercli.ValidSlot(name)
		if !slot && !strings.HasPrefix(name, stagingPrefix) {
			continue
		}
		removed = removed || slot
		path := filepath.Join(l.versions, name)
		if err := retryRemoval(ctx, func() error { return removeTree(path) }); err != nil {
			if ctx.Err() != nil {
				return removed, ctx.Err()
			}
			failed = append(failed, path)
		}
	}
	if len(failed) > 0 {
		return removed, fmt.Errorf("%w: could not delete %s", ErrWrite, strings.Join(failed, ", "))
	}
	return removed, nil
}

// retryRemoval retries a failed deletion on Windows, where a running
// executable cannot be deleted, for up to removeRetry or until ctx ends.
func retryRemoval(ctx context.Context, remove func() error) error {
	deadline := time.Now().Add(removeRetry)
	for {
		err := remove()
		if err == nil || hostModes() || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
