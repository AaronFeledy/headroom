package providercli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
)

// Names inside <root>/tools/<id>/<platform key> that the reader and the
// installer agree on.
const (
	PointerFile = "active.json"
	LockFile    = "install.lock"
	VersionsDir = "versions"
	RecordFile  = ".install-complete.json"
)

// schemaVersion is the only schema of Pointer and Record.
const schemaVersion = 1

// maxJSONBytes caps active.json and the record.
const maxJSONBytes = 8 << 10

// Pointer is active.json: the slot under versions/ in use.
type Pointer struct {
	Schema int    `json:"schema"`
	Slot   string `json:"slot"`
}

// Record is a slot's .install-complete.json.
type Record struct {
	Schema     int    `json:"schema"`
	ReleaseID  string `json:"release_id"`
	Version    string `json:"version"`
	SHA512     string `json:"sha512"`
	Executable struct {
		Name  string `json:"name"`
		Bytes int64  `json:"bytes"`
	} `json:"executable"`
}

var (
	slotPattern    = regexp.MustCompile(`^[0-9a-f]{32}-[0-9a-f]{8}$`)
	versionPattern = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}$`)
)

// ValidSlot reports whether name is a slot: a 32-hex release ID, "-", and 8
// random hex digits.
func ValidSlot(name string) bool { return slotPattern.MatchString(name) }

// ValidVersion reports whether v is a plain three-part version.
func ValidVersion(v string) bool { return versionPattern.MatchString(v) }

// readPrivateJSON decodes a rule B file of at most maxJSONBytes.
func readPrivateJSON(name string, value any) error {
	if _, err := checkPrivate(name, kindFile); err != nil {
		return err
	}
	file, err := os.Open(name)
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
