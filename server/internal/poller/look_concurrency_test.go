package poller

import (
	"context"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Look_and_refresh_do_not_share_in_flight_work(t *testing.T) {
	for _, first := range []string{"refresh", "look"} {
		t.Run(first+" first", func(t *testing.T) {
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			started := make(chan struct{})
			m := scheduledProvider{policy: usage.PollPolicy{ReadsOnLook: true, MinSpacing: time.Minute},
				read: func(ctx context.Context) usage.UsageData {
					close(started)
					<-ctx.Done()
					return usage.UsageData{}
				},
			}
			p, s := cadencePoller(t, m, clock, time.Minute, nil)
			ctx, cancel := context.WithCancel(t.Context())
			p.serviceCtx = ctx
			defer func() { cancel(); p.workers.Wait() }()
			if first == "look" {
				if !p.RequestLook() {
					t.Fatal("eligible look did not start")
				}
			} else if _, err := p.RequestRefresh(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("initial fetch never started")
			}
			if first == "look" {
				if result, err := p.RequestRefresh(); err != nil || result.Status != "accepted" || len(p.round) != 0 {
					t.Fatalf("refresh enrolled the pending look: result = %+v, error = %v, members = %d", result, err, len(p.round))
				}
				return
			}
			if until := p.refreshUntil; p.RequestLook() || p.refreshUntil != until || len(p.round) != 1 || !p.round[s] {
				t.Fatal("look started a fetch or changed the pending refresh")
			}
		})
	}
}

func Test_Look_starts_during_an_unrelated_refresh_round(t *testing.T) {
	const floor = time.Minute
	clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
	m := scheduledProvider{policy: usage.PollPolicy{ReadsOnLook: true, MinSpacing: floor},
		read: func(context.Context) usage.UsageData { return usage.UsageData{} }}
	p, _ := cadencePoller(t, m, clock, time.Minute, nil)
	ctx, cancel := context.WithCancel(t.Context())
	p.serviceCtx = ctx
	defer func() { cancel(); p.workers.Wait() }()
	peer := &cancelProvider{name: "Peer", started: make(chan struct{})}
	if err := p.Register(peer, true); err != nil {
		t.Fatal(err)
	}
	neighbor, _ := p.enabledState(peer.Name())
	baseline := pollProvider(t, p, m.Name())
	completed := make(chan Entry, 1)
	p.SetAfterPoll(func(name string, entry Entry) {
		if name == m.Name() {
			completed <- entry
		}
	})
	clock.next(floor - time.Second)
	if result, err := p.RequestRefresh(); err != nil || result.Status != "accepted" {
		t.Fatalf("starting unrelated refresh: result = %+v, error = %v", result, err)
	}
	select {
	case <-peer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("unrelated refresh never started")
	}
	at := clock.next(time.Second)
	until := p.refreshUntil
	if !at.Before(until) || len(p.round) != 1 || !p.round[neighbor.providerState] {
		t.Fatal("fixture did not leave only the unrelated provider in an active refresh window")
	}

	if !p.RequestLook() {
		t.Fatal("active refresh blocked an eligible look")
	}
	select {
	case entry := <-completed:
		if !entry.FetchedAt.Equal(baseline.FetchedAt.Add(floor)) || entry.Data.Error != nil {
			t.Fatal("look did not publish a healthy reading at the spacing boundary")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("look did not complete while the unrelated refresh was running")
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.refreshUntil != until || len(p.round) != 1 || !p.round[neighbor.providerState] {
		t.Fatal("look changed the active refresh window or round")
	}
}
