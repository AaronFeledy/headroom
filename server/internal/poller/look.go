package poller

// RequestLook starts scheduled-class readings without joining a refresh round.
// It reports whether at least one opted-in provider reserved a fetch.
// The minimum-spacing floor uses the poller's clock, like the other gates.
func (p *Poller) RequestLook() bool {
	return p.dispatchLook(p.enabledStates())
}

func (p *Poller) dispatchLook(states []enabledSnapshot) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.serviceCtx == nil || p.serviceCtx.Err() != nil {
		return false
	}
	now := p.clock.Now()
	started := false
	for _, s := range states {
		if !s.policy.ReadsOnLook {
			continue
		}
		s.mu.RLock()
		eligible := (s.attemptAt.IsZero() || !now.Before(s.attemptAt.Add(s.policy.MinSpacing))) &&
			!s.insideSpacingWindow(now) && !now.Before(s.rateUntil)
		s.mu.RUnlock()
		if !eligible || s.tryReserveLocked() != reservationGranted {
			continue
		}
		s.lookInFlight = true
		p.launch(s, true)
		started = true
	}
	return started
}
