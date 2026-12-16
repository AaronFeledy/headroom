package muse

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/browsercookie"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const (
	providerName   = "Muse"
	defaultBaseURL = "https://muse.ai"
	requestTimeout = 20 * time.Second
	minPollSpacing = 5 * time.Minute
	scheduledMin   = 30 * time.Minute
	scheduledMax   = 60 * time.Minute
	minRetryWait   = 800 * time.Millisecond
	maxRetryWait   = 1200 * time.Millisecond
	fetchTimeout   = 90 * time.Second
)

// Options configures the Muse provider. Transport replaces the network for
// tests; redirects are never followed whatever the transport.
type Options struct {
	BaseURL            string
	Transport          http.RoundTripper
	Environment        winprofile.Environment
	BrowserCredentials bool
	Now                func() time.Time
	// Nil uses a uniform draw from the inclusive bounds and a context-aware wait.
	DrawRetryDelay func(minimum, maximum time.Duration) time.Duration
	WaitRetry      func(context.Context, time.Duration) error
}

type Provider struct {
	mu                 sync.Mutex
	baseURL            string
	httpClient         *http.Client
	environment        winprofile.Environment
	browserCredentials bool
	now                func() time.Time
	drawRetryDelay     func(time.Duration, time.Duration) time.Duration
	waitRetry          func(context.Context, time.Duration) error
	// actionID is the last ID that returned usage; it lives only in memory.
	actionID string
	pushed   candidate
	rejected [][32]byte
	browsers []candidate
	scanned  time.Time
	stamps   map[string]browsercookie.Stamp
}

func NewProvider(opts Options) *Provider {
	environment := opts.Environment
	if environment.GOOS == "" {
		environment.GOOS = runtime.GOOS
	}
	if environment.Env == nil {
		environment.Env = os.Getenv
	}
	if environment.Home == "" {
		if home, err := os.UserHomeDir(); err == nil {
			environment.Home = home
		}
	}
	baseURL := strings.TrimRight(opts.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	drawRetryDelay := opts.DrawRetryDelay
	if drawRetryDelay == nil {
		drawRetryDelay = func(minimum, maximum time.Duration) time.Duration {
			return minimum + rand.N(maximum-minimum+1)
		}
	}
	waitRetry := opts.WaitRetry
	if waitRetry == nil {
		waitRetry = waitForRetry
	}
	client := &http.Client{
		Transport:     opts.Transport,
		Timeout:       requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Provider{
		baseURL:            baseURL,
		httpClient:         client,
		environment:        environment,
		browserCredentials: opts.BrowserCredentials,
		now:                now,
		drawRetryDelay:     drawRetryDelay,
		waitRetry:          waitRetry,
		stamps:             map[string]browsercookie.Stamp{},
	}
}

func (p *Provider) Name() string { return providerName }

// PollPolicy spaces requests: every discovery downloads the site's scripts.
func (p *Provider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{
		MinSpacing: minPollSpacing, MaxSpacing: scheduledMax,
		ScheduledMin: scheduledMin, ScheduledMax: scheduledMax, FetchTimeout: fetchTimeout,
		ReadsOnLook: true,
	}
}

// SetDesktopCookie keeps a hatch_sess value pushed by a desktop in memory
// only. A value muse.ai already refused is ignored.
func (p *Provider) SetDesktopCookie(value, sourceName string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sourceName == "" {
		sourceName = "browser"
	}
	value = strings.TrimSpace(value)
	if value == "" || p.isRejected(value) {
		return
	}
	p.pushed = candidate{source: usage.AuthSource{Kind: "desktop", Name: sourceName}, value: value, status: "signed_in"}
}

func (p *Provider) Fetch(ctx context.Context) (data usage.UsageData, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data = usage.UsageData{ProviderName: providerName, PrimaryLabel: "Weekly"}
	candidates := p.candidates(ctx)
	s := &session{provider: p}
	if usage.IsScheduledFetch(ctx) {
		s.retry = retryReady
	}
	defer func() {
		if data.FetchFailure != nil {
			data.FetchFailure.Responded = s.contacted.Load()
		}
	}()
	var refused *signedOutError
	for index := range candidates {
		current := &candidates[index]
		if current.status != "signed_in" {
			continue
		}
		if p.isRejected(current.value) {
			current.status = "expired"
			continue
		}
		decoded, err := s.readUsage(ctx, current.value)
		if errors.As(err, &refused) {
			p.reject(current.value)
			current.status = "expired"
			continue
		}
		data = attachAuth(data, candidates, current)
		data.CredentialEpoch = usage.CredentialEpoch(providerName, current.source.Kind, current.source.Name, current.value)
		if err != nil {
			return s.failed(ctx, data, err)
		}
		if decoded.tier != "" {
			data.Subtitle = &decoded.tier
		}
		if decoded.topupMinor != nil {
			observed := p.now().UTC()
			data.UsageDetails = &usage.UsageDetails{
				Finances: &usage.FinancialDetails{
					Observation: usage.Observation{State: usage.DetailOK, ObservedAt: &observed},
					Items: []usage.FinancialItem{{
						Currency:              "USD",
						Scope:                 &usage.UsageScope{Kind: "personal"},
						PrepaidRemainingMinor: decoded.topupMinor,
					}},
				},
			}
		}
		return data.WithBuckets(decoded.buckets), nil
	}
	data = attachAuth(data, candidates, nil)
	if refused != nil {
		data.FetchFailure = &usage.FetchFailure{Kind: usage.FailureAuth, Operation: usage.OperationUsage, HTTPStatus: refused.status}
		return data, nil
	}
	for _, checked := range candidates {
		if checked.unreadable() {
			data.FetchFailure = &usage.FetchFailure{Kind: usage.FailureOther}
			break
		}
	}
	return data, ctx.Err()
}
