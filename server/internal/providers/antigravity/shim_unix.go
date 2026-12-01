//go:build !windows

package antigravity

import (
	"os"
	"path/filepath"
)

// browserShim creates a private directory holding open and xdg-open commands
// that fail, so a failed silent sign-in cannot open a browser on every poll.
// The caller prepends it to PATH, points BROWSER at it, and removes it.
func browserShim() (dir string, browser string, err error) {
	dir, err = os.MkdirTemp("", "headroom-agy-")
	if err != nil {
		return "", "", err
	}
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", "", err
		}
	}
	return dir, filepath.Join(dir, "xdg-open"), nil
}
