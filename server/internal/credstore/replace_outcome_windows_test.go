//go:build windows

package credstore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func Test_ReplaceOutcome_windows_fallback_reports_visible_replacement(t *testing.T) {
	for _, cleanupError := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "file")
		writeOutcomeFixture(t, dir, path, "old")
		keepOutcomeDestinationOpen(t, path)
		cleanup := errors.New("injected handle cleanup error")
		calls := 0
		old := closeRenameHandle
		defer func() { closeRenameHandle = old }()
		closeRenameHandle = func(handle windows.Handle) error {
			calls++
			err := old(handle)
			if cleanupError {
				return errors.Join(err, cleanup)
			}
			return err
		}
		tmp := filepath.Join(dir, "prepared")
		writeOutcomeFixture(t, dir, tmp, "first")
		renamed, durable, err := replaceExistingOutcome(tmp, path, nil)
		if !renamed || durable || (cleanupError && !errors.Is(err, cleanup)) || (!cleanupError && err != nil) ||
			calls != 1 || readCommitCreds(t, path) != "first" {
			t.Fatalf("renamed=%v durable=%v calls=%d err=%v", renamed, durable, calls, err)
		}
		keepOutcomeDestinationOpen(t, path)
		written, err := UpdateFileOutcome(t.Context(), path, 0o600,
			func([]byte) ([]byte, error) { return []byte("second"), nil }, nil)
		if !written || !errors.Is(err, ErrDurabilityUnconfirmed) || (cleanupError && !errors.Is(err, cleanup)) ||
			calls != 2 || readCommitCreds(t, path) != "second" {
			t.Fatalf("written=%v calls=%d err=%v", written, calls, err)
		}
		closeRenameHandle = old
	}
}

func Test_ReplaceOutcome_windows_fallback_checks_cancellation_before_rename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	tmp := filepath.Join(dir, "prepared")
	writeOutcomeFixture(t, dir, path, "old")
	writeOutcomeFixture(t, dir, tmp, "new")
	keepOutcomeDestinationOpen(t, path)
	checks := 0
	renamed, durable, err := replaceExistingOutcome(tmp, path, func() error {
		checks++
		if checks == 1 {
			return nil
		}
		return context.Canceled
	})
	if renamed || durable || !errors.Is(err, context.Canceled) || checks != 2 ||
		readCommitCreds(t, path) != "old" || readCommitCreds(t, tmp) != "new" {
		t.Fatalf("renamed=%v durable=%v checks=%d err=%v; want canceled fallback with no replacement", renamed, durable, checks, err)
	}
}

func Test_ReplaceOutcome_refresh_windows_fallback_keeps_a_current_successor(t *testing.T) {
	checkWindowsRefreshOutcomeAfterCleanup(t, false)
}

func Test_ReplaceOutcome_refresh_windows_fallback_adopts_an_intervening_rotation(t *testing.T) {
	checkWindowsRefreshOutcomeAfterCleanup(t, true)
}

func checkWindowsRefreshOutcomeAfterCleanup(t *testing.T, rotate bool) {
	t.Helper()
	path := writeCommitCreds(t, spentOutcomeBytes)
	keepOutcomeDestinationOpen(t, path)
	old := closeRenameHandle
	t.Cleanup(func() { closeRenameHandle = old })
	renames := 0
	closeRenameHandle = func(handle windows.Handle) error {
		if err := old(handle); err != nil {
			t.Fatal(err)
		}
		renames++
		return failOutcomeCleanup(t, path, rotate)
	}
	assertRefreshOutcomeAfterCleanup(t, path, rotate)
	if renames != 1 {
		t.Fatalf("fallback renames=%d, want one", renames)
	}
}

func keepOutcomeDestinationOpen(t *testing.T, path string) {
	t.Helper()
	reader, err := openSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
}
