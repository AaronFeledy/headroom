package activity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

var start = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func reading(now time.Time, used float64) usage.UsageData {
	end := start.Add(5 * time.Hour)
	return usage.UsageData{ProviderName: "Claude", ProviderAccountID: "private-account",
		FetchStatus: &usage.FetchStatus{FetchedAt: now.Format(time.RFC3339Nano)},
		Buckets:     []usage.Bucket{{ID: "session", Label: "5-Hour", Utilization: used, ResetsAt: &end}}}
}

func snapshot(t *testing.T, s *Store, d usage.UsageData) usage.UsageData {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, d.FetchStatus.FetchedAt)
	if err != nil {
		t.Fatal(err)
	}
	s.Observe(t.Context(), d, at)
	s.Attach(&d)
	return d
}

func kinds(d usage.UsageData) []string {
	var result []string
	for _, e := range *d.Events {
		result = append(result, e.Kind)
	}
	return result
}

func TestHistorySurvivesRestartAndSkipsFailures(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, "", nil)
	snapshot(t, s, reading(start, 10))
	snapshot(t, s, reading(start.Add(10*time.Minute), 20))
	failed := reading(start.Add(15*time.Minute), 0)
	message := "private-error"
	failed.Error = &message
	snapshot(t, s, failed)
	s = New(dir, "", nil)
	d := snapshot(t, s, reading(start.Add(20*time.Minute), 30))
	h := d.Buckets[0].History
	if h == nil || len(h.Points) != 3 || h.RunOutAt == nil || *h.RunOutAt != start.Add(90*time.Minute).Unix() {
		t.Fatalf("history %+v", h)
	}
	if got := kinds(d); !slices.Contains(got, "provider_unavailable") || !slices.Contains(got, "provider_recovered") || slices.Contains(got, "quota_reset") {
		t.Fatal(got)
	}
	data, err := os.ReadFile(filepath.Join(dir, "activity.json"))
	if err != nil || strings.Contains(string(data), "private-") {
		t.Fatal("missing or unsanitized history", err)
	}
	other := reading(start.Add(21*time.Minute), 80)
	other.ProviderAccountID = "second"
	fresh := snapshot(t, s, other)
	if fresh.Buckets[0].History != nil || len(*fresh.Events) != 0 {
		t.Fatal("crossed accounts")
	}
}

func TestActivityOutageWithoutAccountID(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, "", nil)
	snapshot(t, s, reading(start, 10))
	failure := reading(start.Add(time.Minute), 0)
	failure.ProviderAccountID = ""
	message := "offline"
	failure.Error = &message
	if got := kinds(snapshot(t, s, failure)); !slices.Equal(got, []string{"provider_unavailable"}) {
		t.Fatal(got)
	}
	s = New(dir, "", nil)
	recovered := snapshot(t, s, reading(start.Add(2*time.Minute), 15))
	if got := kinds(recovered); !slices.Equal(got, []string{"provider_recovered"}) || recovered.Buckets[0].History == nil {
		t.Fatal(got)
	}
}

func TestTransitionAndHookOnceAcrossReadersAndRestarts(t *testing.T) {
	dir := t.TempDir()
	hook := filepath.Join(dir, "fixture")
	calls := 0
	runner := func(_ context.Context, c clirun.Command) (clirun.Result, error) {
		calls++
		if len(c.Env) != 2 || len(c.Args) != 0 || c.Path != hook || c.Timeout != 5*time.Second || c.Env[0] != "HEADROOM_PROVIDER=Claude" ||
			strings.Contains(strings.Join(c.Env, " "), "private-") || !strings.Contains(c.Env[1], "quota_low") {
			t.Fatalf("unexpected hook command")
		}
		return clirun.Result{}, nil
	}
	t.Setenv("HEADROOM_AUTH_TOKEN", "private-token")
	s := New(dir, hook, nil)
	s.run = runner
	snapshot(t, s, reading(start, 5))
	d := snapshot(t, s, reading(start.Add(5*time.Minute), 40))
	if !reflect.DeepEqual(kinds(d), []string{"quota_low"}) || *d.Buckets[0].WarningLevel != 2 {
		t.Fatal(kinds(d))
	}
	b := reading(start.Add(5*time.Minute), 40)
	s.Attach(&b)
	if !reflect.DeepEqual(d.Events, b.Events) {
		t.Fatal("readers disagree")
	}
	snapshot(t, s, reading(start.Add(5*time.Minute+time.Second), 100))
	s = New(dir, hook, nil)
	s.run = runner
	d = snapshot(t, s, reading(start.Add(10*time.Minute), 100))
	if calls != 1 || !reflect.DeepEqual(kinds(d), []string{"quota_low", "quota_reached"}) {
		t.Fatal(calls, kinds(d))
	}
	snapshot(t, s, reading(start.Add(11*time.Minute), 100))
	snapshot(t, s, reading(start.Add(5*time.Hour), 100))
	empty := reading(start.Add(5*time.Hour+time.Minute), 0)
	empty.Buckets = nil
	snapshot(t, s, empty)
	next := reading(start.Add(5*time.Hour+2*time.Minute), 1)
	end := start.Add(10 * time.Hour)
	next.Buckets[0].ResetsAt = &end
	s.hook = ""
	if got := kinds(snapshot(t, s, next)); !slices.Contains(got, "session_restored") {
		t.Fatal(got)
	}
}

func TestReminderLeadsAndEarlyClear(t *testing.T) {
	dir := t.TempDir()
	end := start.Add(15 * time.Hour)
	date := end.Format(time.RFC3339)
	for i, delay := range []time.Duration{0, time.Minute, 14 * time.Hour, 14*time.Hour + time.Minute} {
		s := New(dir, "", nil)
		d := reading(start.Add(delay), 50)
		d.Buckets[0].ID = "weekly"
		d.Buckets[0].ResetsAt = &end
		d.RateLimitResetCredits = &usage.RateLimitResetCredits{Kinds: []usage.ResetCreditKind{{AvailableCount: 1, ExpiresAt: &date}}}
		d = snapshot(t, s, d)
		if got := len(*d.Events); got != 2*(1+i/2) {
			t.Fatal(i, kinds(d))
		}
	}
	spent := reading(start.Add(14*time.Hour+5*time.Minute), 50)
	if got := kinds(snapshot(t, New(dir, "", nil), spent)); slices.Contains(got, "banked_expiring") {
		t.Fatal("stale expiry", got)
	}
	s := New("", "", nil)
	snapshot(t, s, reading(start, 15))
	d := snapshot(t, s, reading(start.Add(time.Hour), 0))
	if !slices.Contains(kinds(d), "quota_reset") || !(*d.Events)[0].Early || d.Buckets[0].History != nil {
		t.Fatal(kinds(d))
	}
}

func TestBoundedAndOrdered(t *testing.T) {
	s := New("", "", nil)
	for i := range 130 {
		d := reading(start.Add(time.Duration(i)*time.Minute), float64(i%2)*85+5)
		d.Buckets = append(d.Buckets, usage.Bucket{ID: "credits", Measurement: "status"})
		d = snapshot(t, s, d)
		if d.Buckets[1].WarningLevel != nil || d.Buckets[1].History != nil {
			t.Fatal("status-only assessed")
		}
	}
	var wg sync.WaitGroup
	for i := range 25 {
		wg.Go(func() {
			at := start.Add(time.Duration(130+i) * time.Minute)
			d := reading(at, 66)
			s.Observe(t.Context(), d, at)
			s.Attach(&d)
		})
	}
	wg.Wait()
	last := reading(start.Add(154*time.Minute), 66)
	s.Attach(&last)
	if last.Buckets[0].History == nil || len(last.Buckets[0].History.Points) > maxPoints || len(*last.Events) > maxEvents {
		t.Fatal("limits or ordering")
	}
	for i := range maxRows + 3 {
		d := reading(start, 50)
		d.Account = &usage.Account{ID: string(rune('a' + i))}
		snapshot(t, s, d)
	}
	if len(s.state.Rows) != maxRows {
		t.Fatal(len(s.state.Rows))
	}
}

func TestUnknownSchemaPreservedAndWriteRetried(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "activity.json")
	newer := []byte(`{"Schema": 2}`)
	if err := os.WriteFile(path, newer, 0600); err != nil {
		t.Fatal(err)
	}
	s := New(dir, "", nil)
	snapshot(t, s, reading(start, 5))
	if got, _ := os.ReadFile(path); string(got) != string(newer) {
		t.Fatal("overwrote newer schema")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d := snapshot(t, s, reading(start.Add(time.Minute), 6))
	persisted, err := load(path)
	if err != nil || len(persisted.Rows) != 1 || d.Buckets[0].History == nil {
		t.Fatal("save not retried", err)
	}
	if _, err = json.Marshal(d); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryWaitsForMatchingObservation(t *testing.T) {
	s := New("", "", nil)
	first := reading(start, 100)
	first.ProviderAccountID = ""
	epoch := "one"
	first.CredentialEpoch = &epoch
	snapshot(t, s, first)
	next := reading(start.Add(time.Minute), 20)
	next.ProviderAccountID = ""
	other := "two"
	next.CredentialEpoch = &other
	s.Attach(&next)
	if next.Events == nil || *next.Events != nil || next.Buckets[0].History != nil {
		t.Fatal("stale activity escaped")
	}
	d := snapshot(t, s, next)
	if *d.Events == nil || len(*d.Events) > 0 || d.Buckets[0].History != nil {
		t.Fatal("changed epoch reused another account")
	}
}
