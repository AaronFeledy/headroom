//go:build windows

package providertool

import "golang.org/x/sys/windows"

// clearQuarantine deletes the Mark-of-the-Web stream, best effort. Go's HTTP
// client writes none; this is defensive.
func clearQuarantine(path string) error {
	if name, err := windows.UTF16PtrFromString(path + ":Zone.Identifier"); err == nil {
		_ = windows.DeleteFile(name)
	}
	return nil
}
