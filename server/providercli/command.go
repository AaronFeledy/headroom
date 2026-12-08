package providercli

import (
	"regexp"
	"strings"
)

const (
	// maxSignInCommand is the longest command the desktop shows.
	maxSignInCommand = 200
	noUpdatePrefix   = "AGY_CLI_DISABLE_AUTO_UPDATE=true "
)

var plainWindowsPath = regexp.MustCompile(`^[A-Za-z0-9_.:\\-]+$`)

// SignInCommand returns the command that starts a copy at path for sign-in,
// for a server that is not a managed install. On Unix it disables agy's
// auto-update unless that would exceed 200 characters; on Windows it is the
// bare path when that needs no quoting, otherwise a PowerShell call.
func SignInCommand(goos, path string) string {
	if goos == "windows" {
		if plainWindowsPath.MatchString(path) {
			return path
		}
		return "& '" + strings.ReplaceAll(path, "'", "''") + "'"
	}
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	if len(noUpdatePrefix)+len(quoted) > maxSignInCommand {
		return quoted
	}
	return noUpdatePrefix + quoted
}
