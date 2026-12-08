//go:build !windows

package providerclitest

// protect is a no-op where modes alone describe a copy.
func protect(string) error { return nil }
