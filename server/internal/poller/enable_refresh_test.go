package poller

import (
	"sync"
	"testing"
	"time"
)

func Test_Enable_stale_blocking_reservation_does_not_strand_refresh_round(t *testing.T) {
	provider := &sequenceProvider{name: "Muse", responses: []providerResult{{}}}
	p, clock, _ := recoveryPoller(t, provider)
	state, _ := p.enabledState("Muse")
	parked, proceed := make(chan struct{}), make(chan struct{})
	p.beforeReserve = func() {
		close(parked)
		<-proceed
	}
	caller := make(chan bool, 1)
	go func() {
		_, ok, err := p.PollProvider(t.Context(), "Muse")
		caller <- ok || err != nil
	}()
	enableAwait(t, parked)
	p.SetEnabled("Muse", false)
	p.SetEnabled("Muse", true)
	// RequestRefresh reads the clock while holding the owner lock. Let the
	// stale caller take fetchMu here, before it can validate its generation.
	unpark := sync.OnceFunc(func() {
		close(proceed)
		deadline := time.Now().Add(time.Second)
		for state.fetchMu.TryLock() {
			state.fetchMu.Unlock()
			if time.Now().After(deadline) {
				t.Fatal("stale caller did not acquire the fetch lock")
			}
			runtimeGosched()
		}
	})
	p.clock = enableClockFunc(func() time.Time {
		unpark()
		return clock.Now()
	})
	if first, err := p.RequestRefresh(); err != nil || first.Status != "accepted" {
		t.Fatalf("first refresh = %+v, %v", first, err)
	}
	if enableAwait(t, caller) {
		t.Fatal("stale caller was admitted")
	}
	clock.next(16 * time.Second)
	if next, err := p.RequestRefresh(); err != nil || next.Status != "accepted" {
		t.Fatalf("refresh after rejected reservation = %+v, %v", next, err)
	}
	p.workers.Wait()
	if got := provider.calls.Load(); got != 1 {
		t.Fatalf("fresh refresh performed %d fetches, want 1", got)
	}
}

type enableClockFunc func() time.Time

func (f enableClockFunc) Now() time.Time { return f() }
