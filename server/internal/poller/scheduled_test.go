package poller

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type scheduledProvider struct {
	policy usage.PollPolicy
	read   func(context.Context) usage.UsageData
}

func (s scheduledProvider) Name() string                 { return "Synthetic" }
func (s scheduledProvider) PollPolicy() usage.PollPolicy { return s.policy }
func (s scheduledProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	return s.read(ctx), nil
}

func cadencePoller(t *testing.T, provider usage.Provider, clock *advanceClock, interval time.Duration, draw func(time.Duration, time.Duration) time.Duration) (*Poller, *providerState) {
	t.Helper()
	p := New(Options{Clock: clock, DrawDelay: draw})
	if err := p.Register(provider, true); err != nil {
		t.Fatal(err)
	}
	p.serviceCtx = t.Context()
	s, _ := p.enabledState(provider.Name())
	s.interval = interval
	return p, s.providerState
}

func assertNextDue(t *testing.T, s *providerState, want time.Time) {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.nextDue.Equal(want) {
		t.Fatalf("next due = %s, want %s", s.nextDue, want)
	}
}

func Test_Scheduled_window_is_drawn_from_each_attempts_completion(t *testing.T) {
	const low, high = 7 * time.Minute, 11 * time.Minute
	for _, tc := range []struct {
		name     string
		failure  *usage.FetchFailure
		cooldown time.Duration
		attempts int
	}{
		{name: "success", attempts: 1},
		{name: "HTTP 500", failure: &usage.FetchFailure{Kind: usage.FailureTransient, HTTPStatus: 500}, attempts: 1},
		{name: "connected timeout", failure: &usage.FetchFailure{Kind: usage.FailureTransient, Responded: true}, attempts: 1},
		{name: "unanswered DNS failures", failure: &usage.FetchFailure{Kind: usage.FailureTransient}, attempts: 3},
		{name: "short Retry-After", cooldown: time.Second, attempts: 1},
		{name: "long Retry-After", cooldown: 2 * high, attempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			calls := 0
			provider := scheduledProvider{policy: usage.PollPolicy{
				MinSpacing: time.Minute, MaxSpacing: high, ScheduledMin: low, ScheduledMax: high,
			}, read: func(context.Context) usage.UsageData {
				calls++
				done := clock.next(3 * time.Second)
				if tc.cooldown != 0 {
					return usage.UsageData{Error: strPtr("limited"), FetchFailure: &usage.FetchFailure{
						Kind: usage.FailureRateLimited, HTTPStatus: http.StatusTooManyRequests,
						Operation: usage.OperationUsage, RetryAfter: done.Add(tc.cooldown),
					}}
				}
				if tc.failure != nil {
					return usage.UsageData{Error: strPtr("failed"), FetchFailure: tc.failure}
				}
				return usage.UsageData{}
			}}
			draws := [...]time.Duration{low, high, (low + high) / 2}
			p, s := cadencePoller(t, provider, clock, time.Second, func(minimum, maximum time.Duration) time.Duration {
				if minimum != low || maximum != high {
					t.Error("draw uses the wrong policy bounds")
				}
				return draws[calls-1]
			})
			for n := range tc.attempts {
				p.dispatchDue(p.enabledStates())
				settle(p)
				if calls != n+1 {
					t.Fatalf("attempts = %d, want %d", calls, n+1)
				}
				delay := max(draws[n], tc.cooldown)
				assertNextDue(t, s, clock.Now().Add(delay))
				if n+1 < tc.attempts {
					clock.next(delay - time.Nanosecond)
					p.dispatchDue(p.enabledStates())
					settle(p)
					if calls != n+1 {
						t.Fatal("scheduled fetch ran before its draw elapsed")
					}
					clock.next(time.Nanosecond)
				}
			}
		})
	}
}

func Test_Scheduled_interval_precedence_and_legacy_retry(t *testing.T) {
	const low, high, midpoint = 7 * time.Minute, 11 * time.Minute, 9 * time.Minute
	for _, tc := range []struct {
		name             string
		minimum, maximum time.Duration
		interval, want   time.Duration
		wantDraw         bool
	}{
		{name: "below window", minimum: low, maximum: high, interval: time.Minute, want: midpoint, wantDraw: true},
		{name: "within window", minimum: low, maximum: high, interval: high - time.Second, want: midpoint, wantDraw: true},
		{name: "equal to upper bound", minimum: low, maximum: high, interval: high, want: midpoint, wantDraw: true},
		{name: "above window", minimum: low, maximum: high, interval: high + time.Second, want: high + time.Second},
		{name: "fixed window", minimum: low, maximum: low, interval: time.Minute, want: low},
		{name: "legacy transient retry", interval: time.Minute, want: 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			provider := scheduledProvider{policy: usage.PollPolicy{
				MinSpacing: time.Minute, MaxSpacing: high, ScheduledMin: tc.minimum, ScheduledMax: tc.maximum,
			}, read: func(context.Context) usage.UsageData {
				return usage.UsageData{Error: strPtr("offline"), FetchFailure: &usage.FetchFailure{Kind: usage.FailureTransient}}
			}}
			drew := false
			p, s := cadencePoller(t, provider, clock, tc.interval, func(time.Duration, time.Duration) time.Duration {
				drew = true
				return midpoint
			})
			p.dispatchDue(p.enabledStates())
			settle(p)
			assertNextDue(t, s, clock.Now().Add(tc.want))
			if drew != tc.wantDraw {
				t.Errorf("used draw = %v, want %v", drew, tc.wantDraw)
			}
		})
	}
}

func Test_Scheduled_only_timer_marks_fetches_and_explicit_reads_reschedule(t *testing.T) {
	const window, spacing = 7 * time.Minute, time.Minute
	clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
	var marks []bool
	provider := scheduledProvider{policy: usage.PollPolicy{
		MinSpacing: spacing, ScheduledMin: window, ScheduledMax: window,
	}, read: func(ctx context.Context) usage.UsageData {
		marks = append(marks, usage.IsScheduledFetch(ctx))
		clock.next(3 * time.Second)
		return usage.UsageData{}
	}}
	p, s := cadencePoller(t, provider, clock, time.Second, nil)
	for i, step := range []struct {
		name string
		run  func()
	}{
		{name: "timer", run: func() { p.dispatchDue(p.enabledStates()); settle(p) }},
		{name: "manual refresh", run: func() {
			if _, err := p.RequestRefresh(); err != nil {
				t.Fatal(err)
			}
			settle(p)
		}},
		{name: "credential update", run: func() {
			if _, _, err := p.UpdateCredentials(t.Context(), provider.Name(), func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "direct read", run: func() { pollProvider(t, p, provider.Name()) }},
	} {
		clock.next(spacing)
		step.run()
		assertNextDue(t, s, clock.Now().Add(window))
		if len(marks) != i+1 || marks[i] != (i == 0) {
			t.Fatalf("%s: scheduled marks across reads = %v", step.name, marks)
		}
	}
}
