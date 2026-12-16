package claude

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type bankCache struct {
	token        string
	status       *bankStatus
	attemptedAt  time.Time
	goodAt       time.Time
	accountID    string
	planName     string
	profileNext  time.Time
	profileDelay time.Duration
	prepaid      *prepaidCache
	prepaidNext  time.Time
	prepaidDelay time.Duration
}

func (c *Client) applyBankHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", betaHeader)
	req.Header.Set("User-Agent", c.userAgent())
	req.Header.Set("Accept", "application/json")
}

func (c *Client) readBankJSON(ctx context.Context, endpoint, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errResetUnavailable
	}
	c.applyBankHeaders(req, token)
	client := *c.client
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, errResetUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, usage.HTTPFailure(resp)
		}
		return nil, errResetUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResetResponseBytes+1))
	if err != nil || len(body) > maxResetResponseBytes {
		return nil, errResetUnavailable
	}
	return body, nil
}

// bankMu serializes the token-bound status/profile cache, including reads.
func (c *Client) selectBankToken(token string) {
	if c.bank.token != token {
		c.bank = bankCache{token: token}
	}
}

func (c *Client) readBankStatus(ctx context.Context, token string) (*bankStatus, error) {
	body, err := c.readBankJSON(ctx, c.usageURL+"?cedar_ember=1&skip_spend=1", token)
	if err != nil {
		var failure *usage.FetchFailure
		if errors.As(err, &failure) {
			failure.Operation = usage.OperationResetStatus
		}
		return nil, err
	}
	status := parseBankStatus(body)
	c.bank.status, c.bank.goodAt = status, time.Now()
	return status, nil
}

func (c *Client) bankAccount(ctx context.Context, token string) (string, error) {
	if c.bank.accountID != "" {
		return c.bank.accountID, nil
	}
	now := time.Now()
	if now.Before(c.bank.profileNext) {
		return "", errResetUnavailable
	}
	// Failed optional account discovery backs off within this credential epoch.
	failed := true
	var retryAfter time.Time
	defer func() {
		if failed {
			c.bank.profileDelay = min(5*time.Minute, max(time.Minute, c.bank.profileDelay*2))
			c.bank.profileNext = time.Now().Add(c.bank.profileDelay)
			if retryAfter.After(c.bank.profileNext) {
				c.bank.profileNext = retryAfter
			}
		} else {
			c.bank.profileDelay = 0
			c.bank.profileNext = time.Time{}
		}
	}()
	body, err := c.readBankJSON(ctx, c.apiBaseURL+"/api/oauth/profile", token)
	if err != nil {
		var failure *usage.FetchFailure
		if errors.As(err, &failure) {
			failure.Operation = usage.OperationProfile
			retryAfter = failure.RetryAfter
		}
		return "", err
	}
	var profile struct {
		Account struct {
			UUID string `json:"uuid"`
		} `json:"account"`
		Organization struct {
			UUID            string `json:"uuid"`
			PlanDisplayName string `json:"plan_display_name"`
		} `json:"organization"`
	}
	if json.Unmarshal(body, &profile) != nil || !uuidPattern.MatchString(profile.Account.UUID) || !uuidPattern.MatchString(profile.Organization.UUID) {
		return "", errResetUnavailable
	}
	c.bank.planName = cleanPlanName(profile.Organization.PlanDisplayName)
	c.bank.accountID = strings.ToLower(profile.Organization.UUID + "/" + profile.Account.UUID)
	failed = false
	return c.bank.accountID, nil
}

// cleanPlanName returns the profile-reported plan label, or an empty string
// when it is missing, oversized, or contains control characters.
func cleanPlanName(value string) string {
	name := strings.TrimSpace(value)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return ""
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return ""
		}
	}
	return name
}

func accountFingerprint(accountID string) *string {
	org, account, ok := strings.Cut(accountID, "/")
	if !ok || !uuidPattern.MatchString(org) || !uuidPattern.MatchString(account) {
		return nil
	}
	digest := sha256.Sum256([]byte("headroom/claude/account-fingerprint/v1\x00" + org + "\x00" + account))
	value := hex.EncodeToString(digest[:])
	return &value
}

func matchesAccountFingerprint(accountID, expected string) bool {
	actual := accountFingerprint(accountID)
	return actual != nil && subtle.ConstantTimeCompare([]byte(*actual), []byte(expected)) == 1
}

// attachResetCredits exposes the reset status parsed from this same usage
// response. The ordinary poll path never issues its own status GET.
func (c *Client) attachResetCredits(ctx context.Context, creds *credentials, data *usage.UsageData, status *bankStatus) {
	// All paths that can reconcile or submit use this order. The cross-process
	// lock is acquired before any journal read that may reconcile a pending attempt.
	data.RateLimitResetCredits = nil
	data.ProviderAccountID = ""
	// A timed-out attachment must never expose cached reset metadata or a
	// reconciliation callback as fresh evidence for a manual reset.
	defer func() {
		if ctx.Err() != nil {
			data.RateLimitResetCredits = nil
			data.ProviderAccountID = ""
		}
	}()
	if lockResetMutex(ctx, &c.resetMu) != nil {
		return
	}
	defer c.resetMu.Unlock()
	if lockResetMutex(ctx, &c.bankMu) != nil {
		return
	}
	defer c.bankMu.Unlock()
	journal, lock, journalErr := c.openResetJournal(ctx, false)
	if lock != nil {
		defer lock.Close()
	}
	c.selectBankToken(creds.accessToken)
	if status != nil {
		c.bank.status, c.bank.goodAt = status, time.Now()
	}
	fresh := status != nil
	if time.Since(c.bank.goodAt) <= 15*time.Minute {
		data.RateLimitResetCredits = c.bank.status.credits(time.Now())
	}
	if credits := data.RateLimitResetCredits; credits != nil {
		// Do not issue another HTTP request after an auxiliary 429 in this fetch.
		if data.FetchFailure != nil && c.bank.accountID == "" {
			return
		}
		account, err := c.bankAccount(ctx, creds.accessToken)
		var failure *usage.FetchFailure
		if errors.As(err, &failure) {
			data.FetchFailure = failure
		}
		if err == nil {
			data.ProviderAccountID = account
			credits.AccountFingerprint = accountFingerprint(account)
			if fingerprint := credits.AccountFingerprint; fingerprint != nil {
				if journalErr == nil && fresh {
					_ = reconcileResetJournal(journal, credits, *fingerprint, c.commitResetJournal)
				}
				binding := *fingerprint
				credits.ReconciledRequests = func() []string { return c.reconciledResetRequests(binding) }
			}
		}
	}
}
