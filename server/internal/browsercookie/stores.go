package browsercookie

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

// Engine is the cookie database format of a browser profile.
type Engine int

const (
	Firefox Engine = iota + 1
	// Chromium cookies are detected but never decrypted.
	Chromium
)

// Store is one browser profile's cookie database.
type Store struct {
	Name   string
	Path   string
	Engine Engine
}

// Stores lists the cookie databases of the Firefox and Chromium profiles on
// this machine, then those of Windows profiles reachable from WSL with a
// " (Windows)" name suffix.
func Stores(e winprofile.Environment) []Store {
	config := e.Env("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(e.Home, ".config")
	}
	var firefox []string
	var chromeRoots []string
	switch e.GOOS {
	case "windows":
		roaming, local := e.Env("APPDATA"), e.Env("LOCALAPPDATA")
		if roaming == "" {
			roaming = filepath.Join(e.Home, "AppData", "Roaming")
		}
		if local == "" {
			local = filepath.Join(e.Home, "AppData", "Local")
		}
		firefox = []string{filepath.Join(roaming, "Mozilla", "Firefox")}
		chromeRoots = windowsChromeRoots(local)
	case "darwin":
		base := filepath.Join(e.Home, "Library", "Application Support")
		firefox = []string{filepath.Join(base, "Firefox")}
		chromeRoots = []string{filepath.Join(base, "Google", "Chrome"), filepath.Join(base, "Microsoft Edge"), filepath.Join(base, "BraveSoftware", "Brave-Browser"), filepath.Join(base, "Chromium")}
	default:
		firefox = []string{filepath.Join(e.Home, ".mozilla", "firefox"), filepath.Join(config, "mozilla", "firefox"), filepath.Join(e.Home, "snap", "firefox", "common", ".mozilla", "firefox"), filepath.Join(e.Home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox")}
		chromeRoots = []string{filepath.Join(config, "google-chrome"), filepath.Join(config, "microsoft-edge"), filepath.Join(config, "BraveSoftware", "Brave-Browser"), filepath.Join(config, "chromium")}
	}
	result := profileStores(firefox, chromeRoots, "")
	for _, home := range e.WindowsProfiles() {
		result = append(result, profileStores([]string{filepath.Join(home, "AppData", "Roaming", "Mozilla", "Firefox")}, windowsChromeRoots(filepath.Join(home, "AppData", "Local")), " (Windows)")...)
	}
	return result
}

func windowsChromeRoots(local string) []string {
	return []string{filepath.Join(local, "Google", "Chrome", "User Data"), filepath.Join(local, "Microsoft", "Edge", "User Data"), filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data"), filepath.Join(local, "Chromium", "User Data")}
}

func profileStores(firefox, chrome []string, suffix string) []Store {
	var result []Store
	for _, root := range firefox {
		for _, profile := range FirefoxProfiles(root) {
			result = append(result, Store{Name: "Firefox" + suffix, Path: filepath.Join(profile, "cookies.sqlite"), Engine: Firefox})
		}
	}
	for index, root := range chrome {
		for _, profile := range ChromiumProfiles(root) {
			path := filepath.Join(profile, "Network", "Cookies")
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				path = filepath.Join(profile, "Cookies")
			}
			result = append(result, Store{Name: []string{"Chrome", "Edge", "Brave", "Chromium"}[index] + suffix, Path: path, Engine: Chromium})
		}
	}
	return result
}

// Stamp identifies one version of a file so callers can skip rereading an
// unchanged cookie database.
type Stamp struct {
	size     int64
	modified time.Time
}

// StampOf returns the zero Stamp for a missing or unreadable file.
func StampOf(path string) Stamp {
	info, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{info.Size(), info.ModTime()}
}
