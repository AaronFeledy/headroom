package accountconfig

import (
	"runtime"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
)

func hasAutomaticReset(id string) bool {
	return id == resetauto.ProviderClaude || id == resetauto.ProviderCodex
}

// AutomaticResetGuard reads the store resolved by env without taking its lock.
func AutomaticResetGuard(env []string) func(string) error {
	store := resetauto.NewStore(config.ResetAutomationDirectory(runtime.GOOS, env))
	return func(id string) error {
		if !hasAutomaticReset(id) {
			return nil
		}
		pending, err := store.Pending(id)
		if err != nil {
			return ErrAutomaticResetUnverified
		}
		if pending {
			return ErrAutomaticResetArmed
		}
		return nil
	}
}
