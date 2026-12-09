package providertool_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestRemoveKeepsTheLockAndTheUsersOwnBinary(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(e.home, "own")
	mkdirs(t, own)
	if err := os.WriteFile(filepath.Join(own, "agy"), []byte("the user's agy\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ownBefore := snapshot(t, own)
	dir := e.dir()
	lock := filepath.Join(dir, providercli.LockFile)
	lockBefore, err := os.Lstat(lock)
	if err != nil {
		t.Fatal(err)
	}

	entered, release := make(chan struct{}), make(chan struct{})
	held := e.installer(providertool.Hooks{RemoveLocked: func() { close(entered); <-release }})
	done := make(chan error, 1)
	go func() {
		removed, err := held.Remove(context.Background())
		if err == nil && !removed {
			err = errors.New("first Remove reported nothing removed")
		}
		done <- err
	}()
	<-entered
	if _, err = e.installer(providertool.Hooks{}).Install(context.Background()); !errors.Is(err, providertool.ErrBusy) {
		t.Errorf("Install during Remove = %v, want ErrBusy", err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if _, err = e.search.Locate(); !errors.Is(err, providercli.ErrNotFound) {
		t.Fatalf("Locate after Remove = %v", err)
	}
	lockAfter, err := os.Lstat(lock)
	if err != nil || !os.SameFile(lockBefore, lockAfter) {
		t.Fatalf("install.lock after Remove = %v", err)
	}
	for _, folder := range []string{filepath.Join(e.root, "tools"), filepath.Dir(dir), dir, filepath.Join(dir, providercli.VersionsDir)} {
		if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
			t.Fatalf("%s after Remove: %v", folder, err)
		}
	}
	if names := slots(t, dir); len(names) != 0 {
		t.Fatalf("versions after Remove = %v", names)
	}
	if ownAfter := snapshot(t, own); ownAfter != ownBefore {
		t.Fatalf("the user's own agy changed:\n%s\n%s", ownBefore, ownAfter)
	}

	if _, err = e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatalf("Install after Remove: %v", err)
	}
	if _, err = e.search.Locate(); err != nil {
		t.Fatalf("Locate after reinstall: %v", err)
	}
	if removed, err := e.installer(providertool.Hooks{}).Remove(context.Background()); !removed || err != nil {
		t.Fatalf("Remove of the reinstall = %v %v", removed, err)
	}
	if removed, err := e.installer(providertool.Hooks{}).Remove(context.Background()); removed || err != nil {
		t.Fatalf("second Remove = %v %v, want false, nil", removed, err)
	}
}

func TestRemoveWithoutToolsChangesNothing(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	before := snapshot(t, e.home)
	if removed, err := e.installer(providertool.Hooks{}).Remove(context.Background()); removed || err != nil {
		t.Fatalf("Remove = %v %v, want false, nil", removed, err)
	}
	if after := snapshot(t, e.home); after != before {
		t.Fatalf("tree changed:\n%s\n%s", before, after)
	}
}
