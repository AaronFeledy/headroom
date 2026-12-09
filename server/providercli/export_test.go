package providercli

import "testing"

// SetAfterPointerRead runs hook after each read of active.json until the test
// ends. Tests that use it must not run in parallel.
func SetAfterPointerRead(t testing.TB, hook func()) {
	t.Helper()
	previous := afterPointerRead
	afterPointerRead = hook
	t.Cleanup(func() { afterPointerRead = previous })
}
