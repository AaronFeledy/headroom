package providercli

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	ErrNotFound            = errors.New("providercli: tool not found")
	ErrNoHome              = errors.New("providercli: no home directory for Headroom's data")
	ErrUnsupportedPlatform = errors.New("providercli: platform not supported")
)

const (
	originUser    = "user"
	originManaged = "managed"
)

// afterPointerRead runs after each read of active.json. Tests replace it.
var afterPointerRead = func() {}

// Search is one environment's view of a tool. Empty GOOS and GOARCH, and nil
// Env, Candidates, LookPath, and Platform use the host. Home is used as given.
type Search struct {
	Tool               Tool
	GOOS, GOARCH, Home string
	Env                func(string) string          // winprofile.Environment's shape
	Candidates         []string                     // nil: the tool's fixed list
	LookPath           func(string) (string, error) // nil: exec.LookPath
	Platform           *Platform                    // nil: detected (musl file, page size); empty Key: unsupported
}

// Found is the binary Locate chose. Origin is "user" or "managed"; Version and
// Dir are set for a managed copy only, and Version is "" when the executable's
// size no longer matches its record.
type Found struct {
	Path, Origin string
	Version, Dir string
}

// Status summarizes a Search. State is "present" (a binary outside Headroom's
// folder), "managed" (Headroom's copy), or "missing". Platform and Dir are ""
// when unknown; Installable is about the platform only.
type Status struct {
	Command, State, Version, Platform, Dir string
	Installable                            bool
}

func (s Search) withDefaults() Search {
	if s.GOOS == "" {
		s.GOOS = runtime.GOOS
	}
	if s.GOARCH == "" {
		s.GOARCH = runtime.GOARCH
	}
	if s.Env == nil {
		s.Env = os.Getenv
	}
	if s.LookPath == nil {
		s.LookPath = exec.LookPath
	}
	if s.Platform == nil {
		platform, _ := hostPlatform(s.GOOS, s.GOARCH)
		s.Platform = &platform
	}
	if s.Candidates == nil && s.Tool.locations != nil {
		s.Candidates = s.Tool.locations(s.GOOS, s.Home, s.Env)
	}
	return s
}

// Dir returns <root>/tools/<id>/<platform key>.
func (s Search) Dir() (string, error) {
	return s.withDefaults().dir()
}

func (s Search) dir() (string, error) {
	if s.Platform.Key == "" {
		return "", ErrUnsupportedPlatform
	}
	root, err := DataRoot(s.GOOS, s.Home, s.Env)
	if err != nil {
		return "", err
	}
	return joinFor(s.GOOS, root, "tools", s.Tool.ID, s.Platform.Key), nil
}

// Locate returns the binary the server would run: the tool's fixed locations,
// then PATH, then Headroom's copy. It only reads.
func (s Search) Locate() (Found, error) {
	return s.withDefaults().locate()
}

func (s Search) locate() (Found, error) {
	toolDir := ""
	if root, err := DataRoot(s.GOOS, s.Home, s.Env); err == nil {
		toolDir = joinFor(s.GOOS, root, "tools", s.Tool.ID)
	}
	for _, candidate := range s.Candidates {
		if usableFile(candidate) && !insideCopy(candidate, toolDir) {
			return Found{Path: candidate, Origin: originUser}, nil
		}
	}
	if hit, err := s.LookPath(s.Tool.Command); err == nil && !insideCopy(hit, toolDir) {
		return Found{Path: hit, Origin: originUser}, nil
	}
	return s.managed()
}

// Status reports what Locate finds, the platform, and the copy's folder.
func (s Search) Status() Status {
	s = s.withDefaults()
	status := Status{Command: s.Tool.Command, State: "missing", Platform: s.Platform.Key, Installable: s.Platform.Key != ""}
	if dir, err := s.dir(); err == nil {
		status.Dir = dir
	}
	found, err := s.locate()
	if err != nil {
		return status
	}
	switch found.Origin {
	case originUser:
		status.State = "present"
	case originManaged:
		status.State = "managed"
		status.Version = found.Version
	}
	return status
}

func usableFile(name string) bool {
	if name == "" {
		return false
	}
	info, err := os.Stat(name)
	return err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0)
}

// insideCopy reports whether hit is, or leads to, an executable in Headroom's
// folder for the tool. File identity decides, so a symlink, junction, hard link,
// or another spelling of either path all count. Inside that folder only real
// directories and regular files are compared and no link is followed, so a link
// planted there can never make a binary elsewhere look like the copy.
func insideCopy(hit, toolDir string) bool {
	if toolDir == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(hit); err == nil && within(resolved, toolDir) {
		return true
	}
	target, err := os.Stat(hit)
	if err != nil || !realDir(filepath.Dir(toolDir)) || !realDir(toolDir) {
		return false
	}
	platforms, err := os.ReadDir(toolDir)
	if err != nil {
		return false
	}
	for _, platform := range platforms[:min(len(platforms), maxScanned)] {
		versions := filepath.Join(toolDir, platform.Name(), VersionsDir)
		if !platform.IsDir() || !realDir(versions) {
			continue
		}
		slots, err := os.ReadDir(versions)
		if err != nil {
			continue
		}
		for _, slot := range slots[:min(len(slots), maxScanned)] {
			if !slot.IsDir() {
				continue
			}
			for _, name := range []string{unixExecutable, windowsExecutable} {
				info, err := os.Lstat(filepath.Join(versions, slot.Name(), name))
				if err == nil && info.Mode().IsRegular() && os.SameFile(target, info) {
					return true
				}
			}
		}
	}
	return false
}

// realDir reports whether name is a directory and not a link to one.
func realDir(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.IsDir()
}

// maxScanned bounds the folders insideCopy reads at each level; the installer
// keeps one slot per platform, plus any it could not prune.
const maxScanned = 64

func within(name, dir string) bool {
	relative, err := filepath.Rel(dir, name)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func (s Search) managed() (Found, error) {
	dir, err := s.dir()
	if err != nil {
		return Found{}, ErrNotFound
	}
	root, _ := DataRoot(s.GOOS, s.Home, s.Env)
	if CheckAncestors(root) != nil {
		return Found{}, ErrNotFound
	}
	tools := filepath.Join(root, "tools")
	versions := filepath.Join(dir, VersionsDir)
	for _, directory := range []string{tools, filepath.Join(tools, s.Tool.ID), dir, versions} {
		if _, err := checkPrivate(directory, kindDirectory); err != nil {
			return Found{}, ErrNotFound
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		var pointer Pointer
		if err := readPrivateJSON(filepath.Join(dir, PointerFile), &pointer); err != nil || pointer.Schema != schemaVersion || !ValidSlot(pointer.Slot) {
			return Found{}, ErrNotFound
		}
		afterPointerRead()
		// The installer prunes old slots after switching the pointer, so any
		// part of the slot vanishing mid-read means: read the pointer again.
		found, err := readSlot(filepath.Join(versions, pointer.Slot), pointer.Slot, *s.Platform)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Found{}, ErrNotFound
		}
		found.Dir = dir
		return found, nil
	}
	return Found{}, ErrNotFound
}

func readSlot(slotDir, slot string, platform Platform) (Found, error) {
	if _, err := checkPrivate(slotDir, kindDirectory); err != nil {
		return Found{}, err
	}
	var record Record
	if err := readPrivateJSON(filepath.Join(slotDir, RecordFile), &record); err != nil {
		return Found{}, err
	}
	if record.Schema != schemaVersion || record.ReleaseID != slot[:32] || record.Executable.Name != platform.Executable {
		return Found{}, errors.New("record does not match its slot")
	}
	executable := filepath.Join(slotDir, platform.Executable)
	info, err := checkPrivate(executable, kindExecutable)
	if err != nil {
		return Found{}, err
	}
	version := record.Version
	if info.Size() != record.Executable.Bytes || !ValidVersion(version) {
		version = ""
	}
	return Found{Path: executable, Origin: originManaged, Version: version}, nil
}
