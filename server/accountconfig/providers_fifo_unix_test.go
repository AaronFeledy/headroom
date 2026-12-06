//go:build !windows

package accountconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
)

type observedFileLockWait struct {
	context.Context
	waiting func()
}

func (ctx observedFileLockWait) Done() <-chan struct{} {
	ctx.waiting()
	return ctx.Context.Done()
}

func Test_ProviderEdit_rejects_FIFO_installed_while_waiting_for_file_lock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	before := []byte("providers:\n  cursor:\n    enabled: true\n")
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := credstore.LockFile(t.Context(), path+".lock")
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	})
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	waiting := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := setProviderEnabled(ctx, Target{Path: path, ExactPath: true}, ProviderRequest{ID: "cursor"}, func(ctx context.Context, target string, mode os.FileMode, mutator credstore.Mutator, applied func(bool, bool)) (bool, error) {
			ctx = observedFileLockWait{ctx, sync.OnceFunc(func() { close(waiting) })}
			return credstore.UpdateFileOutcome(ctx, target, mode, mutator, applied)
		})
		result <- err
	}()
	select {
	case <-waiting:
	case err := <-result:
		t.Fatalf("edit did not reach its file lock after preflight: %v", err)
	case <-ctx.Done():
		t.Fatal("edit did not wait for file lock")
	}
	saved := path + ".regular"
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-result:
		if !errors.Is(err, ErrConfigUnreadable) {
			t.Fatalf("FIFO substitution returned %v; want an unreadable config", err)
		}
	case <-time.After(time.Second):
		// Free a regressed reader so the fixture does not leave a blocked open.
		cancel()
		if fd, err := unix.Open(path, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
			if err := unix.Close(fd); err != nil {
				t.Error(err)
			}
		}
		t.Fatal("locked reread blocked opening a FIFO")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO was replaced: %v", err)
	}
	if data, err := os.ReadFile(saved); err != nil || string(data) != string(before) {
		t.Fatalf("original config changed: %v", err)
	}
}
