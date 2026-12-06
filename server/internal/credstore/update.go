package credstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// UpdateFile locks the resolved target, edits its current bytes, and replaces it atomically.
// A missing file supplies nil to mutator and uses newMode; existing permissions are kept.
// Newly created parent directories use 0700. Symlinks are retained, never replaced.
// Context is checked before commit. UpdateFile does not apply Refresh writability
// preflight, no-op skip, or post-prepare cancellation immunity.
func UpdateFile(ctx context.Context, path string, newMode os.FileMode, mutator Mutator) (err error) {
	if mutator == nil {
		return ErrNilMutator
	}
	target, err := resolveFileTarget(path, 0)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("create file directory: %w", err)
	}

	lock, err := acquireFileLock(ctx, target+".lock")
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, lock.Close())
	}()

	if err := ensureSameTarget(path, target, "while locking"); err != nil {
		return err
	}

	snapshot, err := LoadSnapshot(ctx, target)
	if errors.Is(err, os.ErrNotExist) {
		snapshot = Snapshot{Mode: newMode}
	} else if err != nil {
		return err
	}
	current := snapshot.Data
	if current != nil {
		current = append([]byte(nil), current...)
	}

	updated, err := mutator(current)
	if err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return fmt.Errorf("commit credentials canceled: %w", ctx.Err())
	default:
	}

	if err := ensureSameTarget(path, target, "before commit"); err != nil {
		return err
	}

	tmp, err := createTempFile(filepath.Dir(target), filepath.Base(target))
	if err != nil {
		return err
	}
	_, err = commitPreparedTemp(tmp, target, updated, snapshot.Mode, func() error {
		return ensureSameTarget(path, target, "before rename")
	})
	return err
}

var (
	// ErrSkipUpdate accepts the current file without creating or replacing it.
	ErrSkipUpdate = errors.New("skip file update")
	// ErrUpdateRead means the current file could not be read under the update lock.
	ErrUpdateRead = errors.New("read current file for update")
	// ErrDurabilityUnconfirmed means replacement was visible but not confirmed durable.
	ErrDurabilityUnconfirmed = errors.New("file was replaced but durability is unconfirmed")
)

var checkUpdateTarget = ensureSameTarget

// UpdateFileOutcome edits the resolved target under its sibling lock. Applied
// runs under that lock after a visible replacement or a validated skip.
// A skip may still create the parent directory and sibling lock.
func UpdateFileOutcome(ctx context.Context, path string, newMode os.FileMode, mutator Mutator, applied func(written, durable bool)) (written bool, err error) {
	if mutator == nil {
		return false, ErrNilMutator
	}
	target, err := resolveFileTarget(path, 0)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return false, fmt.Errorf("create file directory: %w", err)
	}
	lock, err := acquireFileLock(ctx, target+".lock")
	if err != nil {
		return false, err
	}
	defer func() {
		closeErr := lock.Close()
		// Closing the lock handle releases it even if explicit unlock
		// fails. That failure cannot undo an already applied edit.
		if err != nil {
			err = errorsJoin(err, closeErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := ensureSameTarget(path, target, "while locking"); err != nil {
		return false, err
	}
	// The file may have changed type while we waited for its lock. In
	// particular, opening a FIFO here would block instead of checking ctx.
	info, err := os.Stat(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("%w: %w", ErrUpdateRead, err)
	}
	if err == nil && !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: config target must be a regular file: %w", ErrUpdateRead, os.ErrInvalid)
	}
	snapshot, err := LoadSnapshot(ctx, target)
	if errors.Is(err, os.ErrNotExist) {
		snapshot = Snapshot{Mode: newMode}
	} else if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUpdateRead, err)
	}
	updated, err := mutator(snapshot.Data)
	skip := errors.Is(err, ErrSkipUpdate)
	if err != nil && !skip {
		return false, err
	}
	if err := checkUpdateTarget(path, target, "before commit"); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if skip {
		if applied != nil {
			applied(false, false)
		}
		return false, nil
	}
	written, durable, err := commitFileOutcome(target, updated, snapshot.Mode, func() error {
		if err := checkUpdateTarget(path, target, "before rename"); err != nil {
			return err
		}
		return ctx.Err()
	})
	if written && applied != nil {
		applied(true, durable)
	}
	if written && !durable {
		err = errorsJoin(ErrDurabilityUnconfirmed, err)
	}
	return written, err
}
