//go:build darwin

package providertool

import (
	"errors"

	"golang.org/x/sys/unix"
)

// clearQuarantine removes macOS's download quarantine attribute. Go's HTTP
// client sets none; this is defensive. A missing attribute is not an error.
func clearQuarantine(path string) error {
	if err := unix.Removexattr(path, "com.apple.quarantine"); err != nil && !errors.Is(err, unix.ENOATTR) {
		return err
	}
	return nil
}
