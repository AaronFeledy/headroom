package poller

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type fetchLock struct {
	sem chan struct{}
}

func newFetchLock() fetchLock {
	return fetchLock{sem: make(chan struct{}, 1)}
}

func (l fetchLock) Lock() {
	l.sem <- struct{}{}
}

func (l fetchLock) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l fetchLock) TryLock() bool {
	select {
	case l.sem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l fetchLock) Unlock() {
	<-l.sem
}

type rateLimitedRecord struct {
	until time.Time
	entry Entry
}

type providerState struct {
	name         string
	providerType string
	account      *usage.Account
	provider     usage.Provider
	owner        *Poller

	// The owner lock guards enabled and generation.
	enabled    bool
	generation uint64

	fetchMu                fetchLock
	lookInFlight           bool // guarded by owner.mu
	fetchInFlight          bool // guarded by owner.mu
	mu                     sync.RWMutex
	entry                  Entry
	hasEntry               bool
	lastGood               usage.UsageData
	hasLastGood            bool
	interval               time.Duration
	policy                 usage.PollPolicy
	spacing                time.Duration
	idle                   time.Duration
	cleanStreak            int
	lastReading            reading
	hasReading             bool
	nextDue                time.Time
	rateUntil              time.Time
	attemptAt              time.Time
	responseAt             time.Time
	transientRetries       int
	rateDelay              time.Duration
	authFailureStreak      int
	authFailureEpoch       string
	rateLimitedEpochs      map[string]rateLimitedRecord
	wokenEpoch             string
	probing                bool
	lastCredProbeAt        time.Time
	lastSlowCredProbeAt    time.Time
	lastInteractiveProbeAt time.Time
	lastWakeAt             time.Time
}

type enabledSnapshot struct {
	*providerState
	generation uint64
}

type reservation uint8

const (
	reservationStale reservation = iota
	reservationBusy
	reservationGranted
)

func (s enabledSnapshot) currentLocked() bool {
	return s.enabled && s.generation == s.providerState.generation
}

// A blocking fetch-lock acquisition must precede the poller lock. Callers
// already holding the poller lock may only try the fetch lock.
func (s enabledSnapshot) reserve() bool {
	s.fetchMu.Lock()
	s.owner.mu.Lock()
	result := s.validateReservationLocked()
	s.owner.mu.Unlock()
	return result == reservationGranted
}

func (s enabledSnapshot) reserveContext(ctx context.Context) (bool, error) {
	if err := s.fetchMu.LockContext(ctx); err != nil {
		return false, err
	}
	s.owner.mu.Lock()
	result := s.validateReservationLocked()
	s.owner.mu.Unlock()
	return result == reservationGranted, nil
}

func (s enabledSnapshot) tryReserveLocked() reservation {
	if !s.fetchMu.TryLock() {
		if s.currentLocked() {
			return reservationBusy
		}
		return reservationStale
	}
	return s.validateReservationLocked()
}

func (s enabledSnapshot) validateReservationLocked() reservation {
	if s.currentLocked() {
		s.fetchInFlight = true
		return reservationGranted
	}
	s.releaseLocked()
	return reservationStale
}

func (s enabledSnapshot) poll(ctx context.Context) (Entry, bool) {
	if s.owner.beforeReserve != nil {
		s.owner.beforeReserve()
	}
	if !s.reserve() {
		return Entry{}, false
	}
	return s.complete(ctx), true
}

func (s enabledSnapshot) complete(ctx context.Context) Entry {
	entry, fetched := s.pollAndRelease(ctx, s.owner.clock.Now)
	if fetched {
		s.owner.notifyAfterPoll(s, entry)
	}
	return entry
}

func (p *Poller) PollAll(ctx context.Context) []Entry {
	states := p.enabledStates()
	entries := make([]Entry, len(states))
	admitted := make([]bool, len(states))
	var wg sync.WaitGroup
	var busy []int
	for i, state := range states {
		if p.beforeReserve != nil {
			p.beforeReserve()
		}
		p.mu.Lock()
		result := state.tryReserveLocked()
		p.mu.Unlock()
		switch result {
		case reservationBusy:
			busy = append(busy, i)
			continue
		case reservationStale:
			continue
		case reservationGranted:
			admitted[i] = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries[i] = state.complete(ctx)
		}()
	}
	for _, i := range busy {
		entries[i], admitted[i] = states[i].poll(ctx)
	}
	wg.Wait()
	out := entries[:0]
	for i, entry := range entries {
		if admitted[i] {
			out = append(out, entry)
		}
	}
	sortEntries(out)
	return out
}

func (p *Poller) PollProvider(ctx context.Context, name string) (Entry, bool, error) {
	state, ok := p.enabledState(name)
	if !ok {
		return Entry{}, false, nil
	}
	entry, admitted := state.poll(ctx)
	return entry, admitted, nil
}

// pollAndRelease releases the fetch lock before an observer can start another
// poll for the same provider. The deferred release still covers a panic.
// fetched is false when the provider was not contacted, so callers must not
// treat the returned cached reading as a fresh observation.
func (s enabledSnapshot) pollAndRelease(ctx context.Context, now func() time.Time) (Entry, bool) {
	defer s.release()
	entry, fetched := s.pollLocked(ctx, now)
	if fetched {
		s.owner.rememberPresence(entry.Data)
	}
	return entry, fetched
}

func (s *providerState) pollLocked(ctx context.Context, now func() time.Time) (Entry, bool) {
	current := now()
	s.mu.RLock()
	rateUntil := s.rateUntil
	spaced := s.insideSpacingWindow(current)
	entry := copyEntry(s.entry)
	s.mu.RUnlock()
	if !rateUntil.IsZero() && current.Before(rateUntil) {
		return entry, false
	}
	if spaced {
		// Spacing is not a rate-limit cooldown: only the next due time moves.
		s.mu.Lock()
		if until := s.responseAt.Add(s.spacing); s.nextDue.Before(until) {
			s.nextDue = until
		}
		s.mu.Unlock()
		return entry, false
	}
	if probe, ok := s.provider.(usage.CredentialEpochProbe); ok {
		s.mu.Lock()
		s.pruneRateLimitedEpochs(current)
		hasLimited := len(s.rateLimitedEpochs) > 0
		s.mu.Unlock()
		if hasLimited {
			if peek := probe.PeekCredentialEpoch(ctx, true); peek != nil && *peek != "" {
				s.mu.Lock()
				s.pruneRateLimitedEpochs(current)
				if rec, limited := s.rateLimitedEpochs[*peek]; limited {
					if rec.until.After(s.rateUntil) {
						s.rateUntil = rec.until
					}
					if s.nextDue.Before(rec.until) {
						s.nextDue = rec.until
					}
					s.entry = copyEntry(rec.entry)
					s.hasEntry = true
					s.wokenEpoch = ""
					s.authFailureStreak = 0
					s.authFailureEpoch = ""
					entry = copyEntry(s.entry)
					s.mu.Unlock()
					return entry, false
				}
				s.mu.Unlock()
			}
		}
	}

	data, err := fetchProvider(ctx, s.name, s.provider)

	s.mu.Lock()
	completed := now().UTC()
	failure := data.FetchFailure
	if failure == nil {
		var typed *usage.FetchFailure
		if errors.As(err, &typed) {
			failure = typed
		}
	}
	var kind *usage.FailureKind
	if err != nil || data.Error != nil {
		value := usage.FailureOther
		if failure != nil {
			value = failure.Kind
		} else if err == nil && data.NeedsReauth {
			value = usage.FailureAuth
		}
		kind = &value
	}
	entry = Entry{Data: s.normalize(data, err), FetchedAt: completed}
	// Presence uses this reading's evidence plus the memory, never disk IO.
	entry.Data.AccountPresence = s.accountPresence(entry.Data)
	entry.Data.CredentialEpoch = copyString(data.CredentialEpoch)
	entry.Data.FetchStatus = &usage.FetchStatus{FetchedAt: completed.Format(time.RFC3339Nano), FailureKind: kind, CredentialEpoch: copyString(data.CredentialEpoch)}
	if kind != nil && failure == nil {
		failure = &usage.FetchFailure{Kind: *kind}
	}
	entry.Data.FetchFailure = copyFetchFailure(failure)
	// Distinguish an upstream reply from a transport failure that never
	// reached the provider.
	responded := err == nil && entry.Data.Error == nil
	if failure != nil && (failure.HTTPStatus != 0 || failure.Responded) {
		responded = true
	}
	if responded {
		s.responseAt = completed
	}
	success := entry.Data.Error == nil
	s.learnSpacing(success, failure)
	if success {
		s.recordReading(entry.Data)
	} else {
		s.idle = 0
	}
	s.schedule(ctx, entry, failure, responded)
	entry.Data.FetchStatus.Diagnostics = s.diagnostics(entry, failure)
	if !success && entry.Data.CredentialEpoch != nil && s.rateUntil.After(completed) {
		s.rememberRateLimitedEpoch(*entry.Data.CredentialEpoch, s.rateUntil, entry, completed)
	}
	s.entry = copyEntry(entry)
	s.hasEntry = true
	s.mu.Unlock()
	s.logAttempt(ctx, entry, failure)
	return copyEntry(entry), true
}
