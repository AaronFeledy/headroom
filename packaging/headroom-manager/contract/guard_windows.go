//go:build windows

package contract

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// mkdirPrivate passes the descriptor validatePrivateWindows writes to
// CreateDirectory, so no inherited entry is ever on the new directory.
func mkdirPrivate(path string) error {
	owner, err := currentOwnerIdentity()
	if err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;FA;;;" + owner + ")")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	if err = windows.CreateDirectory(name, &attributes); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return securePrivateDirectory(path, false)
}
