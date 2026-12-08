//go:build !windows

package providertool

import "golang.org/x/sys/unix"

// diskFree reports the bytes an unprivileged user may still write on path's
// file system.
func diskFree(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}
