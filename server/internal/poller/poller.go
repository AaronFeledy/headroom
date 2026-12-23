package poller

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/presence"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type Entry struct {
	Data      usage.UsageData
	FetchedAt time.Time
}

type Options struct {
	Logger    *slog.Logger
	Clock     Clock
	NewTicker func(time.Duration) Ticker
	// DrawDelay selects a delay within the inclusive bounds. Called concurrently
	// for different providers. Nil uses a uniform draw.
	DrawDelay func(minimum, maximum time.Duration) time.Duration
	// Presence remembers providers that proved they have an account. Nil
	// leaves every row with the evidence in its own reading only.
	Presence *presence.Store
	// AfterPoll observes a completed fetch after its fetch lock is released.
	AfterPoll func(string, Entry)
}

type Poller struct {
	logger         *slog.Logger
	clock          Clock
	newTicker      func(time.Duration) Ticker
	drawDelay      func(time.Duration, time.Duration) time.Duration
	mu             sync.RWMutex
	providers      map[string]*providerState
	presence       *presence.Store
	afterPoll      func(string, Entry)
	serviceCtx     context.Context
	interval       time.Duration
	refreshUntil   time.Time
	round          map[*providerState]bool
	workers        sync.WaitGroup
	observers      sync.WaitGroup
	probes         sync.WaitGroup
	beforeReserve  func()
	launchObserver func(func())
}

func New(opts Options) *Poller {
	clock := opts.Clock
	if clock == nil {
		clock = realClock{}
	}
	newTicker := opts.NewTicker
	if newTicker == nil {
		newTicker = newRealTicker
	}
	drawDelay := opts.DrawDelay
	if drawDelay == nil {
		drawDelay = func(minimum, maximum time.Duration) time.Duration {
			return minimum + rand.N(maximum-minimum+1)
		}
	}
	return &Poller{logger: opts.Logger, clock: clock, newTicker: newTicker, drawDelay: drawDelay, presence: opts.Presence, afterPoll: opts.AfterPoll, providers: map[string]*providerState{}}
}

func (p *Poller) Register(provider usage.Provider, enabled bool) error {
	if provider == nil {
		return invalidProviderError{reason: "nil provider"}
	}
	name := strings.TrimSpace(provider.Name())
	if name == "" {
		return invalidProviderError{reason: "blank provider name"}
	}
	key := providerKey(name)
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.providers[key]; exists {
		return invalidProviderError{reason: "duplicate provider " + name}
	}
	providerType := name
	var account *usage.Account
	if ap, ok := provider.(usage.AccountProvider); ok {
		providerType = strings.TrimSpace(ap.ProviderType())
		if providerType == "" {
			providerType = name
		}
		account = ap.Account().Clone()
	}
	state := &providerState{name: name, providerType: providerType, account: account, provider: provider, enabled: enabled, owner: p, interval: p.interval, fetchMu: newFetchLock()}
	state.policy = providerPolicy(provider)
	state.spacing = state.policy.MinSpacing
	p.providers[key] = state
	return nil
}

// SetAfterPoll installs the post-poll observer. Install it before Run so a
// completed poll never races its replacement. The observer runs in its own
// goroutine with the fetch lock already released.
func (p *Poller) SetAfterPoll(observer func(string, Entry)) {
	p.mu.Lock()
	p.afterPoll = observer
	p.mu.Unlock()
}

func (p *Poller) notifyAfterPoll(state enabledSnapshot, entry Entry) {
	p.mu.RLock()
	observer := p.afterPoll
	admitted := state.currentLocked()
	p.mu.RUnlock()
	if observer == nil || !admitted {
		return
	}
	reading := copyEntry(entry)
	// The check at delivery is the announcement boundary: a toggle while the
	// delivery was queued supersedes the reading.
	deliver := func() {
		p.mu.RLock()
		current := state.currentLocked()
		p.mu.RUnlock()
		if current {
			observer(state.name, reading)
		}
	}
	if p.launchObserver != nil {
		p.launchObserver(deliver)
		return
	}
	p.observers.Add(1)
	go func() {
		defer p.observers.Done()
		deliver()
	}()
}

func (p *Poller) Snapshot() []Entry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	states := p.enabledStatesLocked()
	entries := make([]Entry, 0, len(states))
	for _, state := range states {
		state.mu.RLock()
		if state.hasEntry {
			entries = append(entries, copyEntry(state.entry))
		}
		state.mu.RUnlock()
	}
	sortEntries(entries)
	return entries
}

func (p *Poller) Get(name string) (Entry, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	state, ok := p.enabledStateLocked(name)
	if !ok {
		return Entry{}, false
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	if !state.hasEntry {
		return Entry{}, false
	}
	return copyEntry(state.entry), true
}

func (p *Poller) enabledState(name string) (enabledSnapshot, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.enabledStateLocked(name)
}

func (p *Poller) enabledStateLocked(name string) (enabledSnapshot, bool) {
	state, ok := p.providers[providerKey(name)]
	if !ok || !state.enabled {
		return enabledSnapshot{}, false
	}
	return enabledSnapshot{state, state.generation}, true
}

func (p *Poller) enabledStates() []enabledSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.enabledStatesLocked()
}

func (p *Poller) enabledStatesLocked() []enabledSnapshot {
	states := make([]enabledSnapshot, 0, len(p.providers))
	for _, state := range p.providers {
		if state.enabled {
			states = append(states, enabledSnapshot{state, state.generation})
		}
	}
	sort.Slice(states, func(i int, j int) bool {
		return strings.ToLower(states[i].name) < strings.ToLower(states[j].name)
	})
	return states
}

func (p *Poller) Enabled(name string) bool {
	_, enabled := p.enabledState(name)
	return enabled
}

func (p *Poller) EnabledNames() []string {
	states := p.enabledStates()
	names := make([]string, 0, len(states))
	for _, state := range states {
		names = append(names, state.name)
	}
	return names
}

func (p *Poller) SetEnabled(name string, enabled bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.providers[providerKey(name)]
	if state == nil || state.enabled == enabled {
		return
	}
	state.enabled = enabled
	state.generation++
	delete(p.round, state)
	if enabled {
		now := p.clock.Now()
		state.mu.Lock()
		if !now.Before(state.nextDue) && !now.Before(state.rateUntil) && !state.insideSpacingWindow(now) {
			state.entry = Entry{}
			state.hasEntry = false
		}
		state.mu.Unlock()
	}
}

func fetchProvider(ctx context.Context, name string, provider usage.Provider) (data usage.UsageData, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			data = usage.UsageData{ProviderName: name}
			err = providerPanicError{}
		}
	}()
	return provider.Fetch(ctx)
}

func (s *providerState) stampIdentity(data *usage.UsageData) {
	data.ProviderType = s.providerType
	data.Account = s.account.Clone()
}

// accountPresence applies the evidence rule and the durable memory to one
// completed reading. The caller holds the provider lock; the memory lookup is
// in-memory only.
func (s *providerState) accountPresence(data usage.UsageData) string {
	if data.AccountEvidence() {
		return usage.PresencePresent
	}
	if s.owner.presence != nil && s.owner.presence.Present(data.RowKey()) {
		return usage.PresencePresent
	}
	return usage.PresenceAbsent
}

// rememberPresence durably records a row that proved it has an account. Extra
// account rows are already present by configuration, and the store never
// writes an unchanged row.
func (p *Poller) rememberPresence(data usage.UsageData) {
	if p.presence == nil || data.Account != nil || !data.AccountEvidence() {
		return
	}
	p.presence.Record(data.RowKey())
}

func providerKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// providerRank fixes the row order. Home Assistant sensors address rows by
// index, so a new provider is appended here and never sorted between others.
var providerRank = map[string]int{
	"claude": 0, "codex": 1, "cursor": 2, "grok": 3, "opencodego": 4, "musecode": 5, "antigravity": 6, "muse": 7,
}

func sortEntries(entries []Entry) {
	rank := func(entry Entry) int {
		if value, ok := providerRank[providerKey(entry.Data.ProviderName)]; ok {
			return value
		}
		return len(providerRank)
	}
	sort.SliceStable(entries, func(i int, j int) bool {
		iAccount := entries[i].Data.Account != nil
		jAccount := entries[j].Data.Account != nil
		if iAccount != jAccount {
			return !iAccount
		}
		if iRank, jRank := rank(entries[i]), rank(entries[j]); iRank != jRank {
			return iRank < jRank
		}
		return strings.ToLower(entries[i].Data.ProviderName) < strings.ToLower(entries[j].Data.ProviderName)
	})
}

type providerPanicError struct{}

func (providerPanicError) Error() string { return "provider panic" }
