package poller

import (
	"context"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

// UpdateCredentials serializes replacement and cache invalidation with every
// fetch, so an old in-flight attempt cannot republish after the replacement.
func (p *Poller) UpdateCredentials(ctx context.Context, name string, update func() error) (Entry, bool, error) {
	state, ok := p.enabledState(name)
	if !ok {
		return Entry{}, false, nil
	}
	if p.beforeReserve != nil {
		p.beforeReserve()
	}
	admitted, err := state.reserveContext(ctx)
	if err != nil {
		return Entry{}, true, err
	}
	if !admitted {
		return Entry{}, false, nil
	}
	var entry Entry
	fetched := false
	defer func() {
		state.release()
		if fetched {
			// Record after both the fetch lock and the provider lock are released.
			p.rememberPresence(entry.Data)
			p.notifyAfterPoll(state, entry)
		}
	}()
	if err := ctx.Err(); err != nil {
		return Entry{}, true, err
	}
	if err := update(); err != nil {
		return Entry{}, true, err
	}
	state.mu.Lock()
	message := "Credentials updated. Usage pending."
	pending := usage.UsageData{
		ProviderName:    state.name,
		ProviderType:    state.providerType,
		Account:         state.account.Clone(),
		Error:           &message,
		Auth:            usage.NewAuth(state.providerType, "signed_in", nil),
		AccountPresence: usage.PresencePresent,
	}
	state.entry = Entry{Data: pending}
	state.hasEntry = true
	state.lastGood = usage.UsageData{}
	state.hasLastGood = false
	state.mu.Unlock()
	entry, fetched = state.pollLocked(ctx, p.clock.Now)
	if !fetched {
		now := p.clock.Now()
		state.mu.Lock()
		var earliest time.Time
		if !state.rateUntil.IsZero() && now.Before(state.rateUntil) {
			earliest = state.rateUntil
		}
		if state.insideSpacingWindow(now) {
			if until := state.responseAt.Add(state.spacing); until.After(earliest) {
				earliest = until
			}
		}
		if !earliest.IsZero() && (state.nextDue.IsZero() || state.nextDue.After(earliest)) {
			state.nextDue = earliest
		}
		state.mu.Unlock()
	}
	return entry, true, nil
}
