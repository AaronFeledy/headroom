package poller

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

var ErrRefreshUnavailable = errors.New("refresh unavailable")
var ErrRefreshRateLimited = errors.New("refresh rate limited")

type RefreshResult struct {
	Status            string `json:"status"`
	RetryAfterSeconds int    `json:"retry_after_seconds"`
}

func (p *Poller) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return invalidIntervalError{interval: interval.String()}
	}
	p.mu.Lock()
	if p.serviceCtx != nil {
		p.mu.Unlock()
		return ErrRefreshUnavailable
	}
	p.serviceCtx = ctx
	p.interval = interval
	for _, state := range p.providers {
		state.mu.Lock()
		state.interval = interval
		state.mu.Unlock()
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.serviceCtx = nil
		p.mu.Unlock()
		p.workers.Wait()
		p.observers.Wait()
	}()
	ticker := p.newTicker(min(interval, time.Second))
	defer ticker.Stop()
	p.dispatchDue(p.enabledStates())
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C():
			p.dispatchDue(p.enabledStates())
		}
	}
}

func (p *Poller) dispatchDue(states []enabledSnapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.serviceCtx == nil || p.serviceCtx.Err() != nil {
		return
	}
	now := p.clock.Now()
	for _, s := range states {
		s.mu.RLock()
		due := !now.Before(s.nextDue) && !now.Before(s.rateUntil)
		s.mu.RUnlock()
		if due && s.tryReserveLocked() == reservationGranted {
			p.launch(s, true)
		}
	}
}

func (p *Poller) RequestRefresh() (RefreshResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	states := p.enabledStatesLocked()
	if p.serviceCtx == nil || p.serviceCtx.Err() != nil || len(states) == 0 {
		return RefreshResult{}, ErrRefreshUnavailable
	}
	now := p.clock.Now()
	remaining := max(1, int(math.Ceil(p.refreshUntil.Sub(now).Seconds())))
	if len(p.round) > 0 {
		return RefreshResult{Status: "coalesced", RetryAfterSeconds: remaining}, nil
	}
	var earliestProvider time.Time
	for i, s := range states {
		s.mu.RLock()
		rateUntil := s.rateUntil
		s.mu.RUnlock()
		if i == 0 || rateUntil.Before(earliestProvider) {
			earliestProvider = rateUntil
		}
	}
	admissionAt := p.refreshUntil
	if earliestProvider.After(admissionAt) {
		admissionAt = earliestProvider
	}
	if now.Before(admissionAt) {
		return RefreshResult{RetryAfterSeconds: max(1, int(math.Ceil(admissionAt.Sub(now).Seconds())))}, ErrRefreshRateLimited
	}
	p.refreshUntil = now.Add(15 * time.Second)
	p.round = make(map[*providerState]bool)
	for _, s := range states {
		// A look owns its fetch independently, even if a refresh arrives mid-read.
		if s.lookInFlight {
			continue
		}
		s.mu.RLock()
		limited := now.Before(s.rateUntil)
		spaced := s.insideSpacingWindow(now)
		s.mu.RUnlock()
		// A spaced provider is skipped for this round without delaying others.
		if limited || spaced {
			continue
		}
		switch s.tryReserveLocked() {
		case reservationGranted:
			p.round[s.providerState] = true
			p.launch(s, false)
		case reservationBusy:
			p.round[s.providerState] = true
		case reservationStale:
		}
	}
	return RefreshResult{Status: "accepted", RetryAfterSeconds: 15}, nil
}

// The caller reserves fetchMu before spawning: no async worker queues behind it.
func (p *Poller) launch(s enabledSnapshot, scheduled bool) {
	ctx, cancel := context.WithTimeout(p.serviceCtx, max(30*time.Second, s.policy.FetchTimeout))
	if scheduled {
		ctx = usage.WithScheduledFetch(ctx)
	}
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		defer cancel()
		s.complete(ctx)
	}()
}

func (s enabledSnapshot) release() {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	s.releaseLocked()
}

func (s enabledSnapshot) releaseLocked() {
	p := s.owner
	s.fetchMu.Unlock()
	// A look owns its fetch outside any refresh round.
	if s.lookInFlight {
		s.lookInFlight = false
		return
	}
	if !p.round[s.providerState] {
		return
	}
	if s.currentLocked() || !s.enabled || p.serviceCtx == nil || p.serviceCtx.Err() != nil {
		delete(p.round, s.providerState)
		return
	}
	// A refresh joined an older generation's fetch (or an unvalidated
	// blocking reservation). Hand the round to the current generation.
	// If a blocking caller acquired the lock first, its release handles it.
	current := enabledSnapshot{s.providerState, s.providerState.generation}
	if current.tryReserveLocked() == reservationGranted {
		p.launch(current, false) // A refresh round stays manual-class.
	}
}

func (s *providerState) schedule(ctx context.Context, entry Entry, failure *usage.FetchFailure, responded bool) {
	now := entry.FetchedAt
	s.attemptAt = now
	success := entry.Data.Error == nil
	delay := s.scheduledDelay()
	drawnSchedule := s.policy.ScheduledMin > 0
	if success {
		s.transientRetries = 0
	}
	if failure != nil {
		switch failure.Kind {
		case usage.FailureTransient:
			if !drawnSchedule && !success && !errors.Is(ctx.Err(), context.Canceled) && s.transientRetries < 3 {
				retry := 10 * time.Second << s.transientRetries
				if responded && s.hasPolicy() {
					// A real response restarts adaptive spacing, so an earlier
					// transient retry would not be the real next attempt.
					delay = max(delay, retry)
				} else {
					delay = min(delay, retry)
				}
				s.transientRetries++
			}
		case usage.FailureRateLimited:
		case usage.FailureAuth, usage.FailureOther:
		}
	}
	if failure != nil && (failure.Kind == usage.FailureRateLimited || !failure.RetryAfter.IsZero() || failure.RateLimitFallback) {
		cooldown := max(0, failure.RetryAfter.Sub(now))
		// Zero or elapsed deadlines must not turn a 429 into a rapid retry loop.
		if cooldown == 0 || failure.RateLimitFallback {
			if s.hasPolicy() && usageRateLimited(failure) {
				// The poller owns adaptive spacing; the provider only reports
				// the bare upstream header now.
				cooldown = s.spacing
			} else {
				// Preserve the pre-adaptive backoff: its floor was the provider's
				// minimum spacing, never the idle delay.
				base := max(s.interval, s.spacing)
				s.rateDelay = min(max(base, 5*time.Minute), max(max(base, time.Minute), s.rateDelay*2))
				cooldown = max(cooldown, s.rateDelay)
			}
		}
		if until := now.Add(cooldown); until.After(s.rateUntil) {
			s.rateUntil = until
		}
		if drawnSchedule || s.hasPolicy() || success {
			delay = max(delay, cooldown)
		} else {
			switch failure.Kind {
			case usage.FailureRateLimited:
				delay = cooldown
			case usage.FailureTransient, usage.FailureAuth, usage.FailureOther:
				delay = max(delay, cooldown)
			}
		}
	} else if failure == nil || success {
		s.rateDelay = 0
	}
	if drawnSchedule {
		delay = max(delay, s.rateUntil.Sub(now))
	}
	s.nextDue = now.Add(delay)
}
