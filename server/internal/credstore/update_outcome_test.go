package credstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func Test_UpdateFileOutcome_skip_preserves_existing_file_and_leaves_missing_target_absent(t *testing.T) {
	for _, exists := range []bool{true, false} {
		dir := filepath.Join(t.TempDir(), "config")
		path := filepath.Join(dir, "config.yaml")
		var before os.FileInfo
		if exists {
			writeOutcomeFixture(t, dir, path, "old")
			var err error
			before, err = os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		written, err := UpdateFileOutcome(t.Context(), path, 0o600,
			func([]byte) ([]byte, error) { return nil, ErrSkipUpdate }, nil)
		if written || err != nil {
			t.Fatalf("skip: written=%v err=%v", written, err)
		}
		after, err := os.Stat(path)
		if exists {
			if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("skip changed target identity or mtime: %v", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("skip created target: %v", err)
		}
		// The locked skip still creates its 0700 parent and persistent sibling lock.
		if _, err := os.Stat(path + ".lock"); err != nil {
			t.Fatalf("missing sibling lock: %v", err)
		}
	}
}

func Test_UpdateFileOutcome_apply_runs_while_the_lock_is_held(t *testing.T) {
	fail := errors.New("injected I/O failure")
	for _, tc := range []struct {
		name                        string
		mutate, replace             error
		written, durable, wantApply bool
		cancelAfterRename           bool
	}{
		{name: "durable", written: true, durable: true, wantApply: true},
		{name: "canceled after replacement", written: true, durable: true, wantApply: true, cancelAfterRename: true},
		{name: "directory sync fails", written: true, replace: fail, wantApply: true},
		{name: "fallback durability unconfirmed", written: true, wantApply: true},
		{name: "skip", mutate: ErrSkipUpdate, wantApply: true},
		{name: "refused", mutate: fail},
		{name: "replace fails", replace: fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "file")
			writeOutcomeFixture(t, dir, path, "old")
			updateCtx, stopUpdate := context.WithCancel(t.Context())
			defer stopUpdate()
			old := replaceFileWithOutcome
			t.Cleanup(func() { replaceFileWithOutcome = old })
			replaceFileWithOutcome = func(tmp, path string, beforeRename func() error) (bool, bool, error) {
				if err := beforeRename(); err != nil {
					return false, false, err
				}
				if !tc.written {
					return false, false, tc.replace
				}
				if err := replaceExisting(tmp, path); err != nil {
					t.Fatal(err)
				}
				if tc.cancelAfterRename {
					stopUpdate()
				}
				return true, tc.durable, tc.replace
			}
			count := 0
			written, err := UpdateFileOutcome(updateCtx, path, 0o600, func([]byte) ([]byte, error) {
				return []byte("new"), tc.mutate
			}, func(written, durable bool) {
				count++
				if written != tc.written || durable != tc.durable {
					t.Errorf("apply: written=%v durable=%v", written, durable)
				}
				wantFile := "old"
				if written {
					wantFile = "new"
				}
				if got := readCommitCreds(t, path); got != wantFile {
					t.Errorf("apply sees %q, want %q", got, wantFile)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 35*time.Millisecond)
				defer cancel()
				lock, err := LockFile(ctx, path+".lock")
				if err == nil {
					lock.Close()
					t.Error("second lock acquired during apply")
				} else if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("second lock: %v", err)
				}
			})
			wantErr := tc.replace
			if tc.mutate == fail {
				wantErr = fail
			}
			if tc.written && !tc.durable && !errors.Is(err, ErrDurabilityUnconfirmed) {
				t.Fatalf("unconfirmed durability not reported: %v", err)
			}
			if written != tc.written || (count == 1) != tc.wantApply || count > 1 ||
				(wantErr != nil && !errors.Is(err, wantErr)) ||
				(wantErr == nil && (!written || tc.durable) && err != nil) {
				t.Fatalf("written=%v calls=%d err=%v", written, count, err)
			}
			wantFile := "old"
			if written {
				wantFile = "new"
			}
			if got := readCommitCreds(t, path); got != wantFile {
				t.Errorf("target contains %q, want %q", got, wantFile)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			lock, err := LockFile(ctx, path+".lock")
			if err != nil {
				t.Fatalf("lock not released: %v", err)
			}
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func Test_UpdateFileOutcome_lock_wait_ends_at_the_context_deadline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	writeOutcomeFixture(t, dir, path, "old")
	lock, err := LockFile(t.Context(), path+".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Millisecond)
	defer cancel()
	written, err := UpdateFileOutcome(ctx, path, 0o600, func([]byte) ([]byte, error) {
		t.Fatal("mutator ran while locked")
		return nil, nil
	}, func(bool, bool) { t.Fatal("apply ran while locked") })
	if written || !errors.Is(err, context.DeadlineExceeded) || readCommitCreds(t, path) != "old" {
		t.Fatalf("written=%v err=%v", written, err)
	}
}

func writeOutcomeFixture(t *testing.T, dir, path, data string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func Test_UpdateFileOutcome_cancellation_during_final_target_resolution_prevents_apply(t *testing.T) {
	for _, stage := range []string{"before commit", "before rename"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "file")
			writeOutcomeFixture(t, dir, path, "old")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			check := checkUpdateTarget
			t.Cleanup(func() { checkUpdateTarget = check })
			checkUpdateTarget = func(path, target, at string) error {
				err := check(path, target, at)
				if at == stage {
					cancel()
				}
				return err
			}
			written, err := UpdateFileOutcome(ctx, path, 0o600, func([]byte) ([]byte, error) {
				if stage == "before commit" {
					return nil, ErrSkipUpdate
				}
				return []byte("new"), nil
			}, func(bool, bool) { t.Error("applied canceled update") })
			if written || !errors.Is(err, context.Canceled) || readCommitCreds(t, path) != "old" {
				t.Fatalf("written=%v err=%v; want canceled with original bytes", written, err)
			}
		})
	}
}

func Test_UpdateFileOutcome_precheck_observes_cancellation_between_rename_attempts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	writeOutcomeFixture(t, dir, path, "old")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	replace := replaceFileWithOutcome
	t.Cleanup(func() { replaceFileWithOutcome = replace })
	replaceFileWithOutcome = func(tmp, target string, beforeRename func() error) (bool, bool, error) {
		if err := beforeRename(); err != nil {
			return false, false, err
		}
		// The first attempt could not replace an open destination.
		cancel()
		return replace(tmp, target, beforeRename)
	}
	written, err := UpdateFileOutcome(ctx, path, 0o600, func([]byte) ([]byte, error) {
		return []byte("new"), nil
	}, func(bool, bool) { t.Error("applied a canceled rename") })
	if written || !errors.Is(err, context.Canceled) || readCommitCreds(t, path) != "old" {
		t.Fatalf("written=%v err=%v; want canceled with original bytes", written, err)
	}
	assertNoCommitTempFiles(t, dir)
}
