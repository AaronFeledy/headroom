package accountconfig

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
)

func Test_Providers_unreadable_config(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix file permissions and non-root")
	}
	target := providerFixture(t)
	writeProviderFixture(t, target, "{}\n")
	if err := os.Chmod(target.Path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(target.Path, 0o600); err != nil {
			t.Error(err)
		}
	})
	t.Run("list", func(t *testing.T) {
		_, err := Providers(t.Context(), target)
		if !errors.Is(err, ErrConfigUnreadable) || errors.Is(err, ErrConfigUnwritable) {
			t.Fatalf("list error: %v", err)
		}
	})
	t.Run("check", func(t *testing.T) {
		err := CheckProviderEnabled(t.Context(), target, ProviderRequest{ID: "muse", Enabled: true})
		if !errors.Is(err, ErrConfigUnreadable) || errors.Is(err, ErrConfigUnwritable) {
			t.Fatalf("check error: %v", err)
		}
	})
}

func Test_ProviderEdit_config_becomes_unreadable_while_waiting_for_lock(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix file permissions and non-root")
	}
	target := providerFixture(t)
	writeProviderFixture(t, target, "{}\n")
	lock, err := credstore.LockFile(t.Context(), target.Path+".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != nil {
			if err := lock.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	deadline, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ctx := &providerWaitContext{Context: deadline, waiting: make(chan struct{}, 1)}
	result := make(chan error, 1)
	go func() {
		_, err := SetProviderEnabled(ctx, target, ProviderRequest{ID: "claude"})
		result <- err
	}()
	select {
	case <-ctx.waiting:
	case err := <-result:
		t.Fatalf("edit returned without waiting: %v", err)
	case <-deadline.Done():
		t.Fatal("edit did not wait for the file lock")
	}
	if err := os.Chmod(target.Path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(target.Path, 0o600); err != nil {
			t.Error(err)
		}
	})
	err = lock.Close()
	lock = nil
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrConfigUnreadable) || errors.Is(err, ErrConfigUnwritable) {
		t.Fatalf("locked reread error: %v", err)
	}
}
