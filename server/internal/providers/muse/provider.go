package muse

import (
	"context"
	"errors"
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
	maxPollSpacing = 30 * time.Minute
	idlePollSpace  = 15 * time.Minute
	// fetchTimeout covers a rediscovery: one page and up to 160 sequential
	// chunk requests, each normally far below requestTimeout.
	fetchTimeout = 60 * time.Second
)

// Options configures the Muse provider. Transport replaces the network for
// tests; redirects are never followed whatever the transport.
type Options struct {
	BaseURL            string
	Transport          http.RoundTripper
	Environment        winprofile.Environment
	BrowserCredentials bool
	Now                func() time.Time
}

type Provider struct {
	mu                 sync.Mutex
	baseURL            string
	httpClient         *http.Client
	environment        winprofile.Environment
	browserCredentials bool
	now                func() time.Time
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
		stamps:             map[string]browsercookie.Stamp{},
	}
}

func (p *Provider) Name() string { return providerName }

// PollPolicy spaces requests: every discovery downloads the site's scripts.
func (p *Provider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: minPollSpacing, MaxSpacing: maxPollSpacing, IdleSpacing: idlePollSpace, FetchTimeout: fetchTimeout}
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

func (p *Provider) Fetch(ctx context.Context) (usage.UsageData, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data := usage.UsageData{ProviderName: providerName, PrimaryLabel: "Weekly"}
	candidates := p.candidates(ctx)
	s := &session{provider: p}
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
		return data.WithBuckets(decoded.buckets), nil
	}
	data = attachAuth(data, candidates, nil)
	if refused != nil {
		data.FetchFailure = &usage.FetchFailure{Kind: usage.FailureAuth, Operation: usage.OperationUsage, HTTPStatus: refused.status, Responded: true}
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
