package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_PeekCredentialEpoch_matches_fetch_and_handles_file_keychain_and_rediscovery(t *testing.T) {
	t.Run("file store matches fetch epoch and peeks without mutation", func(t *testing.T) {
		expires := futureMillis(t)
		path := writeClaudeCredentials(t, credentialFixture{Access: "token-one", Refresh: "r1", ExpiresAt: expires})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/usage" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeResponse(t, w, `{"five_hour":{"utilization":10}}`)
		}))
		defer server.Close()

		client := New(Options{CredentialsPath: path, HTTPClient: server.Client(), UsageURL: server.URL + "/usage"})
		fetched, err := client.Fetch(context.Background())
		if err != nil || fetched.Error != nil || fetched.CredentialEpoch == nil {
			t.Fatalf("fetch failed: %v %+v", err, fetched.Error)
		}
		initial := client.PeekCredentialEpoch(context.Background(), false)
		if initial == nil || *initial != *fetched.CredentialEpoch {
			t.Fatalf("unchanged peek = %v, want fetch epoch %q", initial, *fetched.CredentialEpoch)
		}

		// Replace file with a new token (different length and mtime).
		writeClaudeCredentialsAt(t, path, credentialFixture{Access: "token-two-longer", Refresh: "r2", ExpiresAt: expires})
		changed := client.PeekCredentialEpoch(context.Background(), false)
		if changed == nil || *changed == "" || *changed == *initial {
			t.Fatalf("changed peek = %v, want different from %q", changed, *initial)
		}
		// Read-only peek must not mutate cached credentials.
		client.stateMu.Lock()
		cachedAccess := client.loaded.accessToken
		client.stateMu.Unlock()
		if cachedAccess != "token-one" {
			t.Fatalf("peek mutated cached credentials to %q", cachedAccess)
		}

		// Corrupt file returns nil without panicking or mutating state.
		writeFile(t, path, []byte("{"))
		mtime := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if got := client.PeekCredentialEpoch(context.Background(), false); got != nil {
			t.Fatalf("corrupt file peek = %q, want nil", *got)
		}
	})

	t.Run("keychain store matches fetch epoch and skips background peeks", func(t *testing.T) {
		kc := &fakeKeychain{
			data: []byte(claudeCredentialsJSON(credentialFixture{Access: "kc-one", Refresh: "r1", ExpiresAt: futureMillis(t)})),
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/usage" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeResponse(t, w, `{"five_hour":{"utilization":10}}`)
		}))
		defer server.Close()

		client := New(Options{HomeDir: t.TempDir(), Keychain: kc, HTTPClient: server.Client(), UsageURL: server.URL + "/usage"})
		client.goos = "darwin"
		fetched, err := client.Fetch(context.Background())
		if err != nil || fetched.Error != nil || fetched.CredentialEpoch == nil {
			t.Fatalf("fetch failed: %v %+v", err, fetched.Error)
		}
		readsBefore := len(kc.services)
		if got := client.PeekCredentialEpoch(context.Background(), false); got != nil {
			t.Fatalf("background keychain peek = %q, want nil", *got)
		}
		if len(kc.services) != readsBefore {
			t.Fatal("background peek invoked keychain reader")
		}
		same := client.PeekCredentialEpoch(context.Background(), true)
		if same == nil || *same != *fetched.CredentialEpoch {
			t.Fatalf("interactive unchanged peek = %v, want %q", same, *fetched.CredentialEpoch)
		}
		kc.data = []byte(claudeCredentialsJSON(credentialFixture{Access: "kc-two", Refresh: "r2", ExpiresAt: futureMillis(t)}))
		rotated := client.PeekCredentialEpoch(context.Background(), true)
		if rotated == nil || *rotated == "" || *rotated == *same {
			t.Fatalf("interactive rotated peek = %v, want different from %q", rotated, *same)
		}
	})

	t.Run("rediscovery detects higher-priority file and never falls through to lower-priority store", func(t *testing.T) {
		home := t.TempDir()
		wslHome := t.TempDir()
		openCode := filepath.Join(home, "opencode", "auth.json")
		expires := futureMillis(t)
		wslPath := filepath.Join(wslHome, ".claude", ".credentials.json")
		writeClaudeCredentialsAt(t, wslPath, credentialFixture{Access: "wsl-token", Refresh: "r1", ExpiresAt: expires})
		writeFile(t, openCode, []byte(`{"anthropic":{"access":"opencode-token","refresh":"r2","expires":4102444800000}}`))

		client := New(Options{HomeDir: home, WSLHomeDir: wslHome, OpenCodePath: openCode})
		client.goos = "windows"
		if _, err := client.loadCredentials(context.Background()); err != nil {
			t.Fatal(err)
		}
		initial := client.PeekCredentialEpoch(context.Background(), false)
		if initial == nil {
			t.Fatal("initial WSL peek returned nil")
		}

		// If the WSL file disappears, peek must return nil rather than falling
		// through to the lower-priority OpenCode store.
		if err := os.Remove(wslPath); err != nil {
			t.Fatal(err)
		}
		if got := client.PeekCredentialEpoch(context.Background(), false); got != nil {
			t.Fatalf("missing loaded store fell through to lower-priority store: %q", *got)
		}

		// When a higher-priority native ~/.claude/.credentials.json appears, peek
		// detects its new epoch cleanly.
		nativePath := filepath.Join(home, ".claude", ".credentials.json")
		writeClaudeCredentialsAt(t, nativePath, credentialFixture{Access: "native-token", Refresh: "r3", ExpiresAt: expires})
		promoted := client.PeekCredentialEpoch(context.Background(), false)
		if promoted == nil || *promoted == *initial {
			t.Fatalf("higher-priority file was not detected: got=%v initial=%q", promoted, *initial)
		}
	})
}

type testClock struct{ now time.Time }

func (c *testClock) Now() time.Time { return c.now }

func Test_Poller_wakes_claude_from_429_cooldown_when_credentials_file_changes(t *testing.T) {
	expires := futureMillis(t)
	path := writeClaudeCredentials(t, credentialFixture{Access: "suspended-token", Refresh: "r1", ExpiresAt: expires})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/usage" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") == "Bearer suspended-token" {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh-login-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeResponse(t, w, `{"five_hour":{"utilization":12},"seven_day":{"utilization":34}}`)
	}))
	defer server.Close()

	client := New(Options{CredentialsPath: path, HTTPClient: server.Client(), UsageURL: server.URL + "/usage", APIBaseURL: server.URL})
	clock := &testClock{now: time.Date(2026, 12, 22, 18, 5, 45, 0, time.UTC)}
	tick := make(chan time.Time, 8)
	results := make(chan poller.Entry, 4)
	p := poller.New(poller.Options{
		Clock:     clock,
		NewTicker: func(time.Duration) poller.Ticker { return chanTicker{c: tick} },
		AfterPoll: func(_ string, entry poller.Entry) { results <- entry },
	})
	if err := p.Register(client, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx, time.Minute) }()
	defer func() {
		cancel()
		<-done
	}()

	nextResult := func() poller.Entry {
		t.Helper()
		select {
		case entry := <-results:
			return entry
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for poll completion")
			return poller.Entry{}
		}
	}

	// Initial poll gets HTTP 429 with 1h Retry-After.
	first := nextResult()
	if first.Data.Error == nil || first.Data.FetchFailure == nil ||
		first.Data.FetchFailure.Kind != usage.FailureRateLimited || first.Data.FetchFailure.HTTPStatus != http.StatusTooManyRequests {
		t.Fatalf("initial failure = %+v (error=%v), want HTTP 429", first.Data.FetchFailure, first.Data.Error)
	}

	// Re-login replaces the credentials file well before the 1h cooldown ends.
	writeClaudeCredentialsAt(t, path, credentialFixture{Access: "fresh-login-token", Refresh: "r2", ExpiresAt: expires})
	mtime := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(10 * time.Second)
	tick <- clock.now

	// Poller detects the new token and immediately recovers without waiting 1h.
	recovered := nextResult()
	if recovered.Data.Error != nil || calls.Load() != 2 {
		t.Fatalf("provider did not recover after new login: err=%v calls=%d", recovered.Data.Error, calls.Load())
	}
}

type chanTicker struct{ c chan time.Time }

func (t chanTicker) C() <-chan time.Time { return t.c }
func (t chanTicker) Stop()               {}
