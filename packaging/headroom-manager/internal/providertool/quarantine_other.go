//go:build !darwin && !windows

package providertool

// clearQuarantine has nothing to clear on this platform.
func clearQuarantine(string) error { return nil }
