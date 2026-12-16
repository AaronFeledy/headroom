package opencodego

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	consoleBillingPath       = "/console/api/billing/status"
	billingFreshTTL          = 5 * time.Minute
	billingStaleTTL          = 15 * time.Minute
	billingTimeout           = 2 * time.Second
	maxBillingResponseBytes  = 64 * 1024
	microCentsPerMinorDollar = 1_000_000
)

type billingCache struct {
	key        [32]byte
	remaining  *int64
	observedAt time.Time
	next       time.Time
}

func (p *Provider) attachConsoleBilling(ctx context.Context, data *usage.UsageData, loaded credentialResult) {
	if data == nil || !loaded.kind.console() || loaded.credential.orgID == "" || ctx.Err() != nil {
		return
	}
	billingURL, ok := consoleBillingURL(p.usageURL)
	if !ok {
		return
	}
	now := p.now().UTC()
	key := sha256.Sum256([]byte(loaded.credential.token + "\x00" + loaded.credential.orgID + "\x00" + billingURL))

	p.billingMu.Lock()
	if p.billing.key != key {
		p.billing = billingCache{key: key}
	}
	cached := p.billing
	p.billingMu.Unlock()

	if cached.remaining != nil && now.Sub(cached.observedAt) <= billingFreshTTL {
		applyConsoleBilling(data, *cached.remaining, cached.observedAt, usage.DetailOK)
		return
	}
	if now.Before(cached.next) {
		if cached.remaining != nil && now.Sub(cached.observedAt) <= billingStaleTTL {
			applyConsoleBilling(data, *cached.remaining, cached.observedAt, usage.DetailStale)
		}
		return
	}

	remaining, ok := p.fetchConsoleBilling(ctx, billingURL, loaded.credential)
	p.billingMu.Lock()
	if p.billing.key == key {
		p.billing.next = now.Add(billingFreshTTL)
		if ok {
			value := remaining
			p.billing.remaining = &value
			p.billing.observedAt = now
		}
		cached = p.billing
	}
	p.billingMu.Unlock()

	if ok {
		applyConsoleBilling(data, remaining, now, usage.DetailOK)
	} else if cached.remaining != nil && now.Sub(cached.observedAt) <= billingStaleTTL {
		applyConsoleBilling(data, *cached.remaining, cached.observedAt, usage.DetailStale)
	}
}

func (p *Provider) fetchConsoleBilling(ctx context.Context, billingURL string, creds credential) (int64, bool) {
	child, cancel := context.WithTimeout(ctx, billingTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(child, http.MethodGet, billingURL, nil)
	if err != nil {
		return 0, false
	}
	request.Header.Set("Authorization", "Bearer "+creds.token)
	request.Header.Set("x-org-id", creds.orgID)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)
	response, err := p.httpClient.Do(request)
	if err != nil {
		return 0, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxBillingResponseBytes+1))
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return 0, false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBillingResponseBytes+1))
	if err != nil || len(body) > maxBillingResponseBytes {
		return 0, false
	}
	return decodeConsoleBilling(body)
}

func decodeConsoleBilling(body []byte) (int64, bool) {
	var wire struct {
		BalanceMicroCents json.RawMessage `json:"balanceMicroCents"`
	}
	if json.Unmarshal(body, &wire) != nil || len(wire.BalanceMicroCents) == 0 {
		return 0, false
	}
	raw := strings.TrimSpace(string(wire.BalanceMicroCents))
	if raw == "" || raw == "null" {
		return 0, false
	}
	if strings.HasPrefix(raw, `"`) {
		var unquoted string
		if json.Unmarshal(wire.BalanceMicroCents, &unquoted) != nil {
			return 0, false
		}
		raw = strings.TrimSpace(unquoted)
	}
	if raw == "" || len(raw) > 32 {
		return 0, false
	}
	microCents, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || microCents < 0 {
		return 0, false
	}
	cents := microCents / microCentsPerMinorDollar
	if cents > usage.MaxSafeInteger {
		return 0, false
	}
	return cents, true
}

func consoleBillingURL(usageURL string) (string, bool) {
	parsed, err := url.Parse(usageURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	return (&url.URL{
		Scheme: parsed.Scheme,
		Host:   parsed.Host,
		Path:   consoleBillingPath,
	}).String(), true
}

func applyConsoleBilling(data *usage.UsageData, remainingMinor int64, observed time.Time, state string) {
	if data.UsageDetails == nil {
		data.UsageDetails = &usage.UsageDetails{}
	}
	obs := observed.UTC()
	val := remainingMinor
	data.UsageDetails.Finances = &usage.FinancialDetails{
		Observation: usage.Observation{State: state, ObservedAt: &obs},
		Items: []usage.FinancialItem{{
			Currency:              "USD",
			Scope:                 &usage.UsageScope{Kind: "personal"},
			PrepaidRemainingMinor: &val,
		}},
	}
}
