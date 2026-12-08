package providertool

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// layout is one platform folder and the paths around it.
type layout struct {
	root, tools, toolDir, dir, versions, lock string
	platform                                  providercli.Platform
	artifact                                  artifact
}

func (i Installer) layout() (layout, error) {
	if i.Search.Tool.ID != toolID {
		return layout{}, errUnknownTool
	}
	dir, err := i.Search.Dir()
	if err != nil {
		return layout{}, err
	}
	key := filepath.Base(dir)
	a, known := artifacts[key]
	if !known {
		return layout{}, providercli.ErrUnsupportedPlatform
	}
	platform := providercli.Platform{Key: key}
	if i.Search.Platform != nil {
		platform = *i.Search.Platform
	} else if parts := strings.SplitN(key, "_", 3); len(parts) >= 2 {
		platform, _ = providercli.PlatformFor(parts[0], parts[1], len(parts) == 3, linuxPageSize)
	}
	if platform.Key != key || platform.Executable == "" {
		return layout{}, providercli.ErrUnsupportedPlatform
	}
	toolDir := filepath.Dir(dir)
	tools := filepath.Dir(toolDir)
	return layout{root: filepath.Dir(tools), tools: tools, toolDir: toolDir, dir: dir,
		versions: filepath.Join(dir, providercli.VersionsDir), lock: filepath.Join(dir, providercli.LockFile),
		platform: platform, artifact: a}, nil
}

// linuxPageSize only rebuilds a key Search.Dir already accepted for this host.
const linuxPageSize = 4096

// presence is what preflight found: the index in folders of the first missing
// folder (len(folders) when all exist), and whether install.lock exists.
type presence struct {
	firstMissing int
	lockExists   bool
}

const platformFolder = 2

func (l layout) folders() []string { return []string{l.tools, l.toolDir, l.dir, l.versions} }

// preflight checks everything that exists and changes nothing.
func (l layout) preflight() (presence, error) {
	if _, err := contract.ValidateInstallRoot(l.versions); err != nil {
		return presence{}, fmt.Errorf("%w: %v", ErrUnsafeDirectory, err)
	}
	if err := providercli.CheckAncestors(l.root); err != nil {
		return presence{}, untrustedAncestor(err)
	}
	folders := l.folders()
	found := presence{firstMissing: len(folders)}
	for index, folder := range folders {
		if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
			found.firstMissing = index
			break
		} else if err != nil {
			return presence{}, unsafeAt(folder, err)
		}
		if err := contract.SecurePrivateDirectory(folder, false); err != nil {
			return presence{}, unsafeAt(folder, err)
		}
	}
	if found.firstMissing <= platformFolder {
		return found, nil
	}
	if _, err := os.Lstat(l.lock); err == nil {
		if err = contract.SecurePrivateFile(l.lock, false); err != nil {
			return presence{}, unsafeAt(l.lock, err)
		}
		found.lockExists = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return presence{}, unsafeAt(l.lock, err)
	}
	return found, nil
}

// create makes the missing folders top down. Each missing component of <root>
// is made with Mkdir and passes rule A, whether this call made it or found it,
// before anything is made beneath it. From tools down, each folder gets its
// private protection as it is created (contract.MkdirPrivate); one found
// already there is only validated.
func (l layout) create(found presence) error {
	if found.firstMissing == 0 {
		if err := createRoot(l.root); err != nil {
			return err
		}
	}
	for _, folder := range l.folders()[found.firstMissing:] {
		err := makePrivateDir(folder)
		if errors.Is(err, fs.ErrExist) {
			if err = contract.SecurePrivateDirectory(folder, false); err != nil {
				return unsafeAt(folder, err)
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

// createRoot makes the missing components of root one at a time from the top.
// Rule A runs on the deepest existing component before anything is made in it,
// because preflight's check may predate a component another user made since,
// and again on each component after its Mkdir, whether that made it or found
// it already there.
func createRoot(root string) error {
	existing := root
	var missing []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return unsafeAt(existing, err)
		}
		missing = append(missing, existing)
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	if err := providercli.CheckAncestors(existing); err != nil {
		return untrustedAncestor(err)
	}
	for index := len(missing) - 1; index >= 0; index-- {
		component := missing[index]
		if err := os.Mkdir(component, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return writeFailed(err)
		}
		if err := providercli.CheckAncestors(component); err != nil {
			return untrustedAncestor(err)
		}
	}
	return nil
}

// acquire takes install.lock without waiting.
func (l layout) acquire(found presence) (io.Closer, error) {
	lock, err := contract.AcquireLockFile(l.lock, 0)
	if errors.Is(err, contract.ErrLockBusy) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, unsafeAt(l.lock, err)
	}
	if err = contract.SecurePrivateFile(l.lock, !found.lockExists); err != nil {
		lock.Close()
		return nil, unsafeAt(l.lock, err)
	}
	return lock, nil
}
