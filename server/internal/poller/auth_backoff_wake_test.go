package poller

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type probeableProvider struct {
	adaptiveProvider
	probeMu         sync.Mutex
	peekEpoch       *string
	interactivePeek atomic.Int32
	backgroundPeek  atomic.Int32
	fetchStarted    chan struct{}
	fetchRelease    chan struct{}
	probeStarted    chan struct{}
	probeRelease    chan struct{}
}

func (p *probeableProvider) PeekCredentialEpoch(ctx context.Context, interactive bool) *string {
	if interactive {
		p.interactivePeek.Add(1)
	} else {
		p.backgroundPeek.Add(1)
	}
	p.probeMu.Lock()
	started, release := p.probeStarted, p.probeRelease
	if started != nil {
		p.probeStarted = nil
	}
	p.probeMu.Unlock()
	if started != nil {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return nil
		}
	}
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	if p.peekEpoch == nil {
		return nil
	}
	v := *p.peekEpoch
	return &v
}

func (p *probeableProvider) setPeekEpoch(epoch *string) {
	p.probeMu.Lock()
	p.peekEpoch = epoch
	p.probeMu.Unlock()
}

func (p *probeableProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	p.probeMu.Lock()
	started, release := p.fetchStarted, p.fetchRelease
	if started != nil {
		p.fetchStarted = nil
	}
	p.probeMu.Unlock()
	if started != nil {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return usage.UsageData{ProviderName: p.name}, ctx.Err()
		}
	}
	return p.adaptiveProvider.Fetch(ctx)
}

func httpAuthResult(status int, epoch *string) providerResult {
	return providerResult{data: usage.UsageData{
		Error:           strPtr("API error"),
		CredentialEpoch: epoch,
		FetchFailure:    &usage.FetchFailure{Kind: usage.FailureAuth, Operation: usage.OperationUsage, HTTPStatus: status},
	}}
}

func http403Result(epoch *string) providerResult {
	return httpAuthResult(http.StatusForbidden, epoch)
}

func http429Result(epoch *string, retryAfter time.Time) providerResult {
	return providerResult{data: usage.UsageData{
		Error:           strPtr("Rate limited. Will retry."),
		CredentialEpoch: epoch,
		FetchFailure:    &usage.FetchFailure{Kind: usage.FailureRateLimited, Operation: usage.OperationUsage, HTTPStatus: http.StatusTooManyRequests, RetryAfter: retryAfter},
	}}
}

func Test_Recovery_repeated_http_auth_failures_back_off_and_allow_manual_refresh(t *testing.T) {
	epochA := usage.CredentialEpoch("epoch-a")
	epochB := usage.CredentialEpoch("epoch-b")
	provider := &adaptiveProvider{
		name:   "Claude",
		policy: claudePolicy,
		responses: []providerResult{
			http403Result(epochA),
			http403Result(epochA),
			http403Result(epochA),
			http403Result(epochA),
			http403Result(epochA),
			http403Result(epochB),
		},
	}
	p, clock, _ := recoveryPoller(t, provider)

	// Consecutive 403s on the same credential step 3m -> 6m -> 12m -> 15m -> 15m.
	for i, wantDelay := range []time.Duration{3 * time.Minute, 6 * time.Minute, 12 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		p.dispatchDue(p.enabledStates())
		settle(p)
		if got := provider.calls.Load(); got != int32(i+1) {
			t.Fatalf("attempt %d: calls = %d", i+1, got)
		}
		entry, _ := p.Get("Claude")
		if delay := nextDelay(t, entry); delay != wantDelay {
			t.Fatalf("attempt %d: next delay = %s, want %s", i+1, delay, wantDelay)
		}
		if i < 4 {
			clock.next(wantDelay - time.Second)
			p.dispatchDue(p.enabledStates())
			settle(p)
			if got := provider.calls.Load(); got != int32(i+1) {
				t.Fatalf("attempt %d dispatched early", i+1)
			}
			clock.next(time.Second)
		}
	}

	// Manual refresh is NOT blocked by 403 backoff once past MinSpacing (3m).
	clock.next(3 * time.Minute)
	if result, err := p.RequestRefresh(); err != nil || result.Status != "accepted" {
		t.Fatalf("manual refresh during 403 backoff = %+v, %v", result, err)
	}
	settle(p)
	if got := provider.calls.Load(); got != 6 {
		t.Fatalf("manual refresh did not fetch: calls = %d", got)
	}
	// New epoch B on 403 reset the streak to 1 (3m delay).
	entry, _ := p.Get("Claude")
	if delay := nextDelay(t, entry); delay != 3*time.Minute {
		t.Fatalf("new epoch delay = %s, want 3m", delay)
	}
}

func Test_Recovery_repeated_401s_back_off_across_rotated_epochs_and_unpolicied_providers_keep_cadence(t *testing.T) {
	t.Run("policied 401 rotation still backs off", func(t *testing.T) {
		provider := &adaptiveProvider{
			name:   "Claude",
			policy: claudePolicy,
			responses: []providerResult{
				httpAuthResult(http.StatusUnauthorized, usage.CredentialEpoch("rot-1")),
				httpAuthResult(http.StatusUnauthorized, usage.CredentialEpoch("rot-2")),
				httpAuthResult(http.StatusUnauthorized, usage.CredentialEpoch("rot-3")),
			},
		}
		p, clock, _ := recoveryPoller(t, provider)
		for i, want := range []time.Duration{3 * time.Minute, 6 * time.Minute, 12 * time.Minute} {
			p.dispatchDue(p.enabledStates())
			settle(p)
			entry, _ := p.Get("Claude")
			if delay := nextDelay(t, entry); delay != want {
				t.Fatalf("401 attempt %d: delay = %s, want %s", i+1, delay, want)
			}
			clock.next(want)
		}
	})

	t.Run("non-policied provider without probe keeps normal cadence", func(t *testing.T) {
		epoch := usage.CredentialEpoch("cursor-a")
		provider := &sequenceProvider{name: "Cursor", responses: []providerResult{http403Result(epoch), http403Result(epoch)}}
		p, clock, _ := recoveryPoller(t, provider)
		for i := 0; i < 2; i++ {
			p.dispatchDue(p.enabledStates())
			settle(p)
			entry, _ := p.Get("Cursor")
			if delay := nextDelay(t, entry); delay != time.Minute {
				t.Fatalf("attempt %d: Cursor delay = %s, want 1m", i+1, delay)
			}
			clock.next(time.Minute)
		}
	})

	t.Run("short interval reaches auth backoff cap", func(t *testing.T) {
		if got := authBackoffDelay(10*time.Second, 15*time.Minute, 10); got != 15*time.Minute {
			t.Fatalf("short-interval backoff = %s, want 15m", got)
		}
	})
}

func Test_Recovery_new_local_credential_wakes_rate_limit_cooldown_safely(t *testing.T) {
	epochA := usage.CredentialEpoch("token-a")
	epochB := usage.CredentialEpoch("token-b")
	epochC := usage.CredentialEpoch("token-c")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	deadlineA := clock.Now().Add(time.Hour)
	deadlineB := clock.Now().Add(2 * time.Hour)
	provider.responses = []providerResult{
		http429Result(epochA, deadlineA),
		http429Result(epochB, deadlineB),
		{data: usage.UsageData{CredentialEpoch: epochC, Buckets: []usage.Bucket{{ID: "session", Utilization: 10}}}},
	}

	// 1. Token A gets a 1-hour 429.
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 1 {
		t.Fatalf("initial calls = %d", provider.calls.Load())
	}

	// Same token stays in cooldown; probes are throttled to credentialProbeInterval.
	clock.next(time.Second)
	p.dispatchDue(p.enabledStates())
	settle(p)
	clock.next(time.Second)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 1 || provider.backgroundPeek.Load() != 1 {
		t.Fatalf("same token woke or over-probed: calls=%d peeks=%d", provider.calls.Load(), provider.backgroundPeek.Load())
	}

	// 2. Token B appears on disk -> wakes after probe interval and tries token B once.
	provider.setPeekEpoch(epochB)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("token B did not wake: calls=%d", provider.calls.Load())
	}

	// Token B also got 429 -> stays quietly in cooldown on subsequent ticks.
	clock.next(credentialWakeFloor)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("token B looped after its own 429: calls=%d", provider.calls.Load())
	}

	// 3. Reverting to rate-limited token A before its Retry-After expires must NOT wake.
	provider.setPeekEpoch(epochA)
	clock.next(credentialWakeFloor)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("reverted rate-limited token A bypassed Retry-After: calls=%d", provider.calls.Load())
	}

	// 4. Brand-new token C wakes immediately on interactive RequestRefresh and succeeds.
	provider.setPeekEpoch(epochC)
	if result, err := p.RequestRefresh(); err != nil || result.Status != "accepted" {
		t.Fatalf("refresh with token C = %+v, %v", result, err)
	}
	settle(p)
	if provider.calls.Load() != 3 || provider.interactivePeek.Load() == 0 {
		t.Fatalf("interactive refresh did not wake token C: calls=%d interactivePeeks=%d", provider.calls.Load(), provider.interactivePeek.Load())
	}
	if entry, ok := p.Get("Claude"); !ok || entry.Data.Error != nil {
		t.Fatalf("token C did not recover: ok=%v entry=%+v", ok, entry)
	}
}

func Test_Recovery_restoring_limited_token_after_other_token_403_still_honors_retry_after(t *testing.T) {
	epochA := usage.CredentialEpoch("limit-a")
	epochB := usage.CredentialEpoch("fail-b")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	deadlineA := clock.Now().Add(time.Hour)
	provider.responses = []providerResult{
		http429Result(epochA, deadlineA),
		http403Result(epochB),
		{data: usage.UsageData{CredentialEpoch: epochB, Buckets: []usage.Bucket{{ID: "session", Utilization: 25}}}},
	}

	// Token A gets 1-hour 429.
	p.dispatchDue(p.enabledStates())
	settle(p)
	// Token B wakes and gets 403 (nextDue = +3m, rateUntil cleared).
	provider.setPeekEpoch(epochB)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("calls after B = %d, want 2", provider.calls.Load())
	}

	// Token A is restored before its 1-hour Retry-After expires.
	provider.setPeekEpoch(epochA)
	clock.next(3 * time.Minute)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("restored limited token A bypassed Retry-After on scheduled poll: calls=%d", provider.calls.Load())
	}
	// Cached entry and diagnostics must reflect A's 429 cooldown, not B's 403.
	restored, ok := p.Get("Claude")
	if !ok || restored.Data.FetchStatus == nil || restored.Data.FetchStatus.CredentialEpoch == nil ||
		*restored.Data.FetchStatus.CredentialEpoch != *epochA ||
		restored.Data.FetchStatus.FailureKind == nil || *restored.Data.FetchStatus.FailureKind != usage.FailureRateLimited ||
		restored.Data.FetchStatus.Diagnostics == nil ||
		restored.Data.FetchStatus.Diagnostics.NextAttemptAt != deadlineA.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("restored entry did not reflect A's 429 cooldown: %+v", restored.Data.FetchStatus)
	}
	// Manual refresh also respects A's restored Retry-After.
	if _, err := p.RequestRefresh(); !errors.Is(err, ErrRefreshRateLimited) {
		t.Fatalf("manual refresh with restored A = %v, want ErrRefreshRateLimited", err)
	}

	// Switching back to B must wake immediately rather than being trapped behind A's cooldown.
	provider.setPeekEpoch(epochB)
	clock.next(credentialWakeFloor)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("switching back to B did not wake from A's restored cooldown: calls=%d", provider.calls.Load())
	}
	if recovered, ok := p.Get("Claude"); !ok || recovered.Data.Error != nil {
		t.Fatalf("token B did not recover: ok=%v entry=%+v", ok, recovered)
	}
}

func Test_Recovery_woken_epoch_can_wake_again_after_completing_a_fetch(t *testing.T) {
	epochA := usage.CredentialEpoch("reuse-a")
	epochB := usage.CredentialEpoch("reuse-b")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	provider.responses = []providerResult{
		http429Result(epochA, clock.Now().Add(10*time.Minute)),
		http403Result(epochB),
		http429Result(epochA, clock.Now().Add(2*time.Hour)),
		{data: usage.UsageData{CredentialEpoch: epochB, Buckets: []usage.Bucket{{ID: "session", Utilization: 20}}}},
	}

	// A gets 10m 429 -> B wakes and gets 403 -> after 11m A's limit expired, A
	// runs and gets 2h 429 -> B is restored and MUST wake again.
	p.dispatchDue(p.enabledStates())
	settle(p)
	provider.setPeekEpoch(epochB)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	provider.setPeekEpoch(epochA)
	clock.next(11 * time.Minute)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("calls after second A fetch = %d, want 3", provider.calls.Load())
	}

	provider.setPeekEpoch(epochB)
	clock.next(credentialWakeFloor)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 4 {
		t.Fatalf("token B stayed suppressed by stale wokenEpoch: calls=%d", provider.calls.Load())
	}
	if entry, ok := p.Get("Claude"); !ok || entry.Data.Error != nil {
		t.Fatalf("token B did not recover: ok=%v entry=%+v", ok, entry)
	}
}

func Test_Recovery_background_probe_does_not_block_or_poison_refresh_round(t *testing.T) {
	epochA := usage.CredentialEpoch("probe-a")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{
			name:   "Claude",
			policy: claudePolicy,
			responses: []providerResult{
				http403Result(epochA),
				http403Result(epochA),
				{data: usage.UsageData{CredentialEpoch: epochA, Buckets: []usage.Bucket{{ID: "session", Utilization: 30}}}},
			},
		},
		peekEpoch: epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)

	// Two 403s establish 6m auth backoff.
	p.dispatchDue(p.enabledStates())
	settle(p)
	clock.next(3 * time.Minute)
	p.dispatchDue(p.enabledStates())
	settle(p)

	// Move past 3m spacing (still inside 6m auth backoff) and block inside a background probe.
	clock.next(3 * time.Minute)
	probeStarted := make(chan struct{})
	probeRelease := make(chan struct{})
	provider.probeMu.Lock()
	provider.probeStarted = probeStarted
	provider.probeRelease = probeRelease
	provider.probeMu.Unlock()
	p.dispatchDue(p.enabledStates())
	<-probeStarted

	// Concurrent manual refresh MUST still start a fetch and clear p.round when done.
	result, err := p.RequestRefresh()
	if err != nil || result.Status != "accepted" {
		t.Fatalf("refresh during probe = %+v, %v", result, err)
	}
	close(probeRelease)
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("refresh during probe did not fetch: calls=%d", provider.calls.Load())
	}
	p.mu.RLock()
	roundLen := len(p.round)
	p.mu.RUnlock()
	if roundLen != 0 {
		t.Fatalf("refresh round left dirty: len=%d", roundLen)
	}
}

func Test_Recovery_slow_background_probe_wakes_keychain_and_interactive_probe_throttles(t *testing.T) {
	epochA := usage.CredentialEpoch("kc-a")
	epochB := usage.CredentialEpoch("kc-b")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	provider.responses = []providerResult{
		http429Result(epochA, clock.Now().Add(time.Hour)),
		{data: usage.UsageData{CredentialEpoch: epochB, Buckets: []usage.Bucket{{ID: "session", Utilization: 15}}}},
	}
	p.dispatchDue(p.enabledStates())
	settle(p)

	// Rapid refreshes inside cooldown throttle interactive probes.
	if _, err := p.RequestRefresh(); !errors.Is(err, ErrRefreshRateLimited) {
		t.Fatalf("first refresh = %v", err)
	}
	if _, err := p.RequestRefresh(); !errors.Is(err, ErrRefreshRateLimited) {
		t.Fatalf("second refresh = %v", err)
	}
	if got := provider.interactivePeek.Load(); got != 1 {
		t.Fatalf("interactive peeks = %d, want 1 (throttled)", got)
	}

	// After 60s in a long cooldown, background polling performs one slow (interactive=true) probe.
	provider.setPeekEpoch(epochB)
	clock.next(slowCredentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 || provider.backgroundPeek.Load() != 0 || provider.interactivePeek.Load() < 2 {
		t.Fatalf("slow background probe did not wake: calls=%d bgPeeks=%d interactivePeeks=%d",
			provider.calls.Load(), provider.backgroundPeek.Load(), provider.interactivePeek.Load())
	}
	if entry, ok := p.Get("Claude"); !ok || entry.Data.Error != nil {
		t.Fatalf("slow background probe did not recover: ok=%v entry=%+v", ok, entry)
	}
}

func Test_Recovery_new_local_credential_wakes_auth_backoff_and_respects_wake_floor(t *testing.T) {
	epochA := usage.CredentialEpoch("auth-a")
	epochB := usage.CredentialEpoch("auth-b")
	epochC := usage.CredentialEpoch("auth-c")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	provider.responses = []providerResult{
		http403Result(epochA),
		http403Result(epochA),
		http403Result(epochB),
		{data: usage.UsageData{CredentialEpoch: epochC, Buckets: []usage.Bucket{{ID: "session", Utilization: 5}}}},
	}

	// Two 403s put epoch A into 6m auth backoff.
	p.dispatchDue(p.enabledStates())
	settle(p)
	clock.next(3 * time.Minute)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", provider.calls.Load())
	}

	// Epoch B appears -> wakes promptly without waiting for 6m backoff or 3m spacing.
	provider.setPeekEpoch(epochB)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("epoch B did not wake from auth backoff: calls=%d", provider.calls.Load())
	}

	// Another immediate change to epoch C inside credentialWakeFloor waits until the floor passes.
	provider.setPeekEpoch(epochC)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("wake floor bypassed: calls=%d", provider.calls.Load())
	}
	clock.next(credentialWakeFloor)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 4 {
		t.Fatalf("epoch C did not wake after floor: calls=%d", provider.calls.Load())
	}
}

func Test_Recovery_inflight_fetch_does_not_burn_woken_epoch(t *testing.T) {
	epochA := usage.CredentialEpoch("race-a")
	epochB := usage.CredentialEpoch("race-b")
	provider := &probeableProvider{
		adaptiveProvider: adaptiveProvider{name: "Claude", policy: claudePolicy},
		peekEpoch:        epochA,
	}
	p, clock, _ := recoveryPoller(t, provider)
	provider.responses = []providerResult{
		http403Result(epochA),
		http403Result(epochA),
		http403Result(epochA),
		{data: usage.UsageData{CredentialEpoch: epochB, Buckets: []usage.Bucket{{ID: "session", Utilization: 15}}}},
	}

	// Establish 6m auth backoff so nextDue is still in the future when manual refresh runs at +3m.
	p.dispatchDue(p.enabledStates())
	settle(p)
	clock.next(3 * time.Minute)
	p.dispatchDue(p.enabledStates())
	settle(p)

	// Start a manual refresh at +3m (still inside 6m nextDue), paused mid-flight.
	started := make(chan struct{})
	release := make(chan struct{})
	provider.probeMu.Lock()
	provider.fetchStarted = started
	provider.fetchRelease = release
	provider.probeMu.Unlock()
	clock.next(3 * time.Minute)
	if _, err := p.RequestRefresh(); err != nil {
		t.Fatal(err)
	}
	<-started

	// Epoch B is written while the old fetch is running inside the 6m backoff window.
	provider.setPeekEpoch(epochB)
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())

	// Old fetch completes with 403 on epoch A (entering 12m auth backoff).
	close(release)
	settle(p)
	if provider.calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", provider.calls.Load())
	}

	// Next tick must STILL wake for epoch B (in-flight fetch did not burn wokenEpoch).
	clock.next(credentialProbeInterval)
	p.dispatchDue(p.enabledStates())
	settle(p)
	if provider.calls.Load() != 4 {
		t.Fatalf("epoch B was lost after in-flight race: calls=%d", provider.calls.Load())
	}
	if entry, ok := p.Get("Claude"); !ok || entry.Data.Error != nil {
		t.Fatalf("epoch B did not recover: ok=%v entry=%+v", ok, entry)
	}
}
