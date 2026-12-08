package providercli

import (
	"errors"
	"os"
)

// entryKind is what rule B expects at a path in the private tree.
type entryKind int

const (
	kindDirectory entryKind = iota
	kindFile
	kindExecutable
)

// checkKind refuses anything but a real directory or regular file. info comes
// from Lstat, so a link is neither.
func checkKind(info os.FileInfo, kind entryKind) error {
	switch kind {
	case kindDirectory:
		if !info.IsDir() {
			return errors.New("not a directory")
		}
	case kindFile, kindExecutable:
		if !info.Mode().IsRegular() {
			return errors.New("not a regular file")
		}
	}
	return nil
}
