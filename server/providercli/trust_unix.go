//go:build unix

package providercli

import (
	"errors"
	"os"
	"syscall"
)

// checkAncestor applies rule A to one directory. The test is the one
// internal/sshaccess applies to the same directories for its socket.
func checkAncestor(directory string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("not a real directory")
	}
	owner := fileUID(info)
	if owner != 0 && owner != uint32(os.Geteuid()) {
		return errors.New("owned by another user")
	}
	writable := info.Mode().Perm()&0o022 != 0
	stickyRoot := owner == 0 && info.Mode()&os.ModeSticky != 0
	if writable && !stickyRoot {
		return errors.New("group or other writable")
	}
	return nil
}

// checkPrivate applies the reader's rule B: owned by the current user, no
// group or other write bit, and an owner execute bit on the executable. Read
// bits for others are tolerated.
func checkPrivate(name string, kind entryKind) (os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if err := checkKind(info, kind); err != nil {
		return nil, err
	}
	if fileUID(info) != uint32(os.Geteuid()) {
		return nil, errors.New("owned by another user")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("group or other writable")
	}
	if kind == kindExecutable && info.Mode().Perm()&0o100 == 0 {
		return nil, errors.New("not executable")
	}
	return info, nil
}

func fileUID(info os.FileInfo) uint32 {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ^uint32(0)
	}
	return stat.Uid
}
