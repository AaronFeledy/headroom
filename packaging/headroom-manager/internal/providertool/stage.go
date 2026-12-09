package providertool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const stagingPrefix = ".install-"

// stage downloads and unpacks r into a new slot that is synced but not yet
// named by active.json, and returns the slot. On error nothing new remains.
func (i Installer) stage(ctx context.Context, l layout, r release) (string, error) {
	staging := filepath.Join(l.versions, stagingPrefix+randomHex())
	if err := makePrivateDir(staging); err != nil {
		return "", err
	}
	defer removeTree(staging)
	download := filepath.Join(staging, "download")
	if err := i.download(ctx, r, download); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	i.report(Event{Phase: PhaseUnpacking, Version: r.version, Total: -1})
	runtimeDir := filepath.Join(staging, "runtime")
	if err := makePrivateDir(runtimeDir); err != nil {
		return "", err
	}
	if err := i.prepareRuntime(ctx, l, r, staging); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	i.report(Event{Phase: PhaseFinishing, Version: r.version, Total: -1})
	if err := i.syncDirectory(runtimeDir); err != nil {
		return "", writeFailed(err)
	}
	slot := r.id() + "-" + randomHex()
	slotDir := filepath.Join(l.versions, slot)
	if _, err := os.Lstat(slotDir); !errors.Is(err, fs.ErrNotExist) {
		return "", writeFailed(errors.New("the new slot already exists"))
	}
	if err := os.Rename(runtimeDir, slotDir); err != nil {
		return "", writeFailed(err)
	}
	if err := i.sealSlot(l, slotDir); err != nil {
		removeTree(slotDir)
		return "", err
	}
	return slot, nil
}

// prepareRuntime puts the executable and its record in staging/runtime with the
// quarantine mark cleared, sets their final modes, and only then syncs them,
// so the modes are on disk too.
func (i Installer) prepareRuntime(ctx context.Context, l layout, r release, staging string) error {
	download := filepath.Join(staging, "download")
	runtimeDir := filepath.Join(staging, "runtime")
	executable := filepath.Join(runtimeDir, l.platform.Executable)
	if l.artifact.tarball {
		if err := i.unpack(ctx, download, executable); err != nil {
			return err
		}
	} else if err := os.Rename(download, executable); err != nil {
		return writeFailed(err)
	}
	info, err := os.Lstat(executable)
	if err != nil {
		return writeFailed(err)
	}
	if info.Size() < 1 {
		return ErrArchive
	}
	if err = clearQuarantine(executable); err != nil {
		return writeFailed(err)
	}
	var record providercli.Record
	record.Schema = 1
	record.ReleaseID = r.id()
	record.Version = r.version
	record.SHA512 = r.sha512
	record.Executable.Name = l.platform.Executable
	record.Executable.Bytes = info.Size()
	recordPath := filepath.Join(runtimeDir, providercli.RecordFile)
	if err = writeRecord(recordPath, record); err != nil {
		return err
	}
	if hostModes() {
		if err = os.Chmod(executable, 0o500); err == nil {
			err = os.Chmod(recordPath, 0o400)
		}
		if err != nil {
			return writeFailed(err)
		}
	}
	for _, name := range []string{executable, recordPath} {
		if err = i.syncFile(name); err != nil {
			return writeFailed(err)
		}
	}
	return nil
}

// sealSlot makes a renamed slot read-only, then syncs the slot and versions/,
// so the slot's mode and its entry are on disk before active.json names it.
func (i Installer) sealSlot(l layout, slotDir string) error {
	if hostModes() {
		if err := os.Chmod(slotDir, 0o500); err != nil {
			return writeFailed(err)
		}
	}
	if err := i.syncDirectory(slotDir); err != nil {
		return writeFailed(err)
	}
	if err := i.syncDirectory(l.versions); err != nil {
		return writeFailed(err)
	}
	return nil
}

func writeRecord(path string, record providercli.Record) error {
	data, err := json.Marshal(record)
	if err != nil {
		return writeFailed(err)
	}
	return writeSynced(path, data)
}

// writeSynced creates path exclusively, protects it, writes data, and syncs it.
func writeSynced(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return writeFailed(err)
	}
	defer file.Close()
	if err = securePrivateFile(path); err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return writeFailed(err)
	}
	return nil
}

// makePrivateDir creates a private folder, protected from the moment it
// exists. A failure to create it is ErrWrite and keeps its cause, so a caller
// can tell fs.ErrExist apart; a failure to protect it, ErrUnsafeDirectory.
func makePrivateDir(path string) error {
	err := contract.MkdirPrivate(path)
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Op == "mkdir" {
		return fmt.Errorf("%w: %w", ErrWrite, err)
	}
	if err != nil {
		return unsafeAt(path, err)
	}
	return nil
}

func securePrivateFile(path string) error {
	if err := contract.SecurePrivateFile(path, true); err != nil {
		return unsafeAt(path, err)
	}
	return nil
}

func randomHex() string {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return hex.EncodeToString(suffix)
}
