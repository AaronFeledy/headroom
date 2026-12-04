package muse

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_ScheduledFetch_incomplete_body_debits_discovery_budget(t *testing.T) {
	const budget = 6
	sends := 0
	p := NewProvider(Options{
		BaseURL: "https://fixture.invalid",
		Transport: internalRetryTransport(func(*http.Request) (*http.Response, error) {
			sends++
			var reader io.Reader = strings.NewReader("four")
			if sends == 1 {
				reader = partialChunk{}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(reader)}, nil
		}),
		WaitRetry: func(context.Context, time.Duration) error { return nil },
	})
	d := &discovery{session: &session{provider: p, retry: retryReady}, remaining: budget}

	_, err := d.chunk(t.Context(), "static/chunks/fixture.js")

	if err == nil || sends != 2 {
		t.Fatalf("four-byte repeat after three partial bytes in a six-byte budget: sends=%d, failed=%v", sends, err != nil)
	}
}

func Test_Fetch_proxy_CONNECT_refusal_is_not_origin_contact(t *testing.T) {
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			connects.Add(1)
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	t.Cleanup(proxy.Close)
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	p := NewProvider(Options{BaseURL: "https://fixture.invalid:" + proxyURL.Port(), Transport: transport})
	p.SetDesktopCookie("fixture", "")

	result, err := p.Fetch(t.Context())

	if err != nil || connects.Load() != 1 || result.FetchFailure == nil || result.FetchFailure.Responded {
		t.Fatalf("CONNECT refusal: connects=%d, failure=%+v, error=%v", connects.Load(), result.FetchFailure, err)
	}
}

func Test_Fetch_TCP_connection_refusal_is_not_origin_contact(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	p := NewProvider(Options{BaseURL: "https://" + address, Transport: transport})
	p.SetDesktopCookie("fixture", "")

	result, err := p.Fetch(t.Context())

	if err != nil || result.FetchFailure == nil || result.FetchFailure.Kind != usage.FailureTransient || result.FetchFailure.Responded {
		t.Fatalf("TCP refusal: failure=%+v, error=%v", result.FetchFailure, err)
	}
}

func Test_Fetch_TLS_timeout_after_HTTP_CONNECT_counts_as_origin_contact(t *testing.T) {
	tunnel := make(chan bool, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error("could not open fixture tunnel")
			return
		}
		defer conn.Close()
		if _, err := fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Error("could not write fixture CONNECT response")
			return
		}
		if err := rw.Flush(); err != nil {
			t.Error("could not flush fixture CONNECT response")
			return
		}
		n, _ := io.Copy(io.Discard, rw)
		tunnel <- n > 0
	}))
	t.Cleanup(proxy.Close)
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSHandshakeTimeout: 100 * time.Millisecond}
	t.Cleanup(transport.CloseIdleConnections)
	p := NewProvider(Options{BaseURL: "https://fixture.invalid", Transport: transport})
	p.SetDesktopCookie("fixture", "")

	result, err := p.Fetch(t.Context())

	if err != nil || result.FetchFailure == nil || !result.FetchFailure.Responded {
		t.Error("TLS handshake timeout inside the accepted tunnel did not record contact")
	}
	select {
	case received := <-tunnel:
		if !received {
			t.Error("fixture received no TLS bytes")
		}
	case <-time.After(time.Second):
		t.Error("fixture tunnel did not close")
	}
}

func Test_ScheduledFetch_503_respects_valid_Retry_After(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		wantSends    int
	}{
		{name: "delay seconds", header: "120", wantSends: 1},
		{name: "HTTP date", header: time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC).Format(http.TimeFormat), wantSends: 1},
		{name: "invalid", header: "not a delay", wantSends: 2},
		{name: "absent", wantSends: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			p := NewProvider(Options{
				BaseURL: "https://fixture.invalid",
				Transport: internalRetryTransport(func(*http.Request) (*http.Response, error) {
					sends++
					header := make(http.Header)
					if tc.header != "" {
						header.Set("Retry-After", tc.header)
					}
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: header, Body: http.NoBody}, nil
				}),
				WaitRetry: func(context.Context, time.Duration) error { return nil },
			})
			p.SetDesktopCookie("fixture", "")

			result, err := p.Fetch(usage.WithScheduledFetch(t.Context()))

			if err != nil || sends != tc.wantSends || result.FetchFailure == nil ||
				result.FetchFailure.RetryAfter.IsZero() != (tc.wantSends == 2) {
				t.Fatalf("503 sends=%d, want %d; failure=%+v", sends, tc.wantSends, result.FetchFailure)
			}
		})
	}
}

func Test_ScheduledFetch_slow_503_body_does_not_delay_repeat(t *testing.T) {
	var sends atomic.Int32
	first, second := make(chan time.Time, 1), make(chan time.Time, 1)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sends.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			if _, err := io.WriteString(w, "x"); err != nil {
				return
			}
			first <- time.Now()
			controller := http.NewResponseController(w)
			if err := controller.Flush(); err != nil {
				return
			}
			// The body cannot finish normally before the retry.
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-ticker.C:
					if _, err := io.WriteString(w, "x"); err != nil || controller.Flush() != nil {
						return
					}
				}
			}
		}
		second <- time.Now()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(site.Close)
	p := NewProvider(Options{
		BaseURL:        site.URL,
		DrawRetryDelay: func(low, _ time.Duration) time.Duration { return low },
	})
	p.SetDesktopCookie("fixture", "")
	ctx, cancel := context.WithTimeout(usage.WithScheduledFetch(t.Context()), minRetryWait+2*time.Second)
	defer cancel()

	result, err := p.Fetch(ctx)

	if err != nil || sends.Load() != 2 || result.FetchFailure == nil {
		t.Fatalf("slow 503 body blocked the repeat: sends=%d, error=%v", sends.Load(), err)
	}
	if waited := (<-second).Sub(<-first); waited < minRetryWait {
		t.Fatalf("repeat arrived after %s, before selected wait %s", waited, minRetryWait)
	}
}

func Test_ScheduledFetch_honors_both_retry_wait_endpoints(t *testing.T) {
	for _, upper := range []bool{false, true} {
		want := minRetryWait
		if upper {
			want = maxRetryWait
		}
		sends, waits := 0, 0
		provider := NewProvider(Options{
			BaseURL: "https://fixture.invalid",
			DrawRetryDelay: func(low, high time.Duration) time.Duration {
				if low != minRetryWait || high != maxRetryWait {
					t.Errorf("wrong retry window: %s to %s", low, high)
				}
				if upper {
					return high
				}
				return low
			},
			WaitRetry: func(_ context.Context, delay time.Duration) error {
				waits++
				if delay != want {
					t.Errorf("waited %s, want %s", delay, want)
				}
				return nil
			},
			Transport: internalRetryTransport(func(*http.Request) (*http.Response, error) {
				sends++
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
			}),
		})
		provider.SetDesktopCookie("fixture", "")

		result, err := provider.Fetch(usage.WithScheduledFetch(t.Context()))

		if err != nil || sends != 2 || waits != 1 || result.Error == nil {
			t.Fatalf("upper=%v: sends=%d, waits=%d, failed reading=%v", upper, sends, waits, result.Error != nil)
		}
	}
}

type internalRetryTransport func(*http.Request) (*http.Response, error)

func (r internalRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

type partialChunk struct{}

func (partialChunk) Read(p []byte) (int, error) { return copy(p, "abc"), io.ErrUnexpectedEOF }
