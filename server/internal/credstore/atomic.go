package credstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var (
	replaceCredential       = replaceExisting
	syncCredentialDirectory = syncDirectory
	replaceFileWithOutcome  = replaceExistingOutcome
)

func replaceAtomically(path string, data []byte, mode os.FileMode) error {
	tmp, err := createTempFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return err
	}
	_, err = commitPreparedTemp(tmp, path, data, mode, nil)
	return err
}

func createTempFile(dir, base string) (*os.File, error) {
	tmp, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return nil, fmt.Errorf("create temp credential file: %w", err)
	}
	return tmp, nil
}

func writeTempContents(tmp *os.File, data []byte, mode os.FileMode) error {
	if err := tmp.Chmod(mode); err != nil {
		return fmt.Errorf("chmod temp credential file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp credential file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp credential file: %w", err)
	}
	return nil
}

// commitPreparedTemp writes data through tmp, closes it, and renames over path.
// It reports whether the rename happened; a false report leaves the temp
// removed. A true report with an error means the new bytes are visible but
// durability or cleanup failed.
func commitPreparedTemp(tmp *os.File, path string, data []byte, mode os.FileMode, beforeRename func() error) (renamed bool, err error) {
	tmpName := tmp.Name()
	open := true
	committed := false
	defer func() {
		if open {
			err = errors.Join(err, tmp.Close())
		}
		if !committed {
			err = errors.Join(err, os.Remove(tmpName))
		}
	}()
	if err := writeTempContents(tmp, data, mode); err != nil {
		return false, err
	}
	open = false
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("close temp credential file: %w", err)
	}
	if beforeRename != nil {
		if err := beforeRename(); err != nil {
			return false, err
		}
	}
	if err := replaceCredential(tmpName, path); err != nil {
		return false, fmt.Errorf("replace credential file: %w", err)
	}
	committed = true
	if err := syncCredentialDirectory(filepath.Dir(path)); err != nil {
		return true, fmt.Errorf("sync credential directory: %w", err)
	}
	return true, nil
}

func commitFileOutcome(path string, data []byte, mode os.FileMode, beforeRename func() error) (written, durable bool, err error) {
	tmp, err := createTempFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return false, false, err
	}
	name := tmp.Name()
	defer func() {
		if !written {
			err = errors.Join(err, os.Remove(name))
		}
	}()
	if err := errors.Join(writeTempContents(tmp, data, mode), tmp.Close()); err != nil {
		return false, false, err
	}
	return replaceFileWithOutcome(name, path, beforeRename)
}
