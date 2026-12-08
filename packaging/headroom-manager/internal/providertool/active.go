package providertool

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// maxJSONBytes is the reader's cap on active.json and the record.
const maxJSONBytes = 8 << 10

// activeCopy is the slot active.json names and that slot's record.
type activeCopy struct {
	slot   string
	record providercli.Record
}

// readActive reads the slot active.json names under the installer's rule B. A
// missing or unusable copy reports false.
func (l layout) readActive() (activeCopy, bool) {
	var pointer providercli.Pointer
	if readJSON(filepath.Join(l.dir, providercli.PointerFile), &pointer) != nil || pointer.Schema != 1 || !providercli.ValidSlot(pointer.Slot) {
		return activeCopy{}, false
	}
	slotDir := filepath.Join(l.versions, pointer.Slot)
	if contract.SecurePrivateDirectory(slotDir, false) != nil {
		return activeCopy{}, false
	}
	var record providercli.Record
	if readJSON(filepath.Join(slotDir, providercli.RecordFile), &record) != nil || record.Schema != 1 ||
		record.ReleaseID != pointer.Slot[:32] || record.Executable.Name != l.platform.Executable {
		return activeCopy{}, false
	}
	return activeCopy{slot: pointer.Slot, record: record}, true
}

// holds reports whether the active copy is exactly release r: its record names
// r, and its executable is private, the size the record says, and on Unix
// executable by its owner, which the server's reader requires. The sha512 is
// the download's, which for an archive is not the executable's.
func (l layout) holds(active activeCopy, r release) bool {
	if active.slot[:32] != r.id() || active.record.SHA512 != r.sha512 || active.record.Version != r.version {
		return false
	}
	executable := filepath.Join(l.versions, active.slot, l.platform.Executable)
	if contract.SecurePrivateFile(executable, false) != nil {
		return false
	}
	info, err := os.Lstat(executable)
	return err == nil && info.Size() == active.record.Executable.Bytes && (!hostModes() || info.Mode().Perm()&0o100 != 0)
}

func readJSON(path string, value any) error {
	if err := contract.SecurePrivateFile(path, false); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxJSONBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxJSONBytes {
		return errors.New("file is too large")
	}
	return json.Unmarshal(data, value)
}
