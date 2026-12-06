package poller

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/muse"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Look_floor_reschedule_and_provider_isolation(t *testing.T) {
	for _, name := range []string{"answered", "unanswered"} {
		t.Run(name, func(t *testing.T) {
			const floor, firstDraw, secondDraw = 3 * time.Minute, 25 * time.Minute, 40 * time.Minute
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			var marks []bool
			m := scheduledProvider{policy: usage.PollPolicy{
				ReadsOnLook: true, MinSpacing: floor, ScheduledMin: firstDraw, ScheduledMax: secondDraw,
			}, read: func(ctx context.Context) usage.UsageData {
				marks = append(marks, usage.IsScheduledFetch(ctx))
				clock.next(7 * time.Second)
				if name == "unanswered" && len(marks) == 1 {
					return usage.UsageData{Error: strPtr("offline"), FetchFailure: &usage.FetchFailure{Kind: usage.FailureTransient}}
				}
				return usage.UsageData{}
			}}
			draws, delays := 0, [...]time.Duration{firstDraw, secondDraw, secondDraw}
			p, s := cadencePoller(t, m, clock, time.Minute, func(time.Duration, time.Duration) time.Duration {
				draws++
				return delays[min(draws, len(delays))-1]
			})
			a := &sequenceProvider{name: "A", responses: []providerResult{{}}}
			b := &policyProvider{name: "B", policy: usage.PollPolicy{MinSpacing: floor, MaxSpacing: 27 * time.Minute}}
			for _, provider := range []usage.Provider{a, b} {
				if err := p.Register(provider, true); err != nil {
					t.Fatal(err)
				}
				state, _ := p.enabledState(provider.Name())
				state.interval = 20 * time.Minute
				pollProvider(t, p, provider.Name())
				if cached, ok := p.Get(provider.Name()); !ok || cached.Data.Error != nil {
					t.Fatalf("%s did not publish a healthy baseline", provider.Name())
				}
			}
			sa, sb := p.providers["a"], p.providers["b"]
			pollProvider(t, p, m.Name())
			type neighbor struct {
				entry              Entry
				nextDue, rateUntil time.Time
				calls              int32
			}
			neighbors := func() [2]neighbor {
				return [2]neighbor{
					{copyEntry(sa.entry), sa.nextDue, sa.rateUntil, a.calls.Load()},
					{copyEntry(sb.entry), sb.nextDue, sb.rateUntil, b.calls.Load()},
				}
			}
			before := neighbors()
			firstDone := clock.Now()
			assertIsolated := func() {
				if !reflect.DeepEqual(neighbors(), before) {
					t.Fatal("look changed an unrelated provider's entry, cadence, cooldown, or fetch count")
				}
				if !p.refreshUntil.IsZero() || p.round != nil {
					t.Fatal("look changed refresh admission")
				}
			}
			// The second probe falls after the start-based floor but before
			// the completion-based floor, even if the first read never answered.
			for _, age := range []time.Duration{time.Minute, floor - time.Second} {
				clock.next(firstDone.Add(age).Sub(clock.Now()))
				early := p.RequestLook()
				settle(p)
				if early || len(marks) != 1 || draws != 1 {
					t.Fatalf("look at completion + %s started a fetch or drew a new delay", age)
				}
				assertNextDue(t, s, firstDone.Add(firstDraw))
				assertIsolated()
			}

			clock.next(time.Second)
			started := p.RequestLook()
			settle(p)
			if !started || !reflect.DeepEqual(marks, []bool{false, true}) || draws != 2 {
				t.Fatalf("eligible look started = %v, scheduled marks = %v, draws = %d", started, marks, draws)
			}
			assertNextDue(t, s, clock.Now().Add(secondDraw))
			assertIsolated()
			result, err := p.RequestRefresh()
			settle(p)
			if err != nil || result.Status != "accepted" || a.calls.Load() != 2 || b.calls.Load() != 2 || len(marks) != 2 {
				t.Fatalf("refresh after look did not fetch exactly the eligible neighbors: result = %+v, error = %v", result, err)
			}
			clock.next(firstDone.Add(firstDraw).Sub(clock.Now()))
			p.dispatchDue(p.enabledStates())
			settle(p)
			if len(marks) != 2 {
				t.Fatal("the previous timer still dispatched after the look")
			}
			refreshMuse(t, p)
			if !reflect.DeepEqual(marks, []bool{false, true, false}) {
				t.Fatalf("refresh did not use the manual class: marks = %v", marks)
			}
		})
	}
}

func Test_Look_skips_disabled_and_non_opted_in_providers(t *testing.T) {
	p := New(Options{})
	p.serviceCtx = t.Context()
	disabled := &policyProvider{name: "disabled", policy: usage.PollPolicy{ReadsOnLook: true, MinSpacing: time.Minute}}
	nonOpted := &policyProvider{name: "not opted in", policy: usage.PollPolicy{MinSpacing: time.Minute}}
	for _, provider := range []*policyProvider{disabled, nonOpted} {
		if err := p.Register(provider, provider == nonOpted); err != nil {
			t.Fatal(err)
		}
	}
	started := p.RequestLook()
	p.workers.Wait()
	if started || disabled.calls.Load() != 0 || nonOpted.calls.Load() != 0 {
		t.Fatal("look admitted with no eligible provider")
	}
}

func Test_Look_real_Muse_retry_reschedules_from_completion(t *testing.T) {
	clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
	var attempts []time.Time
	var wait time.Duration
	provider := lookMuse(t, clock, func() *http.Response {
		attempts = append(attempts, clock.Now())
		if len(attempts) == 1 {
			return cadenceResponse(http.StatusInternalServerError, "")
		}
		clock.next(3 * time.Second)
		return cadenceResponse(http.StatusOK, museCadenceReply)
	}, func(delay time.Duration) { wait = delay })
	p, state, base := museCadencePoller(t, clock, provider)
	started := p.RequestLook()
	settle(p)
	if !started || len(attempts) != 2 || wait <= 0 || attempts[1].Sub(attempts[0]) != wait {
		t.Fatalf("look started = %v, sends = %d, retry wait = %v", started, len(attempts), wait)
	}
	if entry, ok := p.Get(provider.Name()); !ok || entry.Data.Error != nil {
		t.Fatal("the retried request did not publish a successful reading")
	}
	due := clock.Now().Add(base)
	clock.next(time.Minute)
	started = p.RequestLook()
	settle(p)
	if started || len(attempts) != 2 {
		t.Fatal("the second look sent another reading")
	}
	assertNextDue(t, state, due)
}

func Test_Look_real_Muse_429_protects_refresh_and_learned_spacing(t *testing.T) {
	for _, cooldown := range []time.Duration{2 * time.Minute, 30 * time.Minute} {
		t.Run(cooldown.String(), func(t *testing.T) {
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			sends := 0
			provider := lookMuse(t, clock, func() *http.Response {
				sends++
				reply := cadenceResponse(http.StatusTooManyRequests, "")
				reply.Header.Set("Retry-After", clock.Now().Add(cooldown).Format(http.TimeFormat))
				return reply
			}, func(time.Duration) { t.Error("429 was retried") })
			p, state, base := museCadencePoller(t, clock, provider)
			started := p.RequestLook()
			settle(p)
			if !started || sends != 1 || !p.refreshUntil.IsZero() || p.round != nil {
				t.Fatal("look failed to read once without changing refresh admission")
			}
			result, err := p.RequestRefresh()
			if !errors.Is(err, ErrRefreshRateLimited) || result.RetryAfterSeconds != int(cooldown.Seconds()) {
				t.Fatalf("refresh admission = %+v, %v", result, err)
			}
			if !p.refreshUntil.IsZero() || p.round != nil {
				t.Fatal("rate-limited refresh started a refresh round")
			}
			due := clock.Now().Add(max(base, cooldown))
			probe := provider.PollPolicy().MinSpacing
			if cooldown > 2*probe {
				probe *= 2 // Isolate cooldown after learned spacing ends.
			}
			clock.next(probe + time.Second)
			started = p.RequestLook()
			settle(p)
			if started || sends != 1 {
				t.Fatal("look bypassed cooldown or learned spacing")
			}
			assertNextDue(t, state, due)
		})
	}
}

func lookMuse(t *testing.T, clock *advanceClock, action func() *http.Response, waited func(time.Duration)) *muse.Provider {
	t.Helper()
	options := museCadenceOptions(t, clock)
	options.WaitRetry = func(_ context.Context, delay time.Duration) error {
		waited(delay)
		clock.next(delay)
		return nil
	}
	options.Transport = cadenceTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			return cadenceResponse(http.StatusOK, `<script src="/_next/static/chunks/main.js"></script>`), nil
		case r.Method == http.MethodGet && r.URL.Path == "/_next/static/chunks/main.js":
			return cadenceResponse(http.StatusOK, `.A(23).then(({Settings:e})=>e()) [,23,e=>{e.v(t=>Promise.all(["static/chunks/settings.js"]`), nil
		case r.Method == http.MethodGet && r.URL.Path == "/_next/static/chunks/settings.js":
			return cadenceResponse(http.StatusOK, `"40123456789abcdef0123456789abcdef01234567", "fetchSubscriptionAction"`), nil
		case r.Method == http.MethodPost && r.URL.Path == "/":
			return action(), nil
		default:
			return nil, errors.New("unexpected fixture request")
		}
	})
	provider := muse.NewProvider(options)
	provider.SetDesktopCookie("fixture", "")
	return provider
}

func Test_Look_rejects_stale_generation(t *testing.T) {
	p := New(Options{})
	p.serviceCtx = t.Context()
	m := &policyProvider{name: "Muse", policy: usage.PollPolicy{ReadsOnLook: true, MinSpacing: time.Minute}}
	if err := p.Register(m, true); err != nil {
		t.Fatal(err)
	}
	stale := p.enabledStates()
	p.SetEnabled(m.Name(), false)
	p.SetEnabled(m.Name(), true)
	if p.dispatchLook(stale) {
		t.Fatal("look reserved a stale generation")
	}
	p.workers.Wait()
	if m.calls.Load() != 0 {
		t.Fatal("stale look contacted Muse")
	}
	if !p.RequestLook() {
		t.Fatal("current look was not admitted")
	}
	p.workers.Wait()
	if m.calls.Load() != 1 {
		t.Fatal("current look did not contact Muse")
	}
}
