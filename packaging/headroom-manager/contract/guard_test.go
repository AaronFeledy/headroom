package contract

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireLockFileIsExclusiveAndLeavesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "install.lock")
	held, err := AcquireLockFile(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := AcquireLockFile(path, 0); !errors.Is(err, ErrLockBusy) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("second acquire = %v, want ErrLockBusy", err)
	}
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = held.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("lock file after close = %v, same file %v", err, err == nil && os.SameFile(before, after))
	}
	again, err := AcquireLockFile(path, 0)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	again.Close()
}

func TestAcquireLockFileRefusesLinkAndKeepsItsTarget(t *testing.T) {
	if runtimeWindows() {
		t.Skip("native Windows reparse coverage runs in package CI")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "sentinel")
	content := []byte("sentinel\n")
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "install.lock")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if lock, err := AcquireLockFile(path, 0); err == nil {
		lock.Close()
		t.Fatal("linked lock file was accepted")
	}
	data, err := os.ReadFile(target)
	info, statErr := os.Stat(target)
	if err != nil || statErr != nil || !bytes.Equal(data, content) || info.Mode().Perm() != 0o644 {
		t.Fatalf("sentinel changed: %q %v %v", data, err, statErr)
	}
}

func TestInstallLockBusyKeepsItsMessage(t *testing.T) {
	root := t.TempDir()
	held, err := acquireInstallLock(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if second, err := acquireInstallLock(root, 0); err == nil || err.Error() != "Headroom install transaction is busy" {
		if second != nil {
			second.Close()
		}
		t.Fatalf("busy install lock = %v", err)
	}
}

func TestMkdirPrivateCreatesAPrivateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	if err := MkdirPrivate(path); err != nil {
		t.Fatal(err)
	}
	if err := SecurePrivateDirectory(path, false); err != nil {
		t.Fatalf("new directory is not private: %v", err)
	}
}

func TestMkdirPrivateLeavesAnExistingPath(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "child"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if err = MkdirPrivate(existing); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("MkdirPrivate on an existing path = %v, want fs.ErrExist", err)
	}
	after, err := os.Lstat(existing)
	if err != nil || after.Mode() != before.Mode() || !os.SameFile(before, after) {
		t.Fatalf("existing path changed: %v -> %v (%v)", before.Mode(), after.Mode(), err)
	}
	if data, err := os.ReadFile(filepath.Join(existing, "child")); err != nil || string(data) != "keep\n" {
		t.Fatalf("child changed: %q %v", data, err)
	}
}
