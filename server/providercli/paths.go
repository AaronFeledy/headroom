package providercli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// DataRoot returns Headroom's per-user data root for an environment: an
// absolute HEADROOM_INSTALL_ROOT, else the platform default. Relative
// HEADROOM_INSTALL_ROOT and XDG_DATA_HOME values are ignored. A nil env reads
// the process environment.
func DataRoot(goos, home string, env func(string) string) (string, error) {
	if env == nil {
		env = os.Getenv
	}
	if root := env("HEADROOM_INSTALL_ROOT"); isAbs(goos, root) {
		return joinFor(goos, root), nil
	}
	switch goos {
	case "windows":
		local := env("LOCALAPPDATA")
		if !isAbs(goos, local) {
			return "", ErrNoHome
		}
		return joinFor(goos, local, "Headroom"), nil
	case "darwin":
		if !isAbs(goos, home) {
			return "", ErrNoHome
		}
		return joinFor(goos, home, "Library", "Application Support", "Headroom"), nil
	}
	if data := env("XDG_DATA_HOME"); isAbs(goos, data) {
		return joinFor(goos, data, "headroom"), nil
	}
	if !isAbs(goos, home) {
		return "", ErrNoHome
	}
	return joinFor(goos, home, ".local", "share", "headroom"), nil
}

// isAbs and joinFor follow goos's path rules even on another host, so a
// Windows environment can be described from Linux and the reverse.
func isAbs(goos, name string) bool {
	switch {
	case goos != "windows":
		return strings.HasPrefix(name, "/")
	case runtime.GOOS == "windows":
		return filepath.IsAbs(name)
	}
	if strings.HasPrefix(name, `\\`) {
		return true
	}
	drive := len(name) >= 3 && name[1] == ':' && (name[2] == '\\' || name[2] == '/')
	return drive && ('A' <= name[0] && name[0] <= 'Z' || 'a' <= name[0] && name[0] <= 'z')
}

func joinFor(goos, base string, elem ...string) string {
	switch {
	case goos != "windows":
		return path.Join(append([]string{base}, elem...)...)
	case runtime.GOOS == "windows":
		return filepath.Join(append([]string{base}, elem...)...)
	case len(elem) == 0:
		return base
	}
	return strings.TrimRight(base, `\/`) + `\` + strings.Join(elem, `\`)
}

// CheckAncestors applies the ancestor rule (rule A in the package
// documentation) to every existing directory of an absolute, clean path, from
// the filesystem (on Windows, the volume) root down to the path itself. It
// only reads. Its error names the first directory that fails and why.
func CheckAncestors(name string) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return fmt.Errorf("providercli: %s is not an absolute, clean path", name)
	}
	volume := filepath.VolumeName(name)
	current := volume + string(filepath.Separator)
	var directories []string
	if runtime.GOOS == "windows" {
		directories = append(directories, current)
	}
	for _, component := range strings.Split(name[len(volume):], string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		directories = append(directories, current)
	}
	for _, directory := range directories {
		err := checkAncestor(directory)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("providercli: untrusted directory %s: %w", directory, err)
		}
	}
	return nil
}
