package poller

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/presence"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Enable_hides_disabled_provider_and_retains_only_a_not_due_reading(t *testing.T) {
	provider := &adaptiveProvider{name: "Muse", policy: usage.PollPolicy{MinSpacing: 5 * time.Minute},
		responses: []providerResult{
			{data: usage.UsageData{Auth: usage.NewAuth("Muse", "signed_in", nil)}},
			{data: usage.UsageData{Auth: usage.NewAuth("Muse", "signed_out", nil)}},
		}}
	p, clock, _ := recoveryPoller(t, provider)
	p.presence = presence.New(presence.Options{Dir: t.TempDir()})
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	p.SetEnabled("muse", false)
	if entries := p.Snapshot(); len(entries) != 0 {
		t.Fatalf("disabled snapshot = %v", entries)
	}
	if _, ok := p.Get("Muse"); ok {
		t.Fatal("disabled provider returned a cache entry")
	}
	if _, ok, err := p.PollProvider(t.Context(), "Muse"); ok || err != nil {
		t.Fatalf("disabled poll = %v, %v", ok, err)
	}
	if _, ok, err := p.UpdateCredentials(t.Context(), "Muse", func() error {
		t.Error("disabled provider accepted credentials")
		return nil
	}); ok || err != nil {
		t.Fatalf("disabled credentials = %v, %v", ok, err)
	}
	if _, err := p.RequestRefresh(); !errors.Is(err, ErrRefreshUnavailable) {
		t.Fatalf("disabled refresh = %v", err)
	}
	p.SetEnabled("Muse", true)
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	entry, ok := p.Get("Muse")
	if !ok || entry.Data.AccountPresence != usage.PresencePresent || provider.calls.Load() != 1 {
		t.Fatalf("retained reading = %+v, found %t, fetches %d", entry, ok, provider.calls.Load())
	}

	p.SetEnabled("Muse", false)
	clock.next(time.Hour)
	p.SetEnabled("Muse", true)
	if _, ok := p.Get("Muse"); ok {
		t.Fatal("due provider exposed its old reading")
	}
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	entry, ok = p.Get("Muse")
	if !ok || entry.Data.AccountPresence != usage.PresencePresent || provider.calls.Load() != 2 {
		t.Fatalf("new reading = %+v, found %t, fetches %d", entry, ok, provider.calls.Load())
	}
}

func Test_Enable_stale_dispatch_slice_after_off_and_on_fetches_nothing(t *testing.T) {
	provider := &sequenceProvider{name: "Muse", responses: []providerResult{{}}}
	p, _, _ := recoveryPoller(t, provider)
	stale := p.enabledStates()
	p.SetEnabled("Muse", false)
	p.dispatchDue(stale)
	p.workers.Wait()
	if _, err := p.RequestRefresh(); !errors.Is(err, ErrRefreshUnavailable) {
		t.Fatalf("disabled refresh = %v", err)
	}
	p.SetEnabled("Muse", true)
	p.dispatchDue(stale)
	p.workers.Wait()
	if got := provider.calls.Load(); got != 0 {
		t.Fatalf("stale dispatch fetched %d times", got)
	}
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	if got := provider.calls.Load(); got != 1 {
		t.Fatalf("fresh dispatch fetched %d times", got)
	}
}

func Test_Enable_parked_operations_do_not_admit_after_flip(t *testing.T) {
	for _, busy := range []bool{false, true} {
		name := "idle"
		if busy {
			name = "with fetch in progress"
		}
		t.Run(name, func(t *testing.T) {
			provider := newEnableBlockingProvider()
			p, _, _ := recoveryPoller(t, provider)
			observed := make(chan Entry, 2)
			p.launchObserver = func(deliver func()) { deliver() }
			p.SetAfterPoll(func(_ string, entry Entry) { observed <- entry })
			if busy {
				p.dispatchDue(p.enabledStates())
				enableAwait(t, provider.started)
			}
			parked, proceed := make(chan struct{}, 3), make(chan struct{})
			p.beforeReserve = func() {
				parked <- struct{}{}
				<-proceed
			}
			credentialResult, pollResult := make(chan bool, 1), make(chan bool, 1)
			allResult := make(chan []Entry, 1)
			go func() {
				_, ok, err := p.UpdateCredentials(t.Context(), "Muse", func() error {
					t.Error("stale credentials admitted")
					return nil
				})
				credentialResult <- ok || err != nil
			}()
			go func() {
				_, ok, err := p.PollProvider(t.Context(), "Muse")
				pollResult <- ok || err != nil
			}()
			go func() { allResult <- p.PollAll(t.Context()) }()
			for range 3 {
				enableAwait(t, parked)
			}
			p.SetEnabled("Muse", false)
			close(proceed)
			close(provider.release)
			if enableAwait(t, credentialResult) || enableAwait(t, pollResult) || len(enableAwait(t, allResult)) != 0 {
				t.Fatal("stale reservation returned a reading")
			}
			p.workers.Wait()
			want := int32(0)
			if busy {
				want = 1
			}
			if calls := provider.calls.Load(); calls != want {
				t.Fatalf("fetches = %d, want %d", calls, want)
			}
			if _, ok := p.Get("Muse"); ok {
				t.Fatal("disabled provider returned a reading")
			}
			select {
			case <-observed:
				t.Fatal("disabled generation reached the observer")
			default:
			}
		})
	}
}

func Test_Enable_stale_inflight_reading_is_cached_but_not_observed_after_off_and_on(t *testing.T) {
	provider := newEnableBlockingProvider()
	p, clock, _ := recoveryPoller(t, provider)
	observed := make(chan Entry, 2)
	p.launchObserver = func(deliver func()) { deliver() }
	p.SetAfterPoll(func(_ string, entry Entry) { observed <- entry })
	p.dispatchDue(p.enabledStates())
	enableAwait(t, provider.started)
	p.SetEnabled("Muse", false)
	p.SetEnabled("Muse", true)
	close(provider.release)
	p.workers.Wait()
	stale, ok := p.Get("Muse")
	if !ok || stale.Data.ProviderName != "Muse" {
		t.Fatalf("completed reading was discarded: %+v", stale)
	}
	clock.next(time.Hour)
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	got := enableAwait(t, observed)
	if !got.FetchedAt.After(stale.FetchedAt) || provider.calls.Load() != 2 {
		t.Fatalf("observer fetched at %v; stale attempt at %v; calls %d", got.FetchedAt, stale.FetchedAt, provider.calls.Load())
	}
	if len(observed) != 0 {
		t.Fatal("superseded fetch also reached the observer")
	}
}

func Test_Enable_queued_observer_delivery_is_dropped_after_off_and_on(t *testing.T) {
	provider := newEnableBlockingProvider()
	p, _, _ := recoveryPoller(t, provider)
	queued := make(chan func(), 1)
	p.launchObserver = func(deliver func()) { queued <- deliver }
	observed := make(chan Entry, 1)
	p.SetAfterPoll(func(_ string, entry Entry) { observed <- entry })
	p.dispatchDue(p.enabledStates())
	enableAwait(t, provider.started)
	close(provider.release)
	p.workers.Wait()
	deliver := enableAwait(t, queued)
	p.SetEnabled("Muse", false)
	p.SetEnabled("Muse", true)
	deliver()
	select {
	case <-observed:
		t.Fatal("a reading queued before the toggle reached the observer")
	default:
	}
}

func Test_Enable_PollAll_parked_before_reservation_fetches_nothing(t *testing.T) {
	provider := newEnableBlockingProvider()
	p, _, _ := recoveryPoller(t, provider)
	p.dispatchDue(p.enabledStates())
	enableAwait(t, provider.started)
	var reservations int
	waiting, proceed := make(chan struct{}), make(chan struct{})
	p.beforeReserve = func() {
		reservations++
		if reservations == 2 {
			close(waiting)
			<-proceed
		}
	}
	result := make(chan []Entry, 1)
	go func() { result <- p.PollAll(t.Context()) }()
	enableAwait(t, waiting)
	p.SetEnabled("Muse", false)
	p.SetEnabled("Muse", true)
	close(proceed)
	close(provider.release)
	if got := enableAwait(t, result); len(got) != 0 || provider.calls.Load() != 1 {
		t.Fatalf("stale blocking PollAll returned %d rows, %d total fetches", len(got), provider.calls.Load())
	}
	p.workers.Wait()
}

type enableBlockingProvider struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func newEnableBlockingProvider() *enableBlockingProvider {
	return &enableBlockingProvider{started: make(chan struct{}), release: make(chan struct{})}
}

func (*enableBlockingProvider) Name() string { return "Muse" }

func (p *enableBlockingProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	if p.calls.Add(1) == 1 {
		close(p.started)
	}
	select {
	case <-p.release:
		return usage.UsageData{ProviderName: p.Name()}, nil
	case <-ctx.Done():
		return usage.UsageData{}, ctx.Err()
	}
}

func enableAwait[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("operation did not complete")
		var zero T
		return zero
	}
}
