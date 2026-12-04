package muse_test

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/muse"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const settingsChunk = "/_next/static/chunks/settings-9.js"

type requestTarget struct{ method, path string }

func Test_ScheduledFetch_repeats_only_the_failed_request(t *testing.T) {
	page := requestTarget{method: http.MethodGet, path: "/"}
	settings := requestTarget{method: http.MethodGet, path: settingsChunk}
	action := requestTarget{method: http.MethodPost, path: "/"}
	discovery := []requestTarget{
		page,
		{method: http.MethodGet, path: "/_next/static/chunks/loader-1.js"},
		{method: http.MethodGet, path: "/_next/static/immutable/chunks/app~2.js"},
		settings,
	}
	for _, tc := range []struct {
		name      string
		fail      requestTarget
		alsoFails requestTarget
		position  int
		bodyEOF   bool
	}{
		{name: "page", fail: page, position: 0},
		{name: "third chunk", fail: settings, position: 3},
		{name: "action", fail: action, position: 4},
		{name: "incomplete body", fail: settings, position: 3, bodyEOF: true},
		{name: "budget already spent", fail: page, position: 0, alsoFails: action},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := newSite(t)
			site.signedIn = map[string]bool{pushedValue: true}
			base := loopbackOnly{base: http.DefaultTransport}
			var seen []requestTarget
			waits := 0
			options := retryOptions(t, site)
			options.WaitRetry = func(context.Context, time.Duration) error { waits++; return nil }
			options.Transport = retryTransport(func(r *http.Request) (*http.Response, error) {
				target := requestTarget{method: r.Method, path: r.URL.Path}
				first := !slices.Contains(seen, target)
				seen = append(seen, target)
				switch {
				case first && target == tc.fail && tc.bodyEOF:
					response := fixtureStatus(http.StatusOK)
					response.Body = io.NopCloser(brokenBody{})
					return response, nil
				case first && target == tc.fail, target == tc.alsoFails:
					return fixtureStatus(http.StatusServiceUnavailable), nil
				default:
					return base.RoundTrip(r)
				}
			})
			provider := muse.NewProvider(options)
			provider.SetDesktopCookie(pushedValue, "")

			result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

			want := append(slices.Clone(discovery), action)
			want = slices.Insert(want, tc.position, tc.fail)
			if err != nil || !slices.Equal(seen, want) || waits != 1 || (result.Error != nil) != (tc.alsoFails == action) {
				t.Fatalf("requests = %v, want %v; waits = %d; success = %v", seen, want, waits, err == nil && result.Error == nil)
			}
		})
	}
}

func Test_ScheduledFetch_does_not_add_a_prompt_retry_to_stale_action_recovery(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		first, second, pages, waits int
	}{
		{name: "stale then transient", first: http.StatusConflict, second: http.StatusServiceUnavailable, pages: 1, waits: 0},
		{name: "transient then stale", first: http.StatusServiceUnavailable, second: http.StatusConflict, pages: 0, waits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := newSite(t)
			site.signedIn = map[string]bool{pushedValue: true}
			base := loopbackOnly{base: http.DefaultTransport}
			recovering := false
			posts := 0
			waits := 0
			options := retryOptions(t, site)
			options.WaitRetry = func(context.Context, time.Duration) error { waits++; return nil }
			options.Transport = retryTransport(func(r *http.Request) (*http.Response, error) {
				if recovering && r.Method == http.MethodPost {
					posts++
					if posts > 1 {
						return fixtureStatus(tc.second), nil
					}
					return fixtureStatus(tc.first), nil
				}
				return base.RoundTrip(r)
			})
			provider := muse.NewProvider(options)
			provider.SetDesktopCookie(pushedValue, "")
			if result, err := provider.Fetch(t.Context()); err != nil || result.Error != nil {
				t.Fatal("could not prime the action ID")
			}
			site.reset()
			site.mu.Lock()
			site.chunkID, site.acceptedID = secondActionID, secondActionID
			site.mu.Unlock()
			recovering = true

			result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

			pages := count(site.seen(), http.MethodGet, "/")
			if err != nil || result.Error == nil || posts != 2 || waits != tc.waits || pages != tc.pages {
				t.Fatalf("stale recovery: posts = %d, waits = %d, pages = %d, failed reading = %v", posts, waits, pages, result.Error != nil)
			}
		})
	}
}

func Test_ScheduledFetch_refused_sign_in_falls_through_without_repeat(t *testing.T) {
	site := newSite(t)
	site.signedIn = map[string]bool{pushedValue: true}
	options := retryOptions(t, site)
	options.BrowserCredentials = true
	options.Environment.Home = firefoxHome(t, cookieRow{host: ".muse.ai", name: "hatch_sess", value: browserValue})
	options.WaitRetry = func(context.Context, time.Duration) error {
		t.Error("refused sign-in scheduled a prompt repeat")
		return nil
	}
	provider := muse.NewProvider(options)
	provider.SetDesktopCookie(pushedValue, "")

	result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

	if err != nil || result.Error != nil || result.Auth.Source == nil || result.Auth.Source.Kind != "desktop" {
		t.Fatal("did not read with the fallback sign-in")
	}
	if count(site.seen(), http.MethodGet, "/") != 2 {
		t.Fatal("expected one page request with each sign-in")
	}
}

func Test_ScheduledFetch_retry_budget_persists_across_sign_ins(t *testing.T) {
	site := newSite(t)
	options := retryOptions(t, site)
	options.BrowserCredentials = true
	options.Environment.Home = firefoxHome(t, cookieRow{host: ".muse.ai", name: "hatch_sess", value: browserValue})
	waits, browser, desktop := 0, 0, 0
	options.WaitRetry = func(context.Context, time.Duration) error { waits++; return nil }
	options.Transport = retryTransport(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Cookie") {
		case "hatch_sess=" + browserValue:
			browser++
			if browser > 1 {
				return fixtureStatus(http.StatusUnauthorized), nil
			}
		case "hatch_sess=" + pushedValue:
			desktop++
		default:
			t.Error("request did not use a fixture sign-in")
		}
		return fixtureStatus(http.StatusServiceUnavailable), nil
	})
	provider := muse.NewProvider(options)
	provider.SetDesktopCookie(pushedValue, "")

	result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

	if err != nil || result.FetchFailure == nil || result.FetchFailure.Kind != usage.FailureTransient ||
		waits != 1 || browser != 2 || desktop != 1 {
		t.Fatalf("waits=%d, browser sends=%d, desktop sends=%d, failure=%+v", waits, browser, desktop, result.FetchFailure)
	}
}

func Test_ScheduledFetch_certificate_error_does_not_repeat(t *testing.T) {
	site := newSite(t)
	options := retryOptions(t, site)
	calls := 0
	options.Transport = retryTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, x509.UnknownAuthorityError{Cert: &x509.Certificate{}}
	})
	options.WaitRetry = func(context.Context, time.Duration) error {
		t.Error("certificate failure scheduled a prompt repeat")
		return nil
	}
	provider := muse.NewProvider(options)
	provider.SetDesktopCookie(pushedValue, "")

	result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

	if err != nil || calls != 1 || result.FetchFailure == nil || result.FetchFailure.Kind != usage.FailureOther {
		t.Fatalf("certificate failure: sends = %d, failure = %+v", calls, result.FetchFailure)
	}
}

func Test_ScheduledFetch_wait_cancels_without_sending_again(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(usage.WithScheduledFetch(t.Context()))
		defer cancel()
		started := make(chan struct{})
		calls := 0
		provider := muse.NewProvider(muse.Options{
			BaseURL: "https://fixture.invalid",
			Transport: retryTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return fixtureStatus(http.StatusServiceUnavailable), nil
			}),
			DrawRetryDelay: func(_, largest time.Duration) time.Duration {
				close(started)
				return largest
			},
		})
		provider.SetDesktopCookie(pushedValue, "")
		done := make(chan error, 1)
		go func() {
			_, err := provider.Fetch(ctx)
			done <- err
		}()
		<-started
		synctest.Wait()

		at := time.Now()
		cancel()
		err := <-done

		if !errors.Is(err, context.Canceled) || calls != 1 || !time.Now().Equal(at) {
			t.Fatalf("canceled retry: sends = %d, elapsed = %s, error = %v", calls, time.Since(at), err)
		}
	})
}

type retryTransport func(*http.Request) (*http.Response, error)

func (rt retryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

type brokenBody struct{}

func (brokenBody) Read(p []byte) (int, error) { return copy(p, "abc"), io.ErrUnexpectedEOF }

func fixtureStatus(status int) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}
}

func retryOptions(t *testing.T, site *fakeSite) muse.Options {
	t.Helper()
	return muse.Options{
		BaseURL: site.server.URL, Transport: loopbackOnly{base: http.DefaultTransport},
		Environment:    winprofile.Environment{GOOS: "linux", Home: t.TempDir(), Root: t.TempDir(), Env: func(string) string { return "" }},
		DrawRetryDelay: func(low, _ time.Duration) time.Duration { return low },
	}
}
