package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type credentialClock struct{ now time.Time }

func (c *credentialClock) Now() time.Time { return c.now }

type swappingProvider struct {
	mu         sync.Mutex
	name       string
	credential string
	calls      int
	deadline   time.Time
	started    chan struct{}
	release    chan struct{}
	set        chan struct{}
}

func (p *swappingProvider) Name() string { return p.name }
func (p *swappingProvider) SetCookieHeader(cookie string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.credential = cookie
	if p.set != nil {
		close(p.set)
	}
}
func (p *swappingProvider) SetDesktopCookie(cookie, source string) { p.SetCookieHeader(cookie) }
func (p *swappingProvider) SetAccessToken(token string) error {
	if token == "invalid" {
		return errors.New("invalid synthetic token")
	}
	p.SetCookieHeader(token)
	return nil
}
func (p *swappingProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	p.mu.Lock()
	p.calls++
	credential := p.credential
	p.mu.Unlock()
	if p.started != nil {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return usage.UsageData{}, ctx.Err()
		}
	}
	if credential != "old" {
		return usage.UsageData{ProviderName: p.name}, usage.TransportFailure(errors.New("synthetic network failure"))
	}
	epoch := "old-context"
	data := usage.UsageData{ProviderName: p.name, CredentialEpoch: &epoch, ProviderAccountID: "old-account", RateLimitResetCredits: &usage.RateLimitResetCredits{AvailableCount: 3}, FetchFailure: &usage.FetchFailure{Kind: usage.FailureRateLimited, RetryAfter: p.deadline}}
	return data.WithBuckets([]usage.Bucket{{ID: usage.BucketWeekly, Label: "Weekly", Utilization: 42}}), nil
}

func Test_Credentials_cooldown_invalidates_previous_account_without_fetch(t *testing.T) {
	for _, tc := range []struct{ name, path, body string }{
		{"Cursor", "cursor", `{"cookie":"new"}`},
		{"Cursor", "cursor", `{"access_token":"new"}`},
		{"Grok", "grok", `{"cookie":"new"}`},
	} {
		t.Run(tc.name+tc.body, func(t *testing.T) {
			// Given
			clock := &credentialClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
			provider := &swappingProvider{name: tc.name, credential: "old", deadline: clock.now.Add(time.Hour)}
			p := poller.New(poller.Options{Clock: clock})
			if err := p.Register(provider, true); err != nil {
				t.Fatal(err)
			}
			p.PollProvider(context.Background(), tc.name)
			server := httptest.NewServer(api.NewHandler(api.Options{Cache: p, Poller: p, Cursor: provider, Grok: provider, ProviderNames: []string{tc.name}}))
			defer server.Close()
			req, err := http.NewRequest(http.MethodPut, server.URL+"/api/v1/providers/"+tc.path+"/credentials", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}

			// When
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var result struct {
				Refetched bool           `json:"refetched"`
				Usage     credentialWire `json:"usage"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}

			// Then
			if resp.StatusCode != 200 || result.Refetched {
				t.Errorf("PUT status=%d refetched=%v", resp.StatusCode, result.Refetched)
			}
			assertPendingCredential(t, result.Usage)
			get, err := server.Client().Get(server.URL + "/api/v1/usage/" + tc.name)
			if err != nil {
				t.Fatal(err)
			}
			defer get.Body.Close()
			var cached credentialWire
			if err := json.NewDecoder(get.Body).Decode(&cached); err != nil {
				t.Fatal(err)
			}
			assertPendingCredential(t, cached)
			if provider.calls != 1 {
				t.Fatal("credential replacement bypassed Retry-After")
			}
			clock.now = provider.deadline
			entry, _, err := p.PollProvider(context.Background(), tc.name)
			if err != nil {
				t.Fatal(err)
			}
			if entry.Data.Error == nil || len(entry.Data.Buckets) != 0 || entry.Data.ProviderAccountID != "" || entry.Data.RateLimitResetCredits != nil {
				t.Fatal("new-context failure restored previous account")
			}
		})
	}
}

type credentialWire struct {
	Success     bool               `json:"is_success"`
	Error       *string            `json:"error"`
	Buckets     []usage.Bucket     `json:"buckets"`
	Credits     json.RawMessage    `json:"rate_limit_reset_credits"`
	FetchStatus *usage.FetchStatus `json:"fetch_status"`
}

func assertPendingCredential(t *testing.T, wire credentialWire) {
	t.Helper()
	if wire.Success || wire.Error == nil || wire.Buckets == nil || len(wire.Buckets) != 0 || string(wire.Credits) != "null" {
		t.Fatalf("previous account exposed: %+v", wire)
	}
	if wire.FetchStatus != nil && (wire.FetchStatus.CredentialEpoch != nil || wire.FetchStatus.FetchedAt != "") {
		t.Fatal("pending credentials claimed an old/fresh attempt")
	}
}

func Test_Credentials_wait_for_inflight_fetch_before_replacing_context(t *testing.T) {
	// Given
	provider := &swappingProvider{name: "Grok", credential: "old", deadline: time.Now().Add(time.Hour), started: make(chan struct{}), release: make(chan struct{}), set: make(chan struct{})}
	p := poller.New(poller.Options{})
	if err := p.Register(provider, true); err != nil {
		t.Fatal(err)
	}
	fetched := make(chan struct{})
	go func() { p.PollProvider(context.Background(), "Grok"); close(fetched) }()
	<-provider.started
	h := api.NewHandler(api.Options{Cache: p, Poller: p, Grok: provider, ProviderNames: []string{"Grok"}})
	rec := httptest.NewRecorder()
	done := make(chan struct{})

	// When
	go func() {
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/providers/grok/credentials", strings.NewReader(`{"cookie":"new"}`)))
		close(done)
	}()
	select {
	case <-provider.set:
		t.Error("setter ran during old-context fetch")
	case <-time.After(25 * time.Millisecond):
	}
	close(provider.release)
	<-fetched
	<-done

	// Then
	entry, ok := p.Get("Grok")
	if !ok || entry.Data.Error == nil || len(entry.Data.Buckets) != 0 || entry.Data.CredentialEpoch != nil {
		t.Fatal("inflight old-context success survived replacement")
	}
	if provider.calls != 1 {
		t.Fatal("replacement bypassed inflight rate deadline")
	}
}

func Test_Credentials_rejected_replacement_preserves_previous_context(t *testing.T) {
	// Given
	provider := &swappingProvider{name: "Cursor", credential: "old", deadline: time.Now().Add(time.Hour)}
	p := poller.New(poller.Options{})
	if err := p.Register(provider, true); err != nil {
		t.Fatal(err)
	}
	p.PollProvider(context.Background(), "Cursor")
	h := api.NewHandler(api.Options{Cache: p, Poller: p, Cursor: provider, ProviderNames: []string{"Cursor"}})
	rec := httptest.NewRecorder()

	// When
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/providers/cursor/credentials", strings.NewReader(`{"access_token":"invalid"}`)))

	// Then
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rejected setter status = %d", rec.Code)
	}
	entry, ok := p.Get("Cursor")
	if !ok || entry.Data.Error != nil || entry.Data.ProviderAccountID != "old-account" || len(entry.Data.Buckets) != 1 {
		t.Fatal("rejected replacement invalidated valid context")
	}
	if provider.calls != 1 {
		t.Fatal("rejected replacement triggered a fetch")
	}
}

type drawnScheduleProvider struct {
	mu      sync.Mutex
	calls   int
	cookie  string
	fail401 bool
}

func (p *drawnScheduleProvider) Name() string { return "Muse" }
func (p *drawnScheduleProvider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: 5 * time.Minute, ScheduledMin: 30 * time.Minute, ScheduledMax: 60 * time.Minute}
}
func (p *drawnScheduleProvider) SetDesktopCookie(cookie, _ string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cookie = cookie
	p.fail401 = false
}
func (p *drawnScheduleProvider) Fetch(context.Context) (usage.UsageData, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.fail401 {
		msg := "Sign in to muse.ai"
		return usage.UsageData{
			ProviderName: "Muse",
			Error:        &msg,
			Auth:         usage.NewAuth("Muse", "signed_out", nil),
			FetchFailure: &usage.FetchFailure{Kind: usage.FailureAuth, Responded: true},
		}, nil
	}
	return usage.UsageData{
		ProviderName: "Muse",
		Auth:         usage.NewAuth("Muse", "signed_in", &usage.AuthSource{Kind: "desktop", Name: "Chrome"}),
	}.WithBuckets([]usage.Bucket{{ID: usage.BucketWeekly, Label: "Weekly", Utilization: 12}}), nil
}

func Test_Credentials_spacing_preserves_present_auth_and_pulls_next_due_to_spacing_end(t *testing.T) {
	clock := &credentialClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	provider := &drawnScheduleProvider{fail401: true}
	p := poller.New(poller.Options{
		Clock:     clock,
		DrawDelay: func(_, maximum time.Duration) time.Duration { return maximum },
	})
	if err := p.Register(provider, true); err != nil {
		t.Fatal(err)
	}
	// Initial failed poll responds at t=0:00 and draws nextDue = t+60m.
	if _, _, err := p.PollProvider(context.Background(), "Muse"); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(time.Minute) // t=0:01, inside 5m spacing window.

	h := api.NewHandler(api.Options{Cache: p, Poller: p, Muse: provider, ProviderNames: []string{"Muse"}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/providers/muse/credentials", strings.NewReader(`{"cookie":"fresh-cookie"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d", rec.Code)
	}
	var putResp struct {
		Refetched bool `json:"refetched"`
		Usage     struct {
			AccountPresence string `json:"account_presence"`
			Auth            struct {
				State string `json:"state"`
			} `json:"auth"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&putResp); err != nil {
		t.Fatal(err)
	}
	if putResp.Refetched {
		t.Fatal("credential push bypassed 5m spacing")
	}
	if putResp.Usage.AccountPresence != usage.PresencePresent {
		t.Fatalf("account_presence = %q, want %q", putResp.Usage.AccountPresence, usage.PresencePresent)
	}
	if putResp.Usage.Auth.State != "signed_in" {
		t.Fatalf("auth.state = %q, want signed_in", putResp.Usage.Auth.State)
	}

	// Verify Run dispatches at t=0:05 (end of spacing), NOT waiting until t=0:60.
	tick := make(chan time.Time, 1)
	p2 := poller.New(poller.Options{
		Clock:     clock,
		DrawDelay: func(_, maximum time.Duration) time.Duration { return maximum },
		NewTicker: func(time.Duration) poller.Ticker { return channelTicker{c: tick} },
	})
	provider2 := &drawnScheduleProvider{fail401: true}
	if err := p2.Register(provider2, true); err != nil {
		t.Fatal(err)
	}
	clock.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := p2.PollProvider(context.Background(), "Muse"); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(time.Minute)
	if _, _, err := p2.UpdateCredentials(context.Background(), "Muse", func() error {
		provider2.SetDesktopCookie("fresh", "Chrome")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p2.Run(runCtx, time.Minute) }()
	// Advance to t=0:05 (end of 5m spacing, 55m before the original 60m draw).
	clock.now = time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	tick <- clock.now
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		entry, ok := p2.Get("Muse")
		if ok && entry.Data.Error == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	entry, ok := p2.Get("Muse")
	if !ok || entry.Data.Error != nil {
		t.Fatalf("Muse did not refetch at end of 5m spacing: ok=%v data=%+v", ok, entry.Data)
	}
}

type channelTicker struct{ c chan time.Time }

func (t channelTicker) C() <-chan time.Time { return t.c }
func (t channelTicker) Stop()               {}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlineSet chan time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	select {
	case d.deadlineSet <- deadline:
	default:
	}
	return nil
}

type blockingCredentialProvider struct {
	name    string
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingCredentialProvider) Name() string                    { return p.name }
func (p *blockingCredentialProvider) SetCookieHeader(string)          {}
func (p *blockingCredentialProvider) SetDesktopCookie(string, string) {}
func (p *blockingCredentialProvider) SetAccessToken(string) error     { return nil }
func (p *blockingCredentialProvider) Fetch(ctx context.Context) (usage.UsageData, error) {
	if p.started != nil {
		blocked := false
		p.once.Do(func() {
			close(p.started)
			blocked = true
		})
		if blocked {
			select {
			case <-p.release:
			case <-ctx.Done():
				return usage.UsageData{}, ctx.Err()
			}
		}
	}
	return usage.UsageData{ProviderName: p.name}.WithBuckets([]usage.Bucket{{ID: usage.BucketWeekly, Label: "Weekly", Utilization: 10}}), nil
}

func Test_Credentials_extend_write_deadline_before_waiting_on_mutex(t *testing.T) {
	for _, tc := range []struct {
		name, firstPath, secondPath, body string
	}{
		{"CursorBehindGrok", "/api/v1/providers/grok/credentials", "/api/v1/providers/cursor/credentials", `{"cookie":"fresh"}`},
		{"MuseBehindMuse", "/api/v1/providers/muse/credentials", "/api/v1/providers/muse/credentials", `{"cookie":"fresh"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grok := &blockingCredentialProvider{name: "Grok", started: make(chan struct{}), release: make(chan struct{})}
			cursor := &blockingCredentialProvider{name: "Cursor"}
			muse := &blockingCredentialProvider{name: "Muse", started: make(chan struct{}), release: make(chan struct{})}
			activeStarted, activeRelease := grok.started, grok.release
			if tc.name == "MuseBehindMuse" {
				activeStarted, activeRelease = muse.started, muse.release
			}
			p := poller.New(poller.Options{})
			for _, prov := range []*blockingCredentialProvider{grok, cursor, muse} {
				if err := p.Register(prov, true); err != nil {
					t.Fatal(err)
				}
			}
			h := api.NewHandler(api.Options{Cache: p, Poller: p, Cursor: cursor, Grok: grok, Muse: muse, ProviderNames: []string{"Cursor", "Grok", "Muse"}})

			firstDone := make(chan int, 1)
			go func() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, tc.firstPath, strings.NewReader(tc.body)))
				firstDone <- rec.Code
			}()
			<-activeStarted

			secondRec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder(), deadlineSet: make(chan time.Time, 2)}
			secondDone := make(chan int, 1)
			go func() {
				h.ServeHTTP(secondRec, httptest.NewRequest(http.MethodPut, tc.secondPath, strings.NewReader(tc.body)))
				secondDone <- secondRec.Code
			}()

			select {
			case deadline := <-secondRec.deadlineSet:
				if time.Until(deadline) < 30*time.Second {
					t.Fatalf("write deadline not extended before waiting on mutex: remaining=%v", time.Until(deadline))
				}
			case <-time.After(time.Second):
				t.Fatal("waiting credential PUT did not extend write deadline before acquiring mutex")
			}

			close(activeRelease)
			if code := <-firstDone; code != http.StatusOK {
				t.Fatalf("first status = %d", code)
			}
			if code := <-secondDone; code != http.StatusOK {
				t.Fatalf("second status = %d", code)
			}
		})
	}
}
