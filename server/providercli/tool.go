package providercli

import "path/filepath"

// Tool describes one provider command-line tool. Obtain it from Lookup.
type Tool struct {
	ID, Command, Label, Publisher string
	// locations lists the installer locations checked before PATH.
	locations func(goos, home string, env func(string) string) []string
}

var antigravity = Tool{
	ID:        "antigravity",
	Command:   "agy",
	Label:     "Antigravity CLI",
	Publisher: "Google",
	locations: func(goos, home string, env func(string) string) []string {
		if goos == "windows" {
			if local := env("LOCALAPPDATA"); local != "" {
				return []string{filepath.Join(local, "agy", "bin", "agy.exe")}
			}
			return nil
		}
		fixed := []string{"/opt/homebrew/bin/agy", "/usr/local/bin/agy"}
		if home == "" {
			return fixed
		}
		return append([]string{filepath.Join(home, ".local", "bin", "agy")}, fixed...)
	},
}

// Lookup returns the descriptor for a provider ID. Only "antigravity" has one.
func Lookup(id string) (Tool, bool) {
	if id == antigravity.ID {
		return antigravity, true
	}
	return Tool{}, false
}
