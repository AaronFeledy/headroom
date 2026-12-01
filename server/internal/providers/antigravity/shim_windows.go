//go:build windows

package antigravity

// browserShim is Unix-only: Windows opens browsers through the shell, which a
// PATH entry cannot intercept.
func browserShim() (dir string, browser string, err error) { return "", "", nil }
