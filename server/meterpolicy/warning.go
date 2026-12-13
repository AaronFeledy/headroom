// Package meterpolicy shares warning hysteresis between the server and legacy CLI fallback.
package meterpolicy

// WarningLevel returns 0 (normal) through 3 (critical).
func WarningLevel(used float64, paced bool, pressure float64, previous int) int {
	thresholds := [...]struct{ enter, exit, cap, release, fallback, clear float64 }{
		{},
		{.10, .08, 95, 94, 50, 45},
		{.25, .20, 99, 98, 75, 70},
		{.50, .40, 100, 99.5, 90, 85},
	}
	for i := 3; i > 0; i-- {
		t := thresholds[i]
		if previous >= i {
			t.enter, t.cap, t.fallback = t.exit, t.release, t.clear
		}
		if paced && (pressure >= t.enter-1e-9 || used >= t.cap) || !paced && used >= t.fallback {
			return i
		}
	}
	return 0
}
