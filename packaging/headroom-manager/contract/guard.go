package contract

import (
	"errors"
	"io"
	"time"
)

// ErrLockBusy is returned by AcquireLockFile when another holder keeps the
// lock past the timeout. Its text is the install transaction's busy message,
// which UnregisterManagedService compares.
var ErrLockBusy = errors.New("Headroom install transaction is busy")

// SecurePrivateDirectory requires path to be a real directory owned by the
// current user and private to it (on Windows, a protected owner-only DACL).
// configure first applies that protection; use it only on a directory this
// process has just created.
func SecurePrivateDirectory(path string, configure bool) error {
	return securePrivateDirectory(path, configure)
}

// SecurePrivateFile is SecurePrivateDirectory for a regular file; newlyCreated
// applies the protection first.
func SecurePrivateFile(path string, newlyCreated bool) error {
	return securePrivateFile(path, newlyCreated)
}

// AcquireLockFile takes the manager's exclusive lock on path, creating the
// file when it is absent. Closing releases the lock and leaves the file.
func AcquireLockFile(path string, timeout time.Duration) (io.Closer, error) {
	return acquireLockFile(path, timeout)
}

// ReplaceAtomic renames source over destination, retrying on Windows while a
// reader briefly holds destination open.
func ReplaceAtomic(source, destination string) error { return replaceAtomic(source, destination) }

// SyncDirectory makes a directory's entries durable. It does nothing on Windows.
func SyncDirectory(path string) error { return syncDirectory(path) }

// MkdirPrivate creates path as a private directory, protected from the moment
// it exists: on Windows its owner-only protected DACL is given at creation, so
// it never carries its parent's inheritable entries. An existing path is an
// error satisfying errors.Is(err, fs.ErrExist) and is left unchanged.
func MkdirPrivate(path string) error { return mkdirPrivate(path) }
