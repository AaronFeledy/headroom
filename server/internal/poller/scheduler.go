package poller

import (
	"context"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	credentialProbeInterval            = 5 * time.Second
	slowCredentialProbeInterval        = time.Minute
	interactiveCredentialProbeInterval = 5 * time.Second
	credentialWakeFloor                = 15 * time.Second
	credentialProbeTimeout             = 2 * time.Second
	maxTrackedRateEpochs               = 16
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
	baseCtx := p.serviceCtx
	now := p.clock.Now()
	for _, s := range states {
		s.mu.RLock()
		due := !now.Before(s.nextDue) && !now.Before(s.rateUntil)
		s.mu.RUnlock()
		if due {
			if s.tryReserveLocked() == reservationGranted {
				p.launch(s, true)
			}
			continue
		}
		p.maybeStartBackgroundProbeLocked(s, baseCtx, now)
	}
}

func (p *Poller) RequestRefresh() (RefreshResult, error) {
	p.probeInteractiveCredentialChanges()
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
	s.fetchInFlight = false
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
	epoch := ""
	if entry.Data.CredentialEpoch != nil {
		epoch = *entry.Data.CredentialEpoch
	}
	if success {
		s.transientRetries = 0
		s.wokenEpoch = ""
	} else if epoch != "" && epoch == s.wokenEpoch {
		s.wokenEpoch = ""
	}
	_, probeable := s.provider.(usage.CredentialEpochProbe)
	if failure != nil && failure.Kind == usage.FailureAuth &&
		(failure.HTTPStatus == http.StatusUnauthorized || failure.HTTPStatus == http.StatusForbidden) &&
		epoch != "" && (s.hasPolicy() || probeable) {
		// 403 does not auto-refresh, so a new epoch means an external credential
		// change. 401 may rotate the token on each attempt, so consecutive 401s
		// keep stepping up rather than resetting the streak to 1.
		if failure.HTTPStatus == http.StatusForbidden && s.authFailureEpoch != "" && s.authFailureEpoch != epoch {
			s.authFailureStreak = 1
		} else {
			s.authFailureStreak++
		}
		s.authFailureEpoch = epoch
		if authDelay := authBackoffDelay(max(s.interval, s.spacing), max(s.policy.MaxSpacing, maxAuthBackoff), s.authFailureStreak); authDelay > 0 {
			delay = max(delay, authDelay)
		}
	} else {
		s.authFailureStreak = 0
		s.authFailureEpoch = ""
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

func (p *Poller) maybeStartBackgroundProbeLocked(s enabledSnapshot, baseCtx context.Context, now time.Time) {
	probe, ok := s.provider.(usage.CredentialEpochProbe)
	if !ok || !s.currentLocked() || s.fetchInFlight {
		return
	}
	s.mu.Lock()
	if s.probing {
		s.mu.Unlock()
		return
	}
	lastEpoch, remaining, waiting := s.waitingForCredentialChangeLocked(now)
	if !waiting {
		s.mu.Unlock()
		return
	}
	allowSlow := remaining > slowCredentialProbeInterval &&
		!s.attemptAt.IsZero() && !now.Before(s.attemptAt.Add(slowCredentialProbeInterval)) &&
		(s.lastSlowCredProbeAt.IsZero() || !now.Before(s.lastSlowCredProbeAt.Add(slowCredentialProbeInterval)))
	if !allowSlow && !s.lastCredProbeAt.IsZero() && now.Before(s.lastCredProbeAt.Add(credentialProbeInterval)) {
		s.mu.Unlock()
		return
	}
	s.probing = true
	s.lastCredProbeAt = now
	if allowSlow {
		s.lastSlowCredProbeAt = now
	}
	s.mu.Unlock()

	// Run off the scheduler goroutine so stalled filesystem I/O cannot delay
	// other providers or block poller shutdown.
	p.probes.Add(1)
	go p.runBackgroundProbe(s, baseCtx, probe, lastEpoch, allowSlow)
}

func (p *Poller) runBackgroundProbe(s enabledSnapshot, baseCtx context.Context, probe usage.CredentialEpochProbe, lastEpoch string, allowSlow bool) {
	defer p.probes.Done()
	defer func() {
		s.mu.Lock()
		s.probing = false
		s.mu.Unlock()
	}()
	probeCtx, cancel := context.WithTimeout(baseCtx, credentialProbeTimeout)
	newEpoch := probe.PeekCredentialEpoch(probeCtx, allowSlow)
	cancel()
	if newEpoch == nil || *newEpoch == "" || *newEpoch == lastEpoch {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.serviceCtx == nil || p.serviceCtx.Err() != nil || !s.currentLocked() || s.fetchInFlight {
		return
	}
	now := p.clock.Now()
	s.mu.Lock()
	woke := s.applyCredentialWakeLocked(now, lastEpoch, *newEpoch)
	s.mu.Unlock()
	if woke && s.tryReserveLocked() == reservationGranted {
		p.launch(s, true)
	}
}

func (p *Poller) probeInteractiveCredentialChanges() {
	p.mu.Lock()
	if p.serviceCtx == nil || p.serviceCtx.Err() != nil {
		p.mu.Unlock()
		return
	}
	baseCtx := p.serviceCtx
	now := p.clock.Now()
	type target struct {
		snap      enabledSnapshot
		probe     usage.CredentialEpochProbe
		lastEpoch string
	}
	var targets []target
	for _, s := range p.enabledStatesLocked() {
		probe, ok := s.provider.(usage.CredentialEpochProbe)
		if !ok || s.fetchInFlight {
			continue
		}
		s.mu.Lock()
		if s.probing {
			s.mu.Unlock()
			continue
		}
		lastEpoch, _, waiting := s.waitingForCredentialChangeLocked(now)
		if !waiting || (!s.lastInteractiveProbeAt.IsZero() && now.Before(s.lastInteractiveProbeAt.Add(interactiveCredentialProbeInterval))) {
			s.mu.Unlock()
			continue
		}
		s.probing = true
		s.lastInteractiveProbeAt = now
		s.mu.Unlock()
		targets = append(targets, target{snap: s, probe: probe, lastEpoch: lastEpoch})
	}
	p.mu.Unlock()

	for _, item := range targets {
		probeCtx, cancel := context.WithTimeout(baseCtx, credentialProbeTimeout)
		ch := make(chan *string, 1)
		p.probes.Add(1)
		go func(item target) {
			defer p.probes.Done()
			defer func() {
				item.snap.mu.Lock()
				item.snap.probing = false
				item.snap.mu.Unlock()
			}()
			ch <- item.probe.PeekCredentialEpoch(probeCtx, true)
		}(item)
		var newEpoch *string
		select {
		case newEpoch = <-ch:
		case <-probeCtx.Done():
		}
		cancel()
		if newEpoch == nil || *newEpoch == "" || *newEpoch == item.lastEpoch {
			continue
		}
		p.mu.Lock()
		if p.serviceCtx != nil && p.serviceCtx.Err() == nil && item.snap.currentLocked() && !item.snap.fetchInFlight {
			wakeNow := p.clock.Now()
			item.snap.mu.Lock()
			item.snap.applyCredentialWakeLocked(wakeNow, item.lastEpoch, *newEpoch)
			item.snap.mu.Unlock()
		}
		p.mu.Unlock()
	}
}

func (s *providerState) waitingForCredentialChangeLocked(now time.Time) (string, time.Duration, bool) {
	if !s.hasEntry || s.entry.Data.Error == nil ||
		s.entry.Data.CredentialEpoch == nil || *s.entry.Data.CredentialEpoch == "" {
		return "", 0, false
	}
	var until time.Time
	if now.Before(s.rateUntil) {
		until = s.rateUntil
	}
	if s.authFailureStreak > 0 && s.nextDue.After(until) {
		until = s.nextDue
	}
	if !now.Before(until) {
		return "", 0, false
	}
	if !s.lastWakeAt.IsZero() && now.Before(s.lastWakeAt.Add(credentialWakeFloor)) {
		return "", 0, false
	}
	return *s.entry.Data.CredentialEpoch, until.Sub(now), true
}

func (s *providerState) applyCredentialWakeLocked(now time.Time, lastEpoch, newEpoch string) bool {
	currentEpoch, _, waiting := s.waitingForCredentialChangeLocked(now)
	if !waiting || currentEpoch != lastEpoch {
		return false
	}
	s.pruneRateLimitedEpochs(now)
	if _, limited := s.rateLimitedEpochs[newEpoch]; limited {
		return false
	}
	if newEpoch == s.wokenEpoch {
		return false
	}
	s.wokenEpoch = newEpoch
	s.lastWakeAt = now
	s.rateUntil = time.Time{}
	s.rateDelay = 0
	s.authFailureStreak = 0
	s.authFailureEpoch = ""
	s.responseAt = time.Time{}
	if s.hasPolicy() {
		s.spacing = s.policy.MinSpacing
		s.cleanStreak = 0
	}
	s.nextDue = now
	return true
}

func (s *providerState) rememberRateLimitedEpoch(epoch string, until time.Time, entry Entry, now time.Time) {
	if epoch == "" || !until.After(now) {
		return
	}
	if s.rateLimitedEpochs == nil {
		s.rateLimitedEpochs = make(map[string]rateLimitedRecord)
	}
	s.pruneRateLimitedEpochs(now)
	if existing, ok := s.rateLimitedEpochs[epoch]; !ok || until.After(existing.until) {
		s.rateLimitedEpochs[epoch] = rateLimitedRecord{until: until, entry: copyEntry(entry)}
	}
	for len(s.rateLimitedEpochs) > maxTrackedRateEpochs {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.rateLimitedEpochs {
			if oldestKey == "" || v.until.Before(oldestTime) {
				oldestKey, oldestTime = k, v.until
			}
		}
		delete(s.rateLimitedEpochs, oldestKey)
	}
}

func (s *providerState) pruneRateLimitedEpochs(now time.Time) {
	for k, v := range s.rateLimitedEpochs {
		if !now.Before(v.until) {
			delete(s.rateLimitedEpochs, k)
		}
	}
}
