//go:build !windows

package contract

import "os"

func mkdirPrivate(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	return securePrivateDirectory(path, true)
}
