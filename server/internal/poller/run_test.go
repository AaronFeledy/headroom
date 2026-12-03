package poller

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Enable_runtime_registration_uses_running_interval(t *testing.T) {
	clock := &advanceClock{now: time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)}
	started := make(chan struct{})
	tick := make(chan time.Time)
	observed := make(chan Entry, 3)
	p := New(Options{Clock: clock, AfterPoll: func(_ string, entry Entry) { observed <- entry }, NewTicker: func(time.Duration) Ticker {
		close(started)
		return enableTicker{tick}
	}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx, time.Minute) }()
	enableAwait(t, started)
	provider := &sequenceProvider{name: "Codex", responses: []providerResult{{}}}
	if err := p.Register(provider, true); err != nil {
		t.Fatal(err)
	}
	tick <- clock.Now()
	first := enableAwait(t, observed)
	p.workers.Wait()
	clock.next(2 * time.Second)
	p.dispatchDue(p.enabledStates())
	p.workers.Wait()
	if got := provider.calls.Load(); got != 1 {
		t.Fatalf("late registration fetched %d times in two seconds, want 1", got)
	}
	clock.next(58 * time.Second)
	p.dispatchDue(p.enabledStates())
	second := enableAwait(t, observed)
	p.workers.Wait()
	if elapsed := second.FetchedAt.Sub(first.FetchedAt); elapsed != time.Minute || provider.calls.Load() != 2 {
		t.Fatalf("second fetch after %s, calls = %d", elapsed, provider.calls.Load())
	}
	cancel()
	if err := enableAwait(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type enableTicker struct{ tick <-chan time.Time }

func (t enableTicker) C() <-chan time.Time { return t.tick }
func (enableTicker) Stop()                 {}

func Test_Poller_Run_rejects_nonpositive_interval_polls_immediately_and_stops_on_context(t *testing.T) {
	// Given
	manual := newManualTicker()
	clock := &advanceClock{now: time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)}
	poller := New(Options{Clock: clock, NewTicker: func(time.Duration) Ticker { return manual }})
	provider := &sequenceProvider{name: "Claude", responses: []providerResult{
		{data: usage.UsageData{ProviderName: "Claude", Current: usage.UsageBucket{Utilization: 1}}},
		{data: usage.UsageData{ProviderName: "Claude", Current: usage.UsageBucket{Utilization: 2}}},
	}}
	if err := poller.Register(provider, true); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if err := poller.Run(context.Background(), 0); !errors.Is(err, ErrInvalidInterval) {
		t.Fatalf("Run zero interval err = %v, want ErrInvalidInterval", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	// When
	go func() { done <- poller.Run(ctx, time.Minute) }()
	for provider.calls.Load() == 0 {
		runtimeGosched()
	}
	state, _ := poller.enabledState("Claude")
	state.fetchMu.Lock()
	state.fetchMu.Unlock()
	manual.tick(clock.next(time.Minute))
	for provider.calls.Load() < 2 {
		runtimeGosched()
	}
	cancel()
	err := <-done

	// Then
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run err = %v, want context canceled", err)
	}
	if !manual.stopped.Load() {
		t.Fatal("ticker was not stopped")
	}
}

func Test_Poller_PollProvider_propagates_cancellation_to_hung_provider(t *testing.T) {
	// Given
	poller := New(Options{Clock: fixedClock{now: time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)}})
	provider := &cancelProvider{name: "Cursor", started: make(chan struct{})}
	if err := poller.Register(provider, true); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Entry, 1)

	// When
	go func() { entry, _, _ := poller.PollProvider(ctx, "cursor"); done <- entry }()
	<-provider.started
	cancel()
	entry := <-done

	// Then
	if entry.Data.Error == nil || *entry.Data.Error != "Provider fetch canceled." {
		t.Fatalf("entry = %+v", entry)
	}
}

func Test_Poller_Register_rejects_malformed_provider_registration(t *testing.T) {
	// Given
	poller := New(Options{})

	// When / Then
	if err := poller.Register(nil, true); !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("nil provider err = %v, want ErrInvalidProvider", err)
	}
	if err := poller.Register(&sequenceProvider{name: "   "}, true); !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("blank provider err = %v, want ErrInvalidProvider", err)
	}
	if err := poller.Register(&sequenceProvider{name: "Claude"}, true); err != nil {
		t.Fatalf("first register err = %v", err)
	}
	if err := poller.Register(&sequenceProvider{name: "claude"}, true); !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("duplicate provider err = %v, want ErrInvalidProvider", err)
	}
}

type deadlineProvider struct {
	name      string
	policy    usage.PollPolicy
	remaining chan time.Duration
}

func (p *deadlineProvider) Name() string { return p.name }

func (p *deadlineProvider) PollPolicy() usage.PollPolicy { return p.policy }

func (p *deadlineProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	deadline, _ := ctx.Deadline()
	p.remaining <- time.Until(deadline)
	return usage.UsageData{ProviderName: p.name}, nil
}

func Test_Poller_scheduled_fetch_honors_a_longer_policy_timeout_only(t *testing.T) {
	// Given a slow local-process provider and an ordinary one.
	slow := &deadlineProvider{name: "Antigravity", remaining: make(chan time.Duration, 1),
		policy: usage.PollPolicy{MinSpacing: 5 * time.Minute, FetchTimeout: 90 * time.Second}}
	plain := &deadlineProvider{name: "Other", remaining: make(chan time.Duration, 1)}
	p, _ := spacingPoller(t, slow, plain)

	// When
	if _, err := p.RequestRefresh(); err != nil {
		t.Fatal(err)
	}
	slowRemaining, plainRemaining := <-slow.remaining, <-plain.remaining
	p.workers.Wait()

	// Then
	if slowRemaining <= 60*time.Second || slowRemaining > 90*time.Second {
		t.Fatalf("slow provider fetch bound = %s, want about 90s", slowRemaining)
	}
	if plainRemaining <= 0 || plainRemaining > 30*time.Second {
		t.Fatalf("plain provider fetch bound = %s, want at most 30s", plainRemaining)
	}
}

type respondedFailureProvider struct {
	calls     atomic.Int32
	responded bool
}

func (p *respondedFailureProvider) Name() string { return "MuseCode" }

func (p *respondedFailureProvider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: 5 * time.Minute, MaxSpacing: 30 * time.Minute}
}

func (p *respondedFailureProvider) Fetch(context.Context) (usage.UsageData, error) {
	p.calls.Add(1)
	message := "CLI failed"
	return usage.UsageData{ProviderName: "MuseCode", Error: &message,
		FetchFailure: &usage.FetchFailure{Kind: usage.FailureOther, Responded: p.responded}}, nil
}

func Test_Poller_refresh_respects_spacing_after_a_responded_failure(t *testing.T) {
	for _, tt := range []struct {
		responded bool
		wantCalls int32
	}{{responded: true, wantCalls: 1}, {responded: false, wantCalls: 2}} {
		// Given a provider whose first attempt failed.
		provider := &respondedFailureProvider{responded: tt.responded}
		p, clock := spacingPoller(t, provider)
		if _, err := p.RequestRefresh(); err != nil {
			t.Fatal(err)
		}
		p.workers.Wait()

		// When a manual refresh arrives after the admission window but inside MinSpacing.
		clock.next(time.Minute)
		if _, err := p.RequestRefresh(); err != nil {
			t.Fatal(err)
		}
		p.workers.Wait()

		// Then
		if got := provider.calls.Load(); got != tt.wantCalls {
			t.Fatalf("responded=%v calls = %d, want %d", tt.responded, got, tt.wantCalls)
		}
	}
}
