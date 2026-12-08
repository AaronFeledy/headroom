//go:build windows

package providertool

import "golang.org/x/sys/windows"

// diskFree reports the bytes the current user may still write on path's
// volume.
func diskFree(path string) (uint64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available, total, free uint64
	if err = windows.GetDiskFreeSpaceEx(name, &available, &total, &free); err != nil {
		return 0, err
	}
	return available, nil
}
