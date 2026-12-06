package poller

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/muse"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Muse_TLS_handshake_timeout_holds_manual_spacing(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var peers []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			peers = append(peers, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		for _, peer := range peers {
			peer.Close()
		}
	})
	transport := &http.Transport{TLSHandshakeTimeout: 50 * time.Millisecond}
	t.Cleanup(transport.CloseIdleConnections)
	clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
	options := museCadenceOptions(t, clock)
	options.BaseURL, options.Transport = "https://"+listener.Addr().String(), transport
	provider := muse.NewProvider(options)
	provider.SetDesktopCookie("fixture", "")
	p, state, base := museCadencePoller(t, clock, provider)

	p.dispatchDue(p.enabledStates())
	settle(p)
	entry, _ := p.Get(provider.Name())
	if entry.Data.FetchFailure == nil || !entry.Data.FetchFailure.Responded {
		t.Fatal("a TLS handshake timeout after the TCP dial did not record contact")
	}
	assertNextDue(t, state, clock.Now().Add(base))
	mu.Lock()
	connections := len(peers)
	mu.Unlock()
	if connections != 2 {
		t.Fatalf("TLS connections = %d, want exactly two", connections)
	}
	clock.next(provider.PollPolicy().MinSpacing / 2)
	refreshMuse(t, p)
	after, _ := p.Get(provider.Name())
	if !after.FetchedAt.Equal(entry.FetchedAt) {
		t.Fatal("manual refresh read inside spacing after a connected TLS timeout")
	}
}

func Test_Muse_scheduled_retry_reschedules_from_its_completion(t *testing.T) {
	const reusedConnTimeout = -1
	for _, tc := range []struct {
		name       string
		outcomes   []int
		manual     bool
		wantWait   bool
		contacted  bool
		failure    usage.FailureKind
		longHeader bool
		probe      bool
	}{
		{name: "then success", outcomes: []int{500, 200}, wantWait: true},
		{name: "then 500", outcomes: []int{408, 500}, wantWait: true, contacted: true, failure: usage.FailureTransient, probe: true},
		{name: "neither connects", outcomes: []int{0, 0}, wantWait: true, failure: usage.FailureTransient, probe: true},
		{name: "500 then DNS", outcomes: []int{500, 0}, wantWait: true, contacted: true, failure: usage.FailureTransient, probe: true},
		{name: "reused connection timeout then DNS", outcomes: []int{reusedConnTimeout, 0}, wantWait: true, contacted: true, failure: usage.FailureTransient, probe: true},
		{name: "long 429", outcomes: []int{429}, contacted: true, failure: usage.FailureRateLimited, longHeader: true},
		{name: "short 429", outcomes: []int{429}, contacted: true, failure: usage.FailureRateLimited},
		{name: "then long 429", outcomes: []int{500, 429}, wantWait: true, contacted: true, failure: usage.FailureRateLimited, longHeader: true},
		{name: "then short 429", outcomes: []int{500, 429}, wantWait: true, contacted: true, failure: usage.FailureRateLimited},
		{name: "manual does not retry", outcomes: []int{500}, manual: true, contacted: true, failure: usage.FailureTransient},
		{name: "unauthorized", outcomes: []int{401}, contacted: true, failure: usage.FailureAuth},
		{name: "forbidden", outcomes: []int{403}, contacted: true, failure: usage.FailureAuth},
		{name: "sign-in redirect", outcomes: []int{303}, contacted: true, failure: usage.FailureAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &advanceClock{now: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)}
			options := museCadenceOptions(t, clock)
			var attempts []museActionRequest
			var wait time.Duration
			var cooldown time.Duration
			warming := true
			options.DrawRetryDelay = func(low, high time.Duration) time.Duration {
				wait = low + (high-low)/2
				return wait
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
					body, err := io.ReadAll(r.Body)
					r.Body.Close()
					if err != nil {
						return nil, err
					}
					if warming {
						return cadenceResponse(http.StatusOK, museCadenceReply), nil
					}
					index := len(attempts)
					attempts = append(attempts, museActionRequest{at: clock.Now(), headers: r.Header.Clone(), body: string(body)})
					if index >= len(tc.outcomes) {
						return cadenceResponse(http.StatusOK, museCadenceReply), nil
					}
					if index == 1 {
						clock.next(2 * time.Second)
					}
					status := tc.outcomes[index]
					switch status {
					case 0:
						return nil, &net.DNSError{Name: "fixture.invalid", IsNotFound: true}
					case reusedConnTimeout:
						if trace := httptrace.ContextClientTrace(r.Context()); trace != nil && trace.GotConn != nil {
							trace.GotConn(httptrace.GotConnInfo{Reused: true})
						}
						return nil, context.DeadlineExceeded
					}
					retry := cadenceResponse(status, museCadenceReply)
					if status == http.StatusTooManyRequests {
						retry.Header.Set("Retry-After", clock.Now().Add(cooldown).Format(http.TimeFormat))
					}
					if status == http.StatusSeeOther {
						retry.Header.Set("Location", "https://auth.muse.ai/sign-in")
					}
					return retry, nil
				default:
					return nil, errors.New("unexpected fixture request")
				}
			})
			// Warm discovery separately so a test where both action attempts
			// fail DNS does not inherit contact from a successful page request.
			provider := muse.NewProvider(options)
			provider.SetDesktopCookie("fixture", "")
			if data, err := provider.Fetch(t.Context()); err != nil || data.Error != nil {
				t.Fatal("could not prime discovery in the fixture")
			}
			warming = false
			p, state, base := museCadencePoller(t, clock, provider)
			cooldown = 10 * time.Second
			if tc.longHeader {
				cooldown = 2 * provider.PollPolicy().ScheduledMax
			}

			if tc.manual {
				refreshMuse(t, p)
			} else {
				p.dispatchDue(p.enabledStates())
				settle(p)
			}
			entry, ok := p.Get(provider.Name())
			if !ok || len(attempts) != len(tc.outcomes) || (wait > 0) != tc.wantWait {
				t.Fatalf("action sends = %d, waited = %v, row available = %v", len(attempts), wait > 0, ok)
			}
			if tc.wantWait && (!reflect.DeepEqual(attempts[0].headers, attempts[1].headers) ||
				attempts[0].body != attempts[1].body || attempts[1].at.Sub(attempts[0].at) != wait) {
				t.Fatal("repeat was not the same action request after the sampled wait")
			}
			if tc.failure == "" {
				if entry.Data.Error != nil {
					t.Fatal("repeat did not publish a successful reading")
				}
			} else if f := entry.Data.FetchFailure; f == nil || f.Kind != tc.failure || f.Responded != tc.contacted {
				t.Fatalf("failure = %+v, want %s, contacted %v", f, tc.failure, tc.contacted)
			}
			delay := base
			if tc.failure == usage.FailureRateLimited {
				// HTTP-date is precise to a second, independently of the draw.
				delay = max(base, clock.Now().Add(cooldown).Truncate(time.Second).Sub(clock.Now()))
			}
			assertNextDue(t, state, clock.Now().Add(delay))
			if tc.probe {
				clock.next(provider.PollPolicy().MinSpacing / 2)
				refreshMuse(t, p)
				want := len(tc.outcomes)
				if !tc.contacted {
					want++
				}
				if len(attempts) != want {
					t.Fatalf("action sends after manual refresh = %d, want %d", len(attempts), want)
				}
				if tc.contacted {
					clock.next(provider.PollPolicy().MinSpacing + time.Second)
					refreshMuse(t, p)
					if len(attempts) != want+1 {
						t.Fatal("manual refresh did not read after contact spacing elapsed")
					}
				}
			}
		})
	}
}

const museCadenceReply = `1:{"success":true,"subscription":{"usage":{"percentUsed":42}}}`

type museActionRequest struct {
	at      time.Time
	headers http.Header
	body    string
}

type cadenceTransport func(*http.Request) (*http.Response, error)

func (rt cadenceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func cadenceResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: strconv.Itoa(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func museCadenceOptions(t *testing.T, clock *advanceClock) muse.Options {
	t.Helper()
	return muse.Options{
		BaseURL: "https://fixture.invalid", Now: clock.Now,
		DrawRetryDelay: func(low, _ time.Duration) time.Duration { return low },
		WaitRetry: func(_ context.Context, delay time.Duration) error {
			clock.next(delay)
			return nil
		},
	}
}

func museCadencePoller(t *testing.T, clock *advanceClock, provider *muse.Provider) (*Poller, *providerState, time.Duration) {
	t.Helper()
	policy := provider.PollPolicy()
	base := policy.ScheduledMin + (policy.ScheduledMax-policy.ScheduledMin)/2
	p, state := cadencePoller(t, provider, clock, time.Second, func(time.Duration, time.Duration) time.Duration { return base })
	return p, state, base
}

func refreshMuse(t *testing.T, p *Poller) {
	t.Helper()
	if _, err := p.RequestRefresh(); err != nil {
		t.Fatal(err)
	}
	settle(p)
}
