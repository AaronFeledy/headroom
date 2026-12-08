// Package providerclitest writes synthetic provider CLI copies for tests. Only
// tests import it.
package providerclitest

import (
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// Copy is a synthetic copy's version and executable bytes. An empty Payload
// writes a short placeholder.
type Copy struct {
	Version string
	Payload []byte
}

// TempHome returns a fresh, private temp directory on a real path. It fails the
// test, naming the directory, when the temp directory's ancestors fail
// providercli.CheckAncestors; run with TMPDIR=/tmp in that case.
func TempHome(t testing.TB) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp home: %v", err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatalf("secure temp home: %v", err)
	}
	if err := providercli.CheckAncestors(home); err != nil {
		t.Fatalf("temp home %s is not trusted: %v", home, err)
	}
	return home
}

// WriteCopy writes a copy into search's platform folder in a new slot, points
// active.json at it, and returns what Locate reports for it. search.Platform
// must be set. A cleanup restores write bits so the temp directory can be
// removed.
func WriteCopy(t testing.TB, search providercli.Search, copy Copy) providercli.Found {
	t.Helper()
	if search.Platform == nil {
		t.Fatal("WriteCopy needs Search.Platform")
	}
	dir, err := search.Dir()
	if err != nil {
		t.Fatalf("copy folder: %v", err)
	}
	payload := copy.Payload
	if len(payload) == 0 {
		payload = []byte("synthetic agy\n")
	}
	sum := sha512.Sum512(payload)
	digest := hex.EncodeToString(sum[:])
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("slot suffix: %v", err)
	}
	slot := digest[:32] + "-" + hex.EncodeToString(suffix)
	versions := filepath.Join(dir, providercli.VersionsDir)
	toolDir := filepath.Dir(dir)
	tools := filepath.Dir(toolDir)
	if err := os.MkdirAll(filepath.Dir(tools), 0o700); err != nil {
		t.Fatalf("create data root: %v", err)
	}
	for _, directory := range []string{tools, toolDir, dir, versions} {
		if err := os.Mkdir(directory, 0o700); err != nil && !os.IsExist(err) {
			t.Fatalf("create %s: %v", directory, err)
		}
		protectOrFail(t, directory)
	}
	t.Cleanup(func() { restoreWriteBits(dir) })

	slotDir := filepath.Join(versions, slot)
	if err := os.Mkdir(slotDir, 0o700); err != nil {
		t.Fatalf("create slot: %v", err)
	}
	protectOrFail(t, slotDir)
	executable := filepath.Join(slotDir, search.Platform.Executable)
	writeFile(t, executable, payload, 0o500)
	var record providercli.Record
	record.Schema = 1
	record.ReleaseID = digest[:32]
	record.Version = copy.Version
	record.SHA512 = digest
	record.Executable.Name = search.Platform.Executable
	record.Executable.Bytes = int64(len(payload))
	writeFile(t, filepath.Join(slotDir, providercli.RecordFile), marshal(t, record), 0o400)
	if err := os.Chmod(slotDir, 0o500); err != nil {
		t.Fatalf("seal slot: %v", err)
	}
	writeFile(t, filepath.Join(dir, providercli.PointerFile), marshal(t, providercli.Pointer{Schema: 1, Slot: slot}), 0o600)

	version := ""
	if providercli.ValidVersion(copy.Version) {
		version = copy.Version
	}
	return providercli.Found{Path: executable, Origin: "managed", Version: version, Dir: dir}
}

func writeFile(t testing.TB, name string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	protectOrFail(t, name)
	if err := os.Chmod(name, mode); err != nil {
		t.Fatalf("chmod %s: %v", name, err)
	}
}

func protectOrFail(t testing.TB, name string) {
	t.Helper()
	if err := protect(name); err != nil {
		t.Fatalf("protect %s: %v", name, err)
	}
}

func marshal(t testing.TB, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return data
}

// restoreWriteBits makes every directory and file under root writable by its
// owner again, following links tests left in its place; failures are ignored
// because a test may have removed them.
func restoreWriteBits(root string) {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	_ = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			_ = os.Chmod(name, 0o700)
		} else {
			_ = os.Chmod(name, 0o600)
		}
		return nil
	})
}
